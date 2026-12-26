package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
)

const (
	// maxRepairs is how many rejected calls one attempt may make. After that the
	// driver has to look, so an agent cannot repeat a mistake without end.
	maxRepairs  = 5
	maxAudit    = 10_000
	maxEvidence = 20 // checks that one attempt may run
	maxOutput   = 8 << 10
	maxItems    = 50 // units, subtasks or findings in one result
	schema      = 1  // the version of the plan and review formats
)

// State is what must survive a restart.
type State struct {
	Outcomes    []Outcome           `json:"outcomes"`
	Evidence    []Evidence          `json:"evidence"`
	Questions   map[string]Question `json:"questions"` // open ones, by run
	Asked       int                 `json:"asked"`
	Generations map[string]int      `json:"generations"` // by card and role
}

func (s State) clone() State {
	s.Outcomes, s.Evidence = slices.Clone(s.Outcomes), slices.Clone(s.Evidence)
	s.Questions, s.Generations = maps.Clone(s.Questions), maps.Clone(s.Generations)
	return s
}

// Evidence is the result of a check that the harness ran on a commit.
type Evidence struct {
	ID       string `json:"id,omitempty"` // empty if the worktree had uncommitted work
	Unit     string `json:"unit"`
	Head     string `json:"head_sha"`
	Check    string `json:"check"`
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output"`
	Note     string `json:"note,omitempty"`
}

// Question is a decision that an agent needs from the driver.
type Question struct {
	ID    string `json:"id"`
	Topic string `json:"topic"`
	Text  string `json:"text"`
}

// Check runs one of the project's checks on a unit.
type Check func(ctx context.Context, unit string) (exitCode int, output string, err error)

func generationKey(card string, role Role) string { return card + "/" + string(role) }

// Restore sets the state that an earlier process saved. No token survives.
func (g *Gateway) Restore(s State) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.state = s.clone()
	if g.state.Questions == nil {
		g.state.Questions = map[string]Question{}
	}
	if g.state.Generations == nil {
		g.state.Generations = map[string]int{}
	}
}

// change saves and then applies a change to the state. If saving fails, the
// change did not happen. The caller holds g.mu.
func (g *Gateway) change(do func(*State)) error {
	next := g.state.clone()
	do(&next)
	if g.Save != nil {
		if err := g.Save(next); err != nil {
			return fmt.Errorf("save the state: %w", err)
		}
	}
	g.state = next
	return nil
}

// NextGeneration starts a new attempt for a card's role and returns its number.
// Every earlier attempt's token becomes stale.
func (g *Gateway) NextGeneration(card string, role Role) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	key := generationKey(card, role)
	err := g.change(func(s *State) { s.Generations[key]++ })
	return g.state.Generations[key], err
}

// Pending returns the question that a run is waiting on, or nil.
func (g *Gateway) Pending(run string) *Question {
	g.mu.Lock()
	defer g.mu.Unlock()
	if q, ok := g.state.Questions[run]; ok {
		return &q
	}
	return nil
}

// Answered closes a run's open question. It accepts each question once.
func (g *Gateway) Answered(run, question string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if q, ok := g.state.Questions[run]; !ok || q.ID != question {
		return fmt.Errorf("no open question %q", question)
	}
	return g.change(func(s *State) { delete(s.Questions, run) })
}

// Result returns a run's accepted result, or nil. A checkpoint is not a result,
// as a run can make several.
func (g *Gateway) Result(run string) *Outcome {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.result(run)
}

func (g *Gateway) result(run string) *Outcome {
	for _, o := range g.state.Outcomes {
		if o.Run == run && o.Tool != checkpointTool {
			return &o
		}
	}
	return nil
}

// same reports whether two inputs have the same content.
func same(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	i, _ := json.Marshal(x) // decoded JSON always encodes, with sorted keys
	j, _ := json.Marshal(y)
	return bytes.Equal(i, j)
}

// current refuses a grant that was replaced while its call was running. The
// caller holds g.mu.
func (g *Gateway) current(grant Grant) error {
	if grant.Generation != g.state.Generations[generationKey(grant.Card, grant.Role)] {
		return toolError{"stale_generation", "another attempt has replaced this one"}
	}
	return nil
}

// keep records an accepted result.
func (g *Gateway) keep(grant Grant, tool string, args json.RawMessage) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.current(grant); err != nil && tool != checkpointTool { // a commit was already made
		return "", err
	}
	id := "outcome-" + strconv.Itoa(len(g.state.Outcomes)+1)
	return "accepted as " + id, g.change(func(s *State) {
		s.Outcomes = append(s.Outcomes, Outcome{ID: id, Run: grant.Run, Card: grant.Card, Unit: grant.Unit, Role: grant.Role,
			Generation: grant.Generation, Tool: tool, Input: args})
	})
}

func (g *Gateway) ask(grant Grant, topic, text string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.current(grant); err != nil {
		return "", err
	}
	err := g.change(func(s *State) {
		s.Asked++
		s.Questions[grant.Run] = Question{ID: "question-" + strconv.Itoa(s.Asked), Topic: topic, Text: text}
	})
	return "The driver has the question. End your turn now. The answer comes as your next message.", err
}

// runCheck runs a check and, if it covered exactly one commit, keeps the result
// as evidence.
func (g *Gateway) runCheck(ctx context.Context, grant Grant, name string) (string, error) {
	check := g.Checks[name]
	if check == nil {
		return "", toolError{"refused", fmt.Sprintf("there is no check named %q; the checks are %v", name, slices.Sorted(maps.Keys(g.Checks)))}
	}
	g.mu.Lock()
	key := attempt(grant)
	g.used[key]++
	over := g.used[key] > maxEvidence
	g.mu.Unlock()
	if over {
		return "", toolError{"refused", "this attempt has run too many checks"}
	}
	head, clean, err := g.broker.Clean(ctx, grant.Unit)
	if err != nil {
		return "", err
	}
	code, output, err := check(ctx, grant.Unit)
	if err != nil {
		return "", err
	}
	after, stillClean, err := g.broker.Clean(ctx, grant.Unit)
	if err != nil {
		return "", err
	}
	if len(output) > maxOutput { // the end of a test run says what failed
		output = "[cut] " + string(bytes.ToValidUTF8([]byte(output[len(output)-maxOutput:]), nil))
	}
	e := Evidence{Unit: grant.Unit, Head: head, Check: name, ExitCode: code, Output: output}
	if !clean || !stillClean || after != head {
		e.Note = "The worktree has uncommitted work, so this is not evidence for a commit."
		b, err := json.Marshal(e)
		return string(b), err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.current(grant); err != nil {
		return "", err
	}
	e.ID = "evidence-" + strconv.Itoa(len(g.state.Evidence)+1)
	if err := g.change(func(s *State) { s.Evidence = append(s.Evidence, e) }); err != nil {
		return "", err
	}
	b, err := json.Marshal(e)
	return string(b), err
}

// evidence returns a result for the unit's commit, or refuses.
func (g *Gateway) evidence(id, unit, head string) (Evidence, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, e := range g.state.Evidence {
		if e.ID == id && e.Unit == unit && e.Head == head {
			return e, nil
		}
	}
	return Evidence{}, toolError{"refused", fmt.Sprintf("%q is not evidence for this commit", id)}
}

// attempt names one agent process of a run.
func attempt(grant Grant) string { return grant.Run + "." + strconv.Itoa(grant.Generation) }

type planInput struct {
	SchemaVersion int    `json:"schema_version"`
	SpecID        string `json:"spec_id"`
	ConfigID      string `json:"config_id"`
	BaseSHA       string `json:"base_sha"`
	Approach      string `json:"approach"`
	Units         []struct{ ID, Title string }
	Subtasks      []struct {
		ID        string
		UnitID    string `json:"unit_id"`
		Summary   string
		DependsOn []string `json:"depends_on"`
		Paths     []string
		Tests     []string
	}
}

func (p planInput) check() error {
	switch {
	case p.SchemaVersion != schema:
		return invalid("schema_version must be %d", schema)
	case p.Approach == "" || len(p.Units) == 0 || len(p.Subtasks) == 0:
		return invalid("approach, units and subtasks are required")
	case len(p.Units) > maxItems || len(p.Subtasks) > maxItems:
		return invalid("a plan has at most %d units and %d subtasks", maxItems, maxItems)
	}
	work := map[string]int{} // subtasks by unit
	for _, u := range p.Units {
		if _, repeated := work[u.ID]; repeated || u.ID == "" || u.Title == "" {
			return invalid("unit %q needs a title and an ID of its own", u.ID)
		}
		work[u.ID] = 0
	}
	waits := map[string][]string{} // dependencies by subtask
	for _, s := range p.Subtasks {
		if _, repeated := waits[s.ID]; repeated || s.ID == "" || s.Summary == "" || len(s.Tests) == 0 {
			return invalid("subtask %q needs a summary, tests and an ID of its own", s.ID)
		}
		if _, ok := work[s.UnitID]; !ok {
			return invalid("subtask %q has an unknown unit", s.ID)
		}
		for _, path := range s.Paths {
			if !filepath.IsLocal(path) {
				return invalid("path %q is not in the repository", path)
			}
		}
		work[s.UnitID]++
		waits[s.ID] = s.DependsOn
	}
	for unit, n := range work {
		if n == 0 {
			return invalid("unit %q has no subtasks", unit)
		}
	}
	for id, on := range waits {
		for _, d := range on {
			if _, ok := waits[d]; !ok {
				return invalid("subtask %q depends on an unknown one", id)
			}
		}
	}
	for len(waits) > 0 { // remove what is ready until nothing is left
		before := len(waits)
		for id, on := range waits {
			if !slices.ContainsFunc(on, func(d string) bool { _, open := waits[d]; return open }) {
				delete(waits, id)
			}
		}
		if len(waits) == before {
			return invalid("the subtasks depend on each other in a circle")
		}
	}
	return nil
}

type reviewInput struct {
	SchemaVersion int `json:"schema_version"`
	ReviewedUnits []struct {
		UnitID  string `json:"unit_id"`
		HeadSHA string `json:"head_sha"`
	} `json:"reviewed_units"`
	Verdict  string
	Findings []struct {
		ID, Severity, Path             string
		Line                           int
		Evidence, Summary, Disposition string
	}
	Checks []string `json:"checks_performed"`
}

var (
	verdicts     = []string{"accepted", "changes_requested"}
	severities   = []string{"blocking", "nit"}
	dispositions = []string{"open", "resolved"}
)

func (r reviewInput) check() error {
	if r.SchemaVersion != schema {
		return invalid("schema_version must be %d", schema)
	}
	if !slices.Contains(verdicts, r.Verdict) || len(r.ReviewedUnits) != 1 || len(r.Findings) > maxItems || len(r.Checks) > maxItems {
		return invalid("a review needs a known verdict, one unit and at most %d findings and checks", maxItems)
	}
	ids, blockers := map[string]bool{}, 0
	for _, f := range r.Findings {
		if f.ID == "" || ids[f.ID] || f.Summary == "" || f.Line < 0 || !filepath.IsLocal(f.Path) ||
			!slices.Contains(severities, f.Severity) || !slices.Contains(dispositions, f.Disposition) {
			return invalid("finding %q needs an ID of its own, a summary, a path in the repository, and a known severity and disposition", f.ID)
		}
		ids[f.ID] = true
		if f.Severity == "blocking" && f.Disposition == "open" {
			blockers++
		}
	}
	// Nits alone cannot hold a change up, and an open blocker always does.
	if (r.Verdict == "accepted") != (blockers == 0) {
		return invalid("the verdict does not fit %d open blocking findings", blockers)
	}
	return nil
}

func (g *Gateway) checkReview(ctx context.Context, grant Grant, r reviewInput) error {
	if err := r.check(); err != nil {
		return err
	}
	unit := r.ReviewedUnits[0]
	if unit.UnitID != grant.Unit {
		return toolError{"refused", "this run reviews " + grant.Unit}
	}
	if err := g.atHead(ctx, grant, unit.HeadSHA); err != nil {
		return err
	}
	passed := false
	for _, id := range r.Checks {
		e, err := g.evidence(id, grant.Unit, unit.HeadSHA)
		if err != nil {
			return err
		}
		if e.ExitCode != 0 && r.Verdict == "accepted" {
			return toolError{"refused", id + " failed, so the unit cannot be accepted"}
		}
		passed = true
	}
	if r.Verdict == "accepted" && !passed {
		return toolError{"refused", "an accepted review needs a check of this commit; use run_checks"}
	}
	for _, f := range r.Findings {
		if f.Evidence != "" {
			if _, err := g.evidence(f.Evidence, grant.Unit, unit.HeadSHA); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkpoint tells the agent when its work is committed but not yet pushed, so
// that it does not do the work again.
func (g *Gateway) checkpoint(ctx context.Context, grant Grant, head, summary string) (string, error) {
	sha, err := g.broker.Checkpoint(ctx, grant.Unit, head, summary)
	if err != nil && sha != "" {
		return "", errors.Join(toolError{"not_pushed", "your work is saved in commit " + sha + ". The harness will push it later, so do not repeat it"}, err)
	}
	return "committed " + sha, err
}
