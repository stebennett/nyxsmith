package issues

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"
)

// overlap is read again by each incremental sync, in case updates share a
// timestamp or appear late.
const overlap = time.Minute

// EventKind says what a sync noticed.
type EventKind string

// The changes that a sync reports.
const (
	New                 EventKind = "new"
	Closed              EventKind = "closed"
	Reopened            EventKind = "reopened"
	RequirementsChanged EventKind = "requirements_changed"
	Updated             EventKind = "updated" // title, labels or closing reason only
	DependenciesChanged EventKind = "dependencies_changed"
	Missing             EventKind = "missing" // deleted, transferred or no longer readable
)

// Event is one change to one issue.
type Event struct {
	IssueID int64
	Number  int
	Kind    EventKind
}

// Card is the local copy of an issue.
type Card struct {
	Issue     Issue
	Stage     string // always Backlog: a sync never starts work
	Approved  string // hash of the requirements that the driver approved
	BlockedBy []Issue
	Missing   bool
}

// Options identifies the repository.
type Options struct {
	Repo     string
	RepoID   int64 // checked on every sync, because a name can be reused
	PageSize int
}

// resolution is the driver's decision to continue despite one blocker, which
// was closed for the given reason.
type resolution struct {
	issue, blocker int64
	reason         string
}

// Backlog is the local copy of a repository's issues.
type Backlog struct {
	Cards    map[int64]*Card // by issue ID
	LastSync time.Time       // the last success
	LastErr  error

	c        *Client
	j        *Journal
	o        Options
	seen     time.Time // the latest update that a sync has read
	resolved map[resolution]bool
}

// NewBacklog returns an empty backlog.
func NewBacklog(c *Client, j *Journal, o Options) *Backlog {
	return &Backlog{Cards: map[int64]*Card{}, c: c, j: j, o: o, resolved: map[resolution]bool{}}
}

func issuePath(repo string, number int) string {
	return "/repos/" + repo + "/issues/" + strconv.Itoa(number)
}

func (b *Backlog) getIssue(ctx context.Context, repo string, number int) (Issue, error) {
	var it Issue
	_, err := b.c.do(ctx, http.MethodGet, issuePath(repo, number), nil, &it)
	return it, err
}

// Get reads one issue from GitHub.
func (b *Backlog) Get(ctx context.Context, number int) (Issue, error) {
	return b.getIssue(ctx, b.o.Repo, number)
}

// listIssues reads issues and pull requests in the order they were created.
// That order does not change when an issue is updated between two pages.
func (b *Backlog) listIssues(ctx context.Context, since time.Time) ([]Issue, error) {
	q := url.Values{"state": {"all"}, "sort": {"created"}, "direction": {"asc"}, "per_page": {strconv.Itoa(b.o.PageSize)}}
	if !since.IsZero() {
		q.Set("since", since.UTC().Format(time.RFC3339))
	}
	return b.c.list(ctx, "/repos/"+b.o.Repo+"/issues?"+q.Encode())
}

func (b *Backlog) listBlockers(ctx context.Context, it Issue) ([]Issue, error) {
	return b.c.list(ctx, issuePath(it.Repo, it.Number)+"/dependencies/blocked_by?per_page=100")
}

// Sync reads changes from GitHub. A full sync also finds missing issues and new
// dependencies, which GitHub may not report as an update. The cards change only
// if every read succeeds.
func (b *Backlog) Sync(ctx context.Context, full bool) ([]Event, error) {
	events, err := b.sync(ctx, full)
	b.LastErr = err
	if err != nil {
		return nil, fmt.Errorf("sync %s: %w", b.o.Repo, err)
	}
	b.LastSync = b.c.now()
	return events, nil
}

func (b *Backlog) sync(ctx context.Context, full bool) ([]Event, error) {
	var repo struct{ ID int64 }
	if _, err := b.c.do(ctx, http.MethodGet, "/repos/"+b.o.Repo, nil, &repo); err != nil {
		return nil, err
	}
	if repo.ID != b.o.RepoID {
		return nil, errors.New("the repository name now belongs to another repository")
	}
	var since time.Time
	if !full && !b.seen.IsZero() {
		since = b.seen.Add(-overlap)
	}
	listed, err := b.listIssues(ctx, since)
	if err != nil {
		return nil, err
	}

	cards, seen, present := map[int64]*Card{}, b.seen, map[int64]bool{}
	for id, c := range b.Cards {
		cp := *c
		cards[id] = &cp
	}
	var events []Event
	add := func(it Issue, k EventKind) { events = append(events, Event{it.ID, it.Number, k}) }
	for _, it := range listed {
		if it.UpdatedAt.After(seen) {
			seen = it.UpdatedAt
		}
		if it.Pull || present[it.ID] {
			continue
		}
		present[it.ID] = true
		c := cards[it.ID]
		if c == nil {
			cards[it.ID] = &Card{Issue: it, Stage: "Backlog"}
			add(it, New)
			continue
		}
		for _, k := range changes(c.Issue, it) {
			add(it, k)
			if k == Reopened {
				c.Approved = ""
			}
		}
		c.Issue, c.Missing = it, false
	}
	for id, c := range cards {
		if since.IsZero() && !present[id] && !c.Missing {
			c.Missing = true
			add(c.Issue, Missing)
		}
		if c.Missing || c.Issue.Blockers == 0 && len(c.BlockedBy) == 0 {
			continue
		}
		blockers, err := b.listBlockers(ctx, c.Issue)
		if err != nil {
			return nil, err
		}
		if b.Cards[id] != nil && !slices.Equal(ids(blockers), ids(c.BlockedBy)) {
			add(c.Issue, DependenciesChanged)
		}
		c.BlockedBy = blockers
	}
	slices.SortStableFunc(events, func(x, y Event) int { return cmp.Compare(x.Number, y.Number) })
	b.Cards, b.seen = cards, seen
	return events, nil
}

func ids(list []Issue) []int64 {
	out := make([]int64, 0, len(list))
	for _, it := range list {
		out = append(out, it.ID)
	}
	slices.Sort(out)
	return out
}

// changes compares two reads of an issue.
func changes(was, is Issue) []EventKind {
	var out []EventKind
	switch {
	case reopened(was, is):
		out = append(out, Reopened)
	case was.State == "open" && is.State != "open":
		out = append(out, Closed)
	}
	if hash(was) != hash(is) {
		out = append(out, RequirementsChanged)
	}
	if was.Title != is.Title || !slices.Equal(was.Labels, is.Labels) || len(out) == 0 && was.Reason != is.Reason {
		out = append(out, Updated)
	}
	return out
}

// reopened also notices an issue that closed and reopened between two reads,
// unless it had been reopened before.
func reopened(was, is Issue) bool {
	return is.State == "open" && (was.State != "open" || is.Reason == "reopened" && was.Reason != "reopened")
}

// Quarantined returns the cards that block themselves, directly or through
// other cards, as of the last sync.
func (b *Backlog) Quarantined() map[int64]bool {
	out := map[int64]bool{}
	for id := range b.Cards {
		visited, queue := map[int64]bool{}, []int64{id}
		for len(queue) > 0 && !out[id] {
			c := b.Cards[queue[0]]
			queue = queue[1:]
			if c == nil {
				continue // an issue in another repository
			}
			for _, it := range c.BlockedBy {
				if it.ID == id {
					out[id] = true
				} else if !visited[it.ID] {
					visited[it.ID] = true
					queue = append(queue, it.ID)
				}
			}
		}
	}
	return out
}

// ResolveBlocker records the driver's decision that a blocker which was closed
// without being completed does not hold issue. It lapses if the blocker's state
// changes, and never applies to an open blocker.
func (b *Backlog) ResolveBlocker(issue, blocker Issue) {
	if blocker.State == "closed" {
		b.resolved[resolution{issue.ID, blocker.ID, blocker.Reason}] = true
	}
}

// Holds reads GitHub again and returns every reason not to start work on issue.
// It returns at least one reason with any error.
func (b *Backlog) Holds(ctx context.Context, issue Issue) ([]string, error) {
	unread := []string{"the current state on GitHub could not be read"}
	it, err := b.Get(ctx, issue.Number)
	if err != nil {
		return unread, err
	}
	blockers, err := b.listBlockers(ctx, it)
	if err != nil {
		return unread, err
	}
	c := b.Cards[it.ID]
	if c == nil || it.ID != issue.ID || c.Missing {
		return []string{"the issue is not in the last sync"}, nil
	}
	var out []string
	hold := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	if it.State != "open" {
		hold("the issue is closed")
	}
	switch {
	case c.Approved == "" || reopened(c.Issue, it):
		hold("the requirements are not approved")
	case c.Approved != hash(it):
		hold("the requirements changed since approval")
	}
	if b.Quarantined()[it.ID] {
		hold("the issue is part of a dependency cycle")
	}
	if it.Blockers != len(blockers) {
		hold("GitHub counts %d blockers but listed %d; the others cannot be read", it.Blockers, len(blockers))
	}
	for _, bl := range blockers {
		switch {
		case bl.State == "open":
			hold("%s#%d is open", bl.Repo, bl.Number)
		case bl.Reason != "completed" && !b.resolved[resolution{it.ID, bl.ID, bl.Reason}]:
			hold("%s#%d is closed as %s", bl.Repo, bl.Number, cmp.Or(bl.Reason, "unknown"))
		}
	}
	return out, nil
}

// ErrCycle means that a dependency would make an issue block itself.
var ErrCycle = errors.New("the dependency would create a cycle")

// maxChain bounds how many blockers are read when checking for a cycle.
const maxChain = 500

// checkCycle follows every blocker of blocker on GitHub, looking for issue. It
// fails if any part of the chain cannot be read.
func (b *Backlog) checkCycle(ctx context.Context, issue, blocker Issue) error {
	visited, queue := map[int64]bool{blocker.ID: true}, []Issue{blocker}
	for len(queue) > 0 {
		it := queue[0]
		queue = queue[1:]
		if it.ID == issue.ID {
			return ErrCycle
		}
		next, err := b.listBlockers(ctx, it)
		if err != nil {
			return fmt.Errorf("check for a cycle: %w", err)
		}
		if len(next) != it.Blockers {
			return fmt.Errorf("check for a cycle: some blockers of %s#%d cannot be read", it.Repo, it.Number)
		}
		for _, n := range next {
			if !visited[n.ID] {
				visited[n.ID] = true
				queue = append(queue, n)
			}
		}
		if len(visited) > maxChain {
			return errors.New("check for a cycle: too many blockers")
		}
	}
	return nil
}

// AddDependency records on GitHub that blocker blocks issue. Repeating it has
// no further effect.
func (b *Backlog) AddDependency(ctx context.Context, issue, blocker Issue) error {
	fresh, err := b.getIssue(ctx, blocker.Repo, blocker.Number)
	if err != nil {
		return err
	}
	if fresh.ID != blocker.ID {
		return errors.New("the blocker is now another issue")
	}
	if err := b.checkCycle(ctx, issue, fresh); err != nil {
		return err
	}
	return b.setDependency(ctx, issue, blocker, true, http.MethodPost, "", map[string]any{"issue_id": blocker.ID})
}

// RemoveDependency undoes AddDependency.
func (b *Backlog) RemoveDependency(ctx context.Context, issue, blocker Issue) error {
	return b.setDependency(ctx, issue, blocker, false, http.MethodDelete, "/"+strconv.FormatInt(blocker.ID, 10), nil)
}

// setDependency writes only if needed, and trusts only what it then reads.
func (b *Backlog) setDependency(ctx context.Context, issue, blocker Issue, want bool, method, suffix string, body any) error {
	is := func() (bool, error) {
		list, err := b.listBlockers(ctx, issue)
		return slices.Contains(ids(list), blocker.ID), err
	}
	if got, err := is(); err != nil || got == want {
		return err
	}
	_, writeErr := b.c.do(ctx, method, issuePath(issue.Repo, issue.Number)+"/dependencies/blocked_by"+suffix, body, nil)
	if writeErr != nil && !uncertain(writeErr) {
		return writeErr
	}
	got, err := is()
	if err != nil || got != want {
		return errors.Join(errors.New("the dependency change is not confirmed"), writeErr, err)
	}
	return nil
}
