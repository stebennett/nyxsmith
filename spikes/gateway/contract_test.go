package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type obj = map[string]any

func plan(base string) obj {
	return obj{"schema_version": 1, "spec_id": "spec-1", "config_id": "config-1", "base_sha": base, "approach": "Fix the bound.",
		"units": []any{obj{"id": "u-1", "title": "Fix"}},
		"subtasks": []any{
			obj{"id": "s-1", "unit_id": "u-1", "summary": "Test", "depends_on": []string{}, "paths": []string{"internal/calc/calc_test.go"}, "tests": []string{"go test ./..."}},
			obj{"id": "s-2", "unit_id": "u-1", "summary": "Fix", "depends_on": []string{"s-1"}, "paths": []string{"internal/calc"}, "tests": []string{"go test ./..."}},
		}}
}

func review(head, evidence string) obj {
	return obj{"schema_version": 1, "reviewed_units": []any{obj{"unit_id": "unit-1", "head_sha": head}}, "verdict": "accepted",
		"findings": []any{}, "checks_performed": []string{evidence}}
}

func finding(change obj) obj {
	f := obj{"id": "f-1", "severity": "blocking", "path": "internal/calc/calc.go", "line": 9, "evidence": "", "summary": "Wrong bound", "disposition": "open"}
	for k, v := range change {
		f[k] = v
	}
	return f
}

func (h *harness) grant(run string, role Role, generation int) string {
	return h.g.Issue(Grant{Run: run, Card: "card-1", Unit: "unit-1", Role: role, Spec: "spec-1", Config: "config-1",
		Generation: generation, Expires: h.now.Add(time.Hour)})
}

// commit makes a change and returns the unit's new head.
func (h *harness) commit() string {
	h.t.Helper()
	head, err := h.b.Head(h.t.Context(), "unit-1")
	if err != nil {
		h.t.Fatal(err)
	}
	h.write("n.txt", head)
	text, ok := h.call(h.token(Implementer), "request_checkpoint", obj{"expected_head": head, "summary": "x"})
	if !ok {
		h.t.Fatal(text)
	}
	return strings.TrimPrefix(text, "committed ")
}

func (h *harness) write(name, text string) {
	h.t.Helper()
	if err := os.WriteFile(filepath.Join(h.fx.Worktrees[0], name), []byte(text), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) checks(code int) {
	h.g.Checks = map[string]Check{"tests": func(context.Context, string) (int, string, error) { return code, "output", nil }}
}

// check runs the project's tests as the reviewer and returns the evidence ID.
func (h *harness) check(head string) string {
	h.t.Helper()
	if h.g.Checks == nil {
		h.checks(0)
	}
	text, ok := h.call(h.token(Reviewer), "run_checks", obj{"check": "tests"})
	var e Evidence
	if err := json.Unmarshal([]byte(text), &e); !ok || err != nil || e.ID == "" || e.Head != head || e.Output != "output" {
		h.t.Fatalf("evidence = %s", text)
	}
	return e.ID
}

func (h *harness) refused(token, tool string, args any, code string) {
	h.t.Helper()
	if text, ok := h.call(token, tool, args); ok || !strings.HasPrefix(text, code+":") {
		h.t.Errorf("%s %v: %s, want %s", tool, args, text, code)
	}
}

func TestPlansAreValidated(t *testing.T) {
	t.Parallel()
	h := setup(t)
	subtask := func(p obj, i int) obj { return p["subtasks"].([]any)[i].(obj) }
	for name, change := range map[string]func(obj){
		"new schema":         func(p obj) { p["schema_version"] = 2 },
		"no schema":          func(p obj) { delete(p, "schema_version") },
		"wrong type":         func(p obj) { p["subtasks"] = "all" },
		"no approach":        func(p obj) { p["approach"] = "" },
		"no units":           func(p obj) { p["units"] = []any{} },
		"no subtasks":        func(p obj) { p["subtasks"] = []any{} },
		"empty unit":         func(p obj) { p["units"] = append(p["units"].([]any), obj{"id": "u-2", "title": "Idle"}) },
		"repeated unit":      func(p obj) { p["units"] = append(p["units"].([]any), obj{"id": "u-1", "title": "Again"}) },
		"repeated subtask":   func(p obj) { subtask(p, 1)["id"] = "s-1" },
		"unknown unit":       func(p obj) { subtask(p, 0)["unit_id"] = "u-9" },
		"unknown dependency": func(p obj) { subtask(p, 1)["depends_on"] = []string{"s-9"} },
		"cycle":              func(p obj) { subtask(p, 0)["depends_on"] = []string{"s-2"} },
		"self dependency":    func(p obj) { subtask(p, 0)["depends_on"] = []string{"s-1"} },
		"no tests":           func(p obj) { subtask(p, 0)["tests"] = []string{} },
		"path outside":       func(p obj) { subtask(p, 0)["paths"] = []string{"../other"} },
		"absolute path":      func(p obj) { subtask(p, 0)["paths"] = []string{"/etc/passwd"} },
		"extra field":        func(p obj) { p["approved"] = true },
	} {
		p := plan(h.fx.BaseSHA)
		change(p)
		t.Log(name)
		h.refused(h.grant("run-"+name, Planner, 1), "submit_plan", p, "invalid_input")
	}
	for field, value := range map[string]string{"base_sha": h.fx.FailingSHA, "spec_id": "spec-2", "config_id": "config-0"} {
		p := plan(h.fx.BaseSHA)
		p[field] = value
		h.refused(h.grant("run-"+field, Planner, 1), "submit_plan", p, "refused")
	}
	if got := h.g.Outcomes(); len(got) != 0 {
		t.Errorf("outcomes = %+v", got)
	}
}

func TestReviewsAreValidated(t *testing.T) {
	t.Parallel()
	h := setup(t)
	old := h.check(h.fx.BaseSHA)
	head := h.commit()
	passed := h.check(head)
	h.checks(1)
	broken := h.check(head)
	for name, c := range map[string]struct {
		code   string
		change func(obj)
	}{
		"new schema":          {"invalid_input", func(r obj) { r["schema_version"] = 2 }},
		"unknown verdict":     {"invalid_input", func(r obj) { r["verdict"] = "merge it" }},
		"no unit":             {"invalid_input", func(r obj) { r["reviewed_units"] = []any{} }},
		"another unit":        {"refused", func(r obj) { r["reviewed_units"] = []any{obj{"unit_id": "unit-2", "head_sha": head}} }},
		"old head":            {"refused", func(r obj) { r["reviewed_units"] = []any{obj{"unit_id": "unit-1", "head_sha": h.fx.BaseSHA}} }},
		"accepted blocker":    {"invalid_input", func(r obj) { r["findings"] = []any{finding(nil)} }},
		"nothing to change":   {"invalid_input", func(r obj) { r["verdict"] = "changes_requested" }},
		"nits block":          {"invalid_input", func(r obj) { r["verdict"], r["findings"] = "changes_requested", []any{finding(obj{"severity": "nit"})} }},
		"unknown severity":    {"invalid_input", func(r obj) { r["findings"] = []any{finding(obj{"severity": "bad"})} }},
		"unknown disposition": {"invalid_input", func(r obj) { r["findings"] = []any{finding(obj{"disposition": "waived"})} }},
		"path outside":        {"invalid_input", func(r obj) { r["findings"] = []any{finding(obj{"severity": "nit", "path": "../x"})} }},
		"invented evidence":   {"refused", func(r obj) { r["checks_performed"] = []string{"evidence-99"} }},
		"evidence of old":     {"refused", func(r obj) { r["checks_performed"] = []string{old} }},
		"finding's evidence":  {"refused", func(r obj) { r["findings"] = []any{finding(obj{"severity": "nit", "evidence": "evidence-99"})} }},
		"accepted unchecked":  {"refused", func(r obj) { r["checks_performed"] = []string{} }},
		"accepted broken":     {"refused", func(r obj) { r["checks_performed"] = []string{broken} }},
	} {
		r := review(head, passed)
		c.change(r)
		t.Log(name)
		h.refused(h.grant("run-"+name, Reviewer, 1), "submit_review", r, c.code)
	}
	r := review(head, broken)
	r["verdict"], r["findings"] = "changes_requested", []any{finding(obj{"evidence": broken})}
	if text, ok := h.call(h.token(Reviewer), "submit_review", r); !ok {
		t.Error(text)
	}
}

func TestChecksOnlyCoverACommit(t *testing.T) {
	t.Parallel()
	h := setup(t)
	token := h.token(Implementer)
	h.refused(token, "run_checks", obj{"check": "tests"}, "refused")
	h.checks(0)
	h.refused(token, "run_checks", obj{"check": "rm -rf /"}, "refused")
	h.write("dirty.txt", "x")
	text, ok := h.call(token, "run_checks", obj{"check": "tests"})
	if !ok || strings.Contains(text, "evidence-") || !strings.Contains(text, "output") {
		t.Errorf("a check of uncommitted work became evidence: %s", text)
	}
	h.g.Checks["tests"] = func(context.Context, string) (int, string, error) {
		return 0, "", errors.New("/private/path is missing")
	}
	if text, ok := h.call(token, "run_checks", obj{"check": "tests"}); ok || strings.Contains(text, "/private") {
		t.Errorf("a check that could not run: %s", text)
	}
}

func TestOneResultForEachRun(t *testing.T) {
	t.Parallel()
	h := setup(t)
	token := h.grant("run-1", Planner, 1)
	var wg sync.WaitGroup
	texts := make([]string, 8)
	for i := range texts { // a lost answer makes an agent send the same result again
		wg.Go(func() { texts[i], _ = h.call(token, "submit_plan", plan(h.fx.BaseSHA)) })
	}
	wg.Wait()
	for _, text := range texts {
		if text != "accepted as outcome-1" {
			t.Errorf("answer = %q", text)
		}
	}
	other := plan(h.fx.BaseSHA)
	other["approach"] = "Another idea."
	h.refused(token, "submit_plan", other, "already_submitted")
	if got := h.g.Outcomes(); len(got) != 1 || got[0].ID != "outcome-1" || got[0].Generation != 1 || h.g.Result("run-1") == nil || h.g.Result("run-2") != nil {
		t.Errorf("outcomes = %+v", got)
	}
}

// The run is replaced while its result is being checked.
func TestAResultFromAReplacedRunIsNotKept(t *testing.T) {
	t.Parallel()
	h := setup(t)
	started, finish := make(chan struct{}), make(chan struct{})
	h.g.Checks = map[string]Check{"tests": func(context.Context, string) (int, string, error) {
		close(started)
		<-finish
		return 0, "", nil
	}}
	token := h.grant("run-1", Reviewer, 1)
	done := make(chan string, 1)
	go func() { text, _ := h.call(token, "run_checks", obj{"check": "tests"}); done <- text }()
	select {
	case <-started:
	case text := <-done:
		t.Fatalf("the check did not run: %s", text)
	}
	h.g.Advance("card-1", Reviewer, 2)
	close(finish)
	if text := <-done; !strings.HasPrefix(text, "stale_generation") {
		t.Errorf("answer = %s", text)
	}
	old := Grant{Run: "run-1", Card: "card-1", Role: Reviewer, Generation: 1}
	if _, err := h.g.keep(old, "submit_review", json.RawMessage("{}")); err == nil || h.g.Result("run-1") != nil {
		t.Errorf("a late result was kept: %v", err)
	}
	if _, err := h.g.ask(old, "a", "b"); err == nil || h.g.Pending("run-1") != nil {
		t.Errorf("a late question was kept: %v", err)
	}
}

func TestRepairAttemptsAreLimited(t *testing.T) {
	t.Parallel()
	h := setup(t)
	token := h.grant("run-1", Planner, 1)
	for range maxRepairs {
		h.refused(token, "submit_plan", obj{}, "invalid_input")
	}
	h.refused(token, "submit_plan", plan(h.fx.BaseSHA), "repair_limit")
	if _, ok := h.call(token, "get_card_context", obj{}); !ok {
		t.Error("the agent can no longer read its card")
	}
	if text, ok := h.call(h.grant("run-1", Planner, 2), "submit_plan", plan(h.fx.BaseSHA)); !ok {
		t.Errorf("a new attempt: %s", text)
	}
}

func TestAQuestionStopsTheRunUntilTheDriverAnswers(t *testing.T) {
	t.Parallel()
	h := setup(t)
	token := h.grant("run-1", Planner, 1)
	ask := obj{"topic": "Bounds", "question": "Is the upper bound exclusive?"}
	h.refused(token, "ask_driver", obj{"topic": "", "question": ""}, "invalid_input")
	text, ok := h.call(token, "ask_driver", ask)
	if !ok || !strings.Contains(text, "End your turn") {
		t.Fatalf("answer = %s", text)
	}
	q := h.g.Pending("run-1")
	if q == nil || q.Text != ask["question"] || q.Topic != "Bounds" || q.ID == "" {
		t.Fatalf("question = %+v", q)
	}
	h.refused(token, "submit_plan", plan(h.fx.BaseSHA), "waiting_for_driver")
	h.refused(token, "ask_driver", ask, "waiting_for_driver")
	if err := h.g.Answered("run-1", "question-9"); err == nil {
		t.Error("an unknown question was answered")
	}
	if err := h.g.Answered("run-1", q.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.g.Answered("run-1", q.ID); err == nil {
		t.Error("the question was answered twice")
	}
	if text, ok := h.call(token, "submit_plan", plan(h.fx.BaseSHA)); !ok {
		t.Error(text)
	}
}

func TestStateIsSavedBeforeAnAnswerAndRestored(t *testing.T) {
	t.Parallel()
	h := setup(t)
	fail := errors.New("disk full")
	h.g.Save = func(State) error { return fail }
	h.refused(h.grant("run-1", Planner, 1), "submit_plan", plan(h.fx.BaseSHA), "failed")
	if len(h.g.Outcomes()) != 0 {
		t.Error("an unsaved result was kept")
	}
	var saved []byte
	h.g.Save = func(s State) (err error) { saved, err = json.Marshal(s); return err }
	if text, ok := h.call(h.grant("run-1", Planner, 1), "submit_plan", plan(h.fx.BaseSHA)); !ok {
		t.Fatal(text)
	}
	h.check(h.fx.BaseSHA)
	h.call(h.grant("run-2", Reviewer, 3), "ask_driver", obj{"topic": "a", "question": "b"})
	again := setup(t)
	var s State
	if err := json.Unmarshal(saved, &s); err != nil {
		t.Fatal(err)
	}
	again.g.Restore(s)
	if again.g.Result("run-1") == nil || again.g.Pending("run-2") == nil || len(s.Evidence) != 1 {
		t.Errorf("state = %s", saved)
	}
	// An agent of the old process must not get in, whatever token it holds.
	if status, _ := again.rpc(again.grant("run-2", Reviewer, 2), "tools/list", nil); status != 401 {
		t.Errorf("an earlier generation: status %d", status)
	}
	if text, _ := again.call(again.grant("run-3", Planner, 2), "submit_plan", plan(again.fx.BaseSHA)); text != "accepted as outcome-2" {
		t.Errorf("the next result: %s", text)
	}
}

func TestTheAuditIsBounded(t *testing.T) {
	t.Parallel()
	h := setup(t)
	for i := range maxAudit + 5 {
		h.g.record(Grant{Run: fmt.Sprint(i)}, "", "unknown_token")
	}
	if got := h.g.Audit(); len(got) != maxAudit || got[len(got)-1].Run != fmt.Sprint(maxAudit+4) {
		t.Errorf("%d entries", len(got))
	}
}

func TestWorkThatIsSavedButNotPushedIsNotRepeated(t *testing.T) {
	t.Parallel()
	h := setup(t)
	if err := os.Rename(h.fx.Remote, h.fx.Remote+".away"); err != nil {
		t.Fatal(err)
	}
	h.write("n.txt", "x")
	text, ok := h.call(h.token(Implementer), "request_checkpoint", obj{"expected_head": h.fx.BaseSHA, "summary": "x"})
	head, err := h.b.Head(t.Context(), "unit-1")
	if ok || err != nil || head == h.fx.BaseSHA || !strings.HasPrefix(text, "not_pushed") || !strings.Contains(text, head) || strings.Contains(text, "remote.git") {
		t.Errorf("answer = %s, head = %s, %v", text, head, err)
	}
}
