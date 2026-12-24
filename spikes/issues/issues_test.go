package issues

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stebennett/nyxsmith/spikes/evidence"
	"github.com/stebennett/nyxsmith/spikes/fakegithub"
	"github.com/stebennett/nyxsmith/spikes/fixtures"
)

const other = "nyxsmith-fixtures/sandbox-b"

// env is a fresh fixture, its fake GitHub and a backlog that reads from it.
type env struct {
	*testing.T
	ctx     context.Context
	m       *fixtures.Manifest
	gh      *fakegithub.Server
	url     string
	mu      sync.Mutex // guards now and calls: a dropped connection does not order its two ends
	now     time.Time
	calls   []string // "METHOD path?query status" for each request
	hook    func(w http.ResponseWriter, r *http.Request) bool
	journal string
	b       *Backlog
	// github makes changes outside the harness.
	github *Backlog
}

func itoa(n int) string     { return strconv.Itoa(n) }
func i64toa(n int64) string { return strconv.FormatInt(n, 10) }

func setup(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	e := &env{T: t, ctx: t.Context(), now: time.Now().Add(time.Hour).Truncate(time.Second),
		journal: filepath.Join(dir, "journal.json")}
	var err error
	if e.m, err = fixtures.Create(e.ctx, fixtures.Options{Dir: filepath.Join(dir, "fixture"), Repo: "nyxsmith-fixtures/sandbox-a"}); err != nil {
		t.Fatal(err)
	}
	if e.gh, err = fakegithub.Open(e.m.State, fixtures.GitHubToken, e.clock); err != nil {
		t.Fatal(err)
	}
	if err := e.gh.AddRepo(fakegithub.RepoConfig{FullName: other, GitDir: e.m.Remote, DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Record the call before replying, so that the test always sees it.
		rec := httptest.NewRecorder()
		func() {
			defer func() {
				e.mu.Lock()
				defer e.mu.Unlock()
				e.calls = append(e.calls, r.Method+" "+r.URL.RequestURI()+" "+http.StatusText(rec.Code))
			}()
			if e.hook == nil || !e.hook(rec, r) {
				e.gh.ServeHTTP(rec, r)
			}
		}()
		maps.Copy(w.Header(), rec.Header())
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	}))
	t.Cleanup(srv.Close)
	e.url = srv.URL
	e.b = e.open(e.journal)
	e.github = e.open(filepath.Join(dir, "outside.json"))
	return e
}

func (e *env) clock() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.now
}

func (e *env) advance(d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.now = e.now.Add(d)
}

// open returns a new backlog, as after a restart when the journal exists.
func (e *env) open(journal string) *Backlog {
	e.Helper()
	c, err := NewClient(e.url, fixtures.GitHubToken, e.clock)
	if err != nil {
		e.Fatal(err)
	}
	j, err := OpenJournal(journal)
	if err != nil {
		e.Fatal(err)
	}
	return NewBacklog(c, j, Options{Repo: e.m.Repo, RepoID: e.m.RepoID, PageSize: 4})
}

func (e *env) sync(full bool) []Event {
	e.Helper()
	ev, err := e.b.Sync(e.ctx, full)
	if err != nil {
		e.Fatal(err)
	}
	return ev
}

func (e *env) get(letter string) Issue {
	e.Helper()
	it, err := e.github.Get(e.ctx, e.m.Issues[letter].Number)
	if err != nil {
		e.Fatal(err)
	}
	return it
}

// outside changes an issue as a person using GitHub directly would.
func (e *env) outside(letter, field string, value any) {
	e.Helper()
	e.advance(time.Minute)
	e.send("PATCH", "/repos/"+e.m.Repo+"/issues/"+itoa(e.m.Issues[letter].Number), map[string]any{field: value})
}

func (e *env) send(method, path string, body any) {
	e.Helper()
	if _, err := e.github.c.do(e.ctx, method, path, body, nil); err != nil {
		e.Fatal(err)
	}
}

func (e *env) link(blocked, blocker string) {
	e.Helper()
	e.send("POST", "/repos/"+e.m.Repo+"/issues/"+itoa(e.m.Issues[blocked].Number)+"/dependencies/blocked_by",
		map[string]any{"issue_id": e.m.Issues[blocker].ID})
}

func (e *env) inject(method, suffix string, k fakegithub.FaultKind) {
	e.Helper()
	if err := e.gh.Inject(fakegithub.Fault{Method: method, Suffix: suffix, Kind: k}); err != nil {
		e.Fatal(err)
	}
}

func (e *env) count(prefix string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, c := range e.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// titled counts the issues on GitHub with a title.
func (e *env) titled(title string) int {
	e.Helper()
	fresh := e.open(filepath.Join(e.TempDir(), "count.json"))
	if _, err := fresh.Sync(e.ctx, true); err != nil {
		e.Fatal(err)
	}
	n := 0
	for _, c := range fresh.Cards {
		if c.Issue.Title == title {
			n++
		}
	}
	return n
}

func (e *env) approve(letter, key string) {
	e.Helper()
	body := "Approved text for " + letter + "\n- [ ] criterion"
	op, conflicts, err := e.b.Edit(e.ctx, key, e.get(letter), Change{Body: &body})
	if err != nil || len(conflicts) > 0 || op.State != Done {
		e.Fatalf("edit = %+v %v %v", op, conflicts, err)
	}
	e.sync(true)
	if err := e.b.Approve(e.ctx, key); err != nil {
		e.Fatal(err)
	}
}

func (e *env) holds(letter string) []string {
	e.Helper()
	h, err := e.b.Holds(e.ctx, e.get(letter))
	if err != nil {
		e.Fatal(err)
	}
	return h
}

func (e *env) wantHold(letter, text string) {
	e.Helper()
	if h := e.holds(letter); !slices.ContainsFunc(h, func(s string) bool { return strings.Contains(s, text) }) {
		e.Errorf("holds on %s = %q, want one with %q", letter, h, text)
	}
}

func (e *env) wantFree(letter string) {
	e.Helper()
	if h := e.holds(letter); len(h) != 0 {
		e.Errorf("holds on %s = %q, want none", letter, h)
	}
}

func has(ev []Event, id int64, k EventKind) bool {
	return slices.Contains(ev, Event{IssueID: id, Number: numberOf(ev, id), Kind: k})
}

func numberOf(ev []Event, id int64) int {
	for _, e := range ev {
		if e.IssueID == id {
			return e.Number
		}
	}
	return 0
}

// record saves an evidence record when NYXSMITH_EVIDENCE names a folder.
func (e *env) record(caseID, observed string, assertions ...string) {
	e.Helper()
	dir := os.Getenv("NYXSMITH_EVIDENCE")
	if dir == "" || e.Failed() {
		return
	}
	_, err := evidence.Write(dir, evidence.Record{RunID: e.m.RunID, CaseID: "P0-06/" + caseID,
		DateUTC: time.Now().UTC().Format(time.RFC3339), Status: evidence.Pass, Source: evidence.Simulated,
		Adapter: "fakegithub", Protocol: "REST 2026-03-10, from documentation", RepoFixture: e.m.BaseSHA,
		Procedure: "go test ./spikes/issues -run " + e.Name(), Observed: observed, Assertions: assertions,
		Limitations: []string{"No real GitHub repository was used (D-6)"}, DecisionImpact: "ADR-002", ReviewedBy: "pending",
	}, evidence.NewRedactor(fixtures.GitHubToken))
	if err != nil {
		e.Error(err)
	}
}

func Test0601SyncImportsEveryIssueOnce(t *testing.T) {
	e := setup(t)
	first := e.sync(false)
	if len(e.b.Cards) != 18 || len(first) != 18 {
		t.Fatalf("imported %d cards with %d events, want 18", len(e.b.Cards), len(first))
	}
	for id, c := range e.b.Cards {
		if c.Issue.ID != id || c.Issue.Pull || c.Stage != "Backlog" || c.Approved != "" {
			t.Errorf("card %d = %+v", id, c)
		}
	}
	for l, want := range e.m.Issues {
		if c := e.b.Cards[want.ID]; c == nil || c.Issue.Number != want.Number {
			t.Errorf("issue %s was not imported under its ID", l)
		}
	}
	if e.count("GET /repos/"+e.m.Repo+"/issues?") < 5 {
		t.Errorf("expected at least 5 pages, calls: %q", e.calls)
	}

	e.calls = nil
	if ev := e.sync(true); len(ev) != 0 || len(e.b.Cards) != 18 {
		t.Errorf("repeat sync = %v with %d cards", ev, len(e.b.Cards))
	}
	e.calls = nil
	e.sync(true)
	for _, c := range e.calls {
		if !strings.HasSuffix(c, "Not Modified") {
			t.Errorf("unchanged data was downloaded again: %s", c)
		}
	}

	// Changes made on GitHub arrive without starting any work.
	e.advance(time.Minute)
	e.send("POST", "/repos/"+e.m.Repo+"/issues", map[string]any{"title": "made outside"})
	e.outside("F", "state", "open")
	ev := e.sync(false)
	f := e.m.Issues["F"].ID
	if len(e.b.Cards) != 19 || !has(ev, f, Reopened) || len(ev) != 2 {
		t.Errorf("events = %v with %d cards", ev, len(e.b.Cards))
	}
	for _, c := range e.b.Cards {
		if c.Stage != "Backlog" {
			t.Errorf("#%d started by itself: %s", c.Issue.Number, c.Stage)
		}
	}
	e.record("06.1", "18 issues over 5 or more pages; repeat sync gave no events and only 304 replies",
		"IDs unique", "pull request excluded", "outside creation and reopening detected", "no card left Backlog")
}

func Test0601FailedSyncKeepsTheBoard(t *testing.T) {
	e := setup(t)
	e.sync(true)
	last := e.b.LastSync
	e.outside("A", "title", "changed")
	n := 0
	e.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/issues") {
			if n++; n == 3 {
				http.Error(w, "{}", http.StatusBadGateway)
				return true
			}
		}
		return false
	}
	if _, err := e.b.Sync(e.ctx, true); err == nil {
		t.Fatal("a sync with a failed page succeeded")
	}
	if got := e.b.Cards[e.m.Issues["A"].ID].Issue.Title; got == "changed" || len(e.b.Cards) != 18 || !e.b.LastSync.Equal(last) || e.b.LastErr == nil {
		t.Errorf("after a partial sync: title %q, %d cards, last sync %v, error %v", got, len(e.b.Cards), e.b.LastSync, e.b.LastErr)
	}
	e.hook = nil
	if ev := e.sync(false); !has(ev, e.m.Issues["A"].ID, Updated) || e.b.LastErr != nil {
		t.Errorf("recovery missed the change: %v, %v", ev, e.b.LastErr)
	}
}

func Test0601RateLimitStopsRequests(t *testing.T) {
	e := setup(t)
	e.inject("GET", "/issues", fakegithub.RateLimited)
	if _, err := e.b.Sync(e.ctx, true); err == nil {
		t.Fatal("a rate limited sync succeeded")
	}
	e.calls = nil
	if _, err := e.b.Sync(e.ctx, true); err == nil || len(e.calls) != 0 {
		t.Errorf("sync before the reset = %v after requests %q", err, e.calls)
	}
	e.advance(2 * time.Minute)
	e.sync(true)
}

func Test0601RefusesAnotherRepositoryOrHost(t *testing.T) {
	e := setup(t)
	e.b.o.RepoID++
	if _, err := e.b.Sync(e.ctx, true); err == nil || len(e.b.Cards) != 0 {
		t.Errorf("synced a repository with another ID: %v", err)
	}
	e.b.o.RepoID--

	var stolen string
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stolen = r.Header.Get("Authorization")
	}))
	defer evil.Close()
	e.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/issues") {
			return false
		}
		w.Header().Set("Link", "<"+evil.URL+`/next>; rel="next"`)
		_, _ = w.Write([]byte("[]"))
		return true
	}
	if _, err := e.b.Sync(e.ctx, true); err == nil {
		t.Error("followed a page link to another host")
	}
	if e.count("GET /next") != 0 {
		t.Error("requested another host's page from this host")
	}
	// Go would resend a redirected POST as a GET and report success.
	e.hook = func(w http.ResponseWriter, r *http.Request) bool {
		http.Redirect(w, r, evil.URL+"/moved", http.StatusMovedPermanently)
		return true
	}
	if op, err := e.b.Create(e.ctx, "k", Draft{Title: "moved"}); err == nil || op.State != Pending {
		t.Errorf("redirected create = %+v, %v", op, err)
	}
	if stolen != "" {
		t.Error("the token was sent to another host")
	}
}

func Test0601MissingIssueIsFlagged(t *testing.T) {
	e := setup(t)
	e.sync(true)
	gone := e.m.Issues["B"]
	e.hook = func(w http.ResponseWriter, r *http.Request) bool {
		rec := httptest.NewRecorder()
		if !strings.HasSuffix(r.URL.Path, "/issues") {
			return false
		}
		r.Header.Del("If-None-Match")
		e.gh.ServeHTTP(rec, r)
		body := strings.ReplaceAll(rec.Body.String(), `"id":`+i64toa(gone.ID)+`,`, `"id":1,"pull_request":{},`)
		if l := rec.Header().Get("Link"); l != "" {
			w.Header().Set("Link", l)
		}
		_, _ = w.Write([]byte(body))
		return true
	}
	if ev := e.sync(false); has(ev, gone.ID, Missing) {
		t.Error("an incremental sync cannot tell that an issue is missing")
	}
	if ev := e.sync(true); !has(ev, gone.ID, Missing) || e.b.Cards[gone.ID] == nil || !e.b.Cards[gone.ID].Missing {
		t.Errorf("missing issue was not flagged: %v", ev)
	}
}

func Test0602CreateAndEditReadBack(t *testing.T) {
	e := setup(t)
	op, err := e.b.Create(e.ctx, "new-1", Draft{Title: "Add Abs", Body: "Problem\n\n- [ ] works", Labels: []string{"feature"}})
	if err != nil || op.State != Done || op.IssueID == 0 {
		t.Fatalf("create = %+v, %v", op, err)
	}
	read := func() Issue {
		it, err := e.github.Get(e.ctx, op.Number)
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	it := read()
	if it.ID != op.IssueID || it.Title != "Add Abs" || it.Requirements() != "Problem\n\n- [ ] works" || !slices.Equal(it.Labels, []string{"feature"}) {
		t.Errorf("created %+v", it)
	}
	title, body := "Add Abs helper", "Problem\n\n- [ ] works for zero"
	for i, step := range []struct {
		change Change
		want   func(*Issue)
	}{
		{Change{Title: &title}, func(w *Issue) { w.Title = title }},
		{Change{Body: &body}, func(w *Issue) { w.Body = strings.Replace(w.Body, "- [ ] works", "- [ ] works for zero", 1) }},
		{Change{AddLabels: []string{"priority: high"}}, func(w *Issue) { w.Labels = []string{"feature", "priority: high"} }},
		{Change{AddLabels: []string{"priority: low"}, DropLabels: []string{"priority: high"}}, func(w *Issue) { w.Labels = []string{"feature", "priority: low"} }},
	} {
		want := read()
		op, conflicts, err := e.b.Edit(e.ctx, "edit-"+itoa(i), want, step.change)
		if err != nil || op.State != Done || len(conflicts) > 0 {
			t.Fatalf("edit %d = %+v %v %v", i, op, conflicts, err)
		}
		step.want(&want)
		if got := read(); got.Title != want.Title || got.Body != want.Body || !slices.Equal(got.Labels, want.Labels) || got.State != want.State {
			t.Errorf("edit %d left %+v, want %+v", i, got, want)
		}
	}
	e.record("06.2", "Create and separate title, body and label edits confirmed by a second client",
		"unrelated fields unchanged", "see also Test0602StaleEditIsNotSent")
}

func Test0602StaleEditIsNotSent(t *testing.T) {
	e := setup(t)
	base := e.get("E")
	e.outside("E", "body", "Edited on GitHub")
	e.outside("E", "labels", []string{"mine"})
	proposed := "Edited in the harness"
	e.calls = nil
	op, conflicts, err := e.b.Edit(e.ctx, "stale", base, Change{Body: &proposed})
	want := FieldConflict{Field: "body", Base: base.Requirements(), Remote: "Edited on GitHub", Proposed: proposed}
	if err != nil || op.State != Conflict || !slices.Equal(conflicts, []FieldConflict{want}) {
		t.Errorf("edit = %+v %v %v", op, conflicts, err)
	}
	if e.count("PATCH") != 0 || e.get("E").Body != "Edited on GitHub" {
		t.Error("a stale edit was written")
	}

	// A change to another field is kept and does not conflict.
	title := "New title"
	if op, conflicts, err := e.b.Edit(e.ctx, "other-field", base, Change{Title: &title, AddLabels: []string{"bug"}}); err != nil || op.State != Done || len(conflicts) != 0 {
		t.Fatalf("edit = %+v %v %v", op, conflicts, err)
	}
	if got := e.get("E"); got.Title != title || got.Body != "Edited on GitHub" || !slices.Equal(got.Labels, []string{"bug", "mine"}) {
		t.Errorf("after edit: %+v", got)
	}
}

func Test0602RaceAfterTheReadIsDetectedNotPrevented(t *testing.T) {
	e := setup(t)
	base := e.get("E")
	e.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != "PATCH" {
			return false
		}
		e.gh.ServeHTTP(w, r)
		e.hook = nil // somebody else writes before the harness reads back
		e.outside("E", "body", "Their text")
		return true
	}
	mine := "My text"
	op, _, err := e.b.Edit(e.ctx, "race", base, Change{Body: &mine})
	if err != nil || op.State != Conflict || e.get("E").Body != "Their text" {
		t.Errorf("edit = %+v, %v; body %q", op, err, e.get("E").Body)
	}
	if err := e.b.Approve(e.ctx, "race"); err == nil {
		t.Error("an unconfirmed edit was approved")
	}
}

func Test0602DroppedLabelsAreReported(t *testing.T) {
	e := setup(t)
	e.hook = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "POST" {
			e.hook = nil
			e.send("POST", "/repos/"+e.m.Repo+"/issues", map[string]any{"title": "x"})
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":` + i64toa(e.latest().ID) + `,"number":` + itoa(e.latest().Number) + `}`))
			return true
		}
		return false
	}
	op, err := e.b.Create(e.ctx, "k", Draft{Title: "x", Labels: []string{"bug"}})
	if err != nil || op.State != Conflict || op.IssueID == 0 {
		t.Errorf("create with dropped labels = %+v, %v", op, err)
	}
	e.sync(true)
	if err := e.b.Approve(e.ctx, "k"); err == nil {
		t.Error("approved an issue that differs from its draft")
	}
}

func (e *env) latest() Issue {
	e.Helper()
	fresh := e.open(filepath.Join(e.TempDir(), "latest.json"))
	if _, err := fresh.Sync(e.ctx, true); err != nil {
		e.Fatal(err)
	}
	var last Issue
	for _, c := range fresh.Cards {
		if c.Issue.Number > last.Number {
			last = c.Issue
		}
	}
	return last
}

func Test0603NativeDependencies(t *testing.T) {
	e := setup(t)
	e.sync(true)
	a, b, c := e.get("A"), e.get("B"), e.get("C")
	blockers := func() []int64 {
		e.sync(true)
		ids := []int64{}
		for _, it := range e.b.Cards[c.ID].BlockedBy {
			ids = append(ids, it.ID)
		}
		return ids
	}
	if got := blockers(); !slices.Equal(got, []int64{a.ID}) {
		t.Fatalf("C is blocked by %v, want A", got)
	}
	for range 2 { // a repeat has no further effect
		if err := e.b.RemoveDependency(e.ctx, c, a); err != nil {
			t.Fatal(err)
		}
	}
	if got := blockers(); len(got) != 0 {
		t.Errorf("after removal C is blocked by %v", got)
	}
	for range 2 {
		if err := e.b.AddDependency(e.ctx, c, a); err != nil {
			t.Fatal(err)
		}
	}
	if got := blockers(); !slices.Equal(got, []int64{a.ID}) {
		t.Errorf("after adding again C is blocked by %v", got)
	}
	e.outside("B", "body", "Blocked by #"+itoa(a.Number)+". Depends on #"+itoa(c.Number))
	e.sync(true)
	if got := e.b.Cards[b.ID].BlockedBy; len(got) != 0 {
		t.Errorf("a text mention became a dependency: %v", got)
	}

	// A lost reply is settled by reading the relationship.
	e.inject("POST", "/dependencies/blocked_by", fakegithub.DropAfter)
	if err := e.b.AddDependency(e.ctx, b, a); err != nil {
		t.Errorf("add with a lost reply = %v", err)
	}
	e.inject("POST", "/dependencies/blocked_by", fakegithub.DropBefore)
	if err := e.b.AddDependency(e.ctx, b, c); err == nil {
		t.Error("an edge that was never written was reported as added")
	}
	e.record("06.3", "Dependency read, removed and added again; a mention in text had no effect",
		"see also Test0603CyclesAreRejectedBeforeWriting and Test0603ImportedCycleIsQuarantined")
}

func Test0603CyclesAreRejectedBeforeWriting(t *testing.T) {
	e := setup(t)
	e.link("D", "C") // D <- C <- A
	a, d := e.get("A"), e.get("D")
	e.calls = nil
	for _, blocker := range []Issue{a, e.get("C"), d} {
		if err := e.b.AddDependency(e.ctx, a, blocker); !errors.Is(err, ErrCycle) {
			t.Errorf("A blocked by %q = %v, want ErrCycle", blocker.Title, err)
		}
	}
	if e.count("POST") != 0 {
		t.Error("a cycle was sent to GitHub")
	}

	// A chain that cannot be read in full might hide a cycle.
	e.send("POST", "/repos/"+other+"/issues", map[string]any{"title": "far"})
	far := e.far()
	e.send("POST", "/repos/"+e.m.Repo+"/issues/"+itoa(d.Number)+"/dependencies/blocked_by", map[string]any{"issue_id": far.ID})
	if err := e.gh.Hide(other, true); err != nil {
		t.Fatal(err)
	}
	e.calls = nil
	if err := e.b.AddDependency(e.ctx, e.get("B"), e.get("D")); err == nil || errors.Is(err, ErrCycle) || e.count("POST") != 0 {
		t.Errorf("dependency on a partly hidden chain = %v", err)
	}
}

// far returns issue 1 of the other repository.
func (e *env) far() Issue {
	e.Helper()
	it, err := e.github.getIssue(e.ctx, other, 1)
	if err != nil {
		e.Fatal(err)
	}
	return it
}

func Test0603ImportedCycleIsQuarantined(t *testing.T) {
	e := setup(t)
	e.approve("B", "approve-b")
	e.approve("C", "approve-c")
	e.link("A", "C") // made outside the harness: A and C now block each other
	e.link("D", "C")
	e.sync(true)
	q := e.b.Quarantined()
	if len(q) != 2 || !q[e.m.Issues["A"].ID] || !q[e.m.Issues["C"].ID] {
		t.Errorf("quarantined %v, want A and C only", q)
	}
	e.wantHold("C", "cycle")
	e.outside("A", "state", "closed") // completing one member does not repair the cycle
	e.sync(true)
	e.wantHold("C", "cycle")
	e.wantFree("B")
}

func Test0603DependencyChangesNeedAFullRead(t *testing.T) {
	e := setup(t)
	e.approve("B", "approve-b")
	e.wantFree("B")
	e.advance(10 * time.Minute) // beyond the overlap that each sync reads again
	e.outside("D", "title", "later")
	e.sync(false)
	e.link("B", "A") // does not change updated_at in the fake; GitHub does not say
	if ev := e.sync(false); has(ev, e.m.Issues["B"].ID, DependenciesChanged) {
		t.Fatal("the fake now reports a new dependency as an update")
	}
	e.wantHold("B", "is open") // the check before dispatch reads GitHub again
	if ev := e.sync(true); !has(ev, e.m.Issues["B"].ID, DependenciesChanged) {
		t.Errorf("a full sync missed the new dependency: %v", ev)
	}
}

func Test0604LifecycleAndMaterialChange(t *testing.T) {
	e := setup(t)
	id := func(l string) int64 { return e.m.Issues[l].ID }
	e.sync(true)
	e.wantHold("A", "not approved")
	e.approve("A", "approve-a")
	e.wantFree("A")

	e.outside("A", "labels", []string{"priority: high"})
	if ev := e.sync(false); !slices.Equal(ev, []Event{{id("A"), e.m.Issues["A"].Number, Updated}}) {
		t.Errorf("priority change = %v", ev)
	}
	e.wantFree("A")

	approved := e.get("A").Body
	e.outside("A", "body", strings.ReplaceAll(approved, "\n", "\r\n"))
	e.sync(false)
	e.wantFree("A") // only the line endings differ
	e.outside("A", "body", approved+"\n- [ ] another criterion")
	if ev := e.sync(false); !has(ev, id("A"), RequirementsChanged) {
		t.Errorf("criteria change = %v", ev)
	}
	e.wantHold("A", "changed since approval")
	e.outside("A", "body", approved)
	e.sync(false)
	e.wantFree("A")

	e.outside("A", "state", "closed")
	if ev := e.sync(false); !has(ev, id("A"), Closed) || e.b.Cards[id("A")].Issue.Reason != "completed" {
		t.Errorf("completed = %v, %+v", ev, e.b.Cards[id("A")].Issue)
	}
	e.wantHold("A", "closed")
	e.send("PATCH", "/repos/"+e.m.Repo+"/issues/"+itoa(e.m.Issues["B"].Number), map[string]any{"state": "closed", "state_reason": "not_planned"})
	e.sync(true)
	if got := e.b.Cards[id("B")].Issue.Reason; got != "not_planned" {
		t.Errorf("B closed as %q", got)
	}
	e.outside("A", "state", "open")
	if ev := e.sync(false); !has(ev, id("A"), Reopened) {
		t.Errorf("reopened = %v", ev)
	}
	e.wantHold("A", "not approved") // an old approval is not reused

	// Closing and reopening between two syncs still shows as reopened.
	e.approve("D", "approve-d")
	e.outside("D", "state", "closed")
	e.outside("D", "state", "open")
	if ev := e.sync(false); !has(ev, id("D"), Reopened) {
		t.Errorf("quick close and reopen = %v", ev)
	}
	e.wantHold("D", "not approved")
	e.record("06.4", "Completed, not planned, reopened, label-only and criteria changes each gave a different result",
		"approval lost on reopen", "line endings ignored", "see also Test0604BlockersNeedVerifiedCompletion")
}

func Test0604BlockersNeedVerifiedCompletion(t *testing.T) {
	e := setup(t)
	e.approve("C", "approve-c")
	e.wantHold("C", "is open")
	e.outside("A", "state", "closed")
	e.wantFree("C")
	e.outside("A", "state_reason", "duplicate")
	e.wantHold("C", "duplicate")

	e.approve("E", "approve-e") // blocked by F, which is closed as not planned
	e.wantHold("E", "not_planned")
	e.b.ResolveBlocker(e.get("E"), e.get("F"))
	e.wantFree("E")
	e.outside("F", "state", "open")
	e.wantHold("E", "is open") // the driver's decision was about the closed issue

	// A blocker in another repository, then without access to it.
	e.approve("B", "approve-b")
	e.send("POST", "/repos/"+other+"/issues", map[string]any{"title": "far"})
	if err := e.b.AddDependency(e.ctx, e.get("B"), e.far()); err != nil {
		t.Fatal(err)
	}
	e.wantHold("B", "is open")
	e.send("PATCH", "/repos/"+other+"/issues/1", map[string]any{"state": "closed"})
	e.wantFree("B")
	if err := e.gh.Hide(other, true); err != nil {
		t.Fatal(err)
	}
	e.wantHold("B", "cannot be read")

	b := e.get("B")
	e.inject("GET", "/dependencies/blocked_by", fakegithub.FailBefore)
	if h, err := e.b.Holds(e.ctx, b); err == nil || len(h) == 0 {
		t.Errorf("holds without GitHub = %q, %v; want a hold and an error", h, err)
	}
}

func Test0605InterruptedCreateNeverDuplicates(t *testing.T) {
	d := Draft{Title: "Only once", Body: "text"}
	t.Run("lost reply", func(t *testing.T) {
		e := setup(t)
		e.inject("POST", "/issues", fakegithub.DropAfter)
		op, err := e.b.Create(e.ctx, "k", d)
		if err != nil || op.State != Done {
			t.Fatalf("create = %+v, %v", op, err)
		}
		again, err := e.b.Create(e.ctx, "k", d)
		if err != nil || again.IssueID != op.IssueID || e.count("POST") != 1 || e.titled(d.Title) != 1 {
			t.Errorf("repeat = %+v, %v; %d issues", again, err, e.titled(d.Title))
		}
		if _, err := e.b.Create(e.ctx, "k", Draft{Title: "Different"}); !errors.Is(err, ErrKeyReused) {
			t.Errorf("the same key with another draft = %v", err)
		}
		e.record("06.5", "Issue created once although the reply was lost", "found by its marker", "one POST",
			"see also the other Test0605 tests")
	})
	t.Run("restart while GitHub is unreachable", func(t *testing.T) {
		e := setup(t)
		e.inject("POST", "/issues", fakegithub.DropAfter)
		e.inject("GET", "/issues", fakegithub.FailBefore)
		if op, err := e.b.Create(e.ctx, "k", d); err == nil || op.State != Sent {
			t.Fatalf("create = %+v, %v", op, err)
		}
		op, err := e.open(e.journal).Create(e.ctx, "k", d)
		if err != nil || op.State != Done || e.count("POST") != 1 || e.titled(d.Title) != 1 {
			t.Errorf("after restart = %+v, %v; %d issues", op, err, e.titled(d.Title))
		}
	})
	t.Run("rejected", func(t *testing.T) {
		e := setup(t)
		e.inject("POST", "/issues", fakegithub.Unauthorized)
		if op, err := e.b.Create(e.ctx, "k", d); err == nil || op.State != Pending {
			t.Fatalf("create = %+v, %v", op, err)
		}
		if op, err := e.b.Create(e.ctx, "k", d); err != nil || op.State != Done || e.titled(d.Title) != 1 {
			t.Errorf("retry = %+v, %v", op, err)
		}
	})
	for _, k := range []fakegithub.FaultKind{fakegithub.DropBefore, fakegithub.FailBefore} {
		t.Run("uncertain "+string(k), func(t *testing.T) {
			e := setup(t)
			e.inject("POST", "/issues", k)
			for range 2 { // asking again must not send again
				if op, err := e.b.Create(e.ctx, "k", d); err != nil || op.State != Ambiguous {
					t.Fatalf("create = %+v, %v", op, err)
				}
			}
			if e.count("POST") != 1 {
				t.Errorf("sent %d times without the driver", e.count("POST"))
			}
			if op, err := e.b.ConfirmNotCreated(e.ctx, "k"); err != nil || op.State != Done || e.titled(d.Title) != 1 {
				t.Errorf("after the driver confirms = %+v, %v", op, err)
			}
		})
	}
	t.Run("late arrival", func(t *testing.T) {
		e := setup(t)
		e.hook = func(w http.ResponseWriter, r *http.Request) bool { // the new issue is not listed yet
			if r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/issues") {
				_, _ = w.Write([]byte("[]"))
				return true
			}
			return false
		}
		e.inject("POST", "/issues", fakegithub.DropAfter)
		if op, err := e.b.Create(e.ctx, "k", d); err != nil || op.State != Ambiguous {
			t.Fatalf("create = %+v, %v", op, err)
		}
		e.hook = nil
		if op, err := e.b.ConfirmNotCreated(e.ctx, "k"); err != nil || op.State != Done || e.titled(d.Title) != 1 {
			t.Errorf("confirm after it appeared = %+v, %v; %d issues", op, err, e.titled(d.Title))
		}
	})
	t.Run("copied marker", func(t *testing.T) {
		e := setup(t)
		e.inject("POST", "/issues", fakegithub.DropAfter)
		e.inject("GET", "/issues", fakegithub.FailBefore)
		_, _ = e.b.Create(e.ctx, "k", d)
		body := ""
		for _, c := range e.latestCards() {
			if c.Title == d.Title {
				body = c.Body
			}
		}
		e.outside("B", "body", body)
		if op, err := e.b.Create(e.ctx, "k", d); err != nil || op.State != Conflict || len(op.Candidates) != 2 {
			t.Errorf("two issues with the marker = %+v, %v", op, err)
		}
	})
}

func (e *env) latestCards() []Issue {
	fresh := e.open(filepath.Join(e.TempDir(), "all.json"))
	if _, err := fresh.Sync(e.ctx, true); err != nil {
		e.Fatal(err)
	}
	var out []Issue
	for _, c := range fresh.Cards {
		out = append(out, c.Issue)
	}
	return out
}

func Test0605InterruptedEditIsReadBeforeRetry(t *testing.T) {
	body := "Approved text"
	path := func(e *env) string { return "/issues/" + itoa(e.m.Issues["A"].Number) }
	t.Run("lost reply", func(t *testing.T) {
		e := setup(t)
		e.inject("PATCH", path(e), fakegithub.DropAfter)
		op, _, err := e.b.Edit(e.ctx, "k", e.get("A"), Change{Body: &body})
		if err != nil || op.State != Done || e.count("PATCH") != 1 || e.get("A").Body != body {
			t.Errorf("edit = %+v, %v", op, err)
		}
	})
	t.Run("not applied, then retried", func(t *testing.T) {
		e := setup(t)
		base := e.get("A")
		e.sync(true)
		e.inject("PATCH", path(e), fakegithub.DropBefore)
		if op, _, err := e.b.Edit(e.ctx, "k", base, Change{Body: &body}); err != nil || op.State != Ambiguous {
			t.Fatalf("edit = %+v, %v", op, err)
		}
		if err := e.b.Approve(e.ctx, "k"); err == nil {
			t.Error("an uncertain write was approved")
		}
		e.wantHold("A", "not approved")
		if op, _, err := e.open(e.journal).Edit(e.ctx, "k", base, Change{Body: &body}); err != nil || op.State != Done || e.get("A").Body != body {
			t.Errorf("retry after restart = %+v, %v", op, err)
		}
	})
	t.Run("edited by someone else before the retry", func(t *testing.T) {
		e := setup(t)
		base := e.get("A")
		e.inject("PATCH", path(e), fakegithub.DropBefore)
		_, _, _ = e.b.Edit(e.ctx, "k", base, Change{Body: &body})
		e.outside("A", "body", "Their text")
		op, conflicts, err := e.b.Edit(e.ctx, "k", base, Change{Body: &body})
		if err != nil || op.State != Conflict || len(conflicts) != 1 || e.get("A").Body != "Their text" {
			t.Errorf("retry = %+v %v %v; body %q", op, conflicts, err, e.get("A").Body)
		}
	})
	t.Run("approval needs the text that was confirmed", func(t *testing.T) {
		e := setup(t)
		e.sync(true)
		if op, _, err := e.b.Edit(e.ctx, "k", e.get("A"), Change{Body: &body}); err != nil || op.State != Done {
			t.Fatalf("edit = %+v, %v", op, err)
		}
		e.outside("A", "body", "Their text")
		if err := e.b.Approve(e.ctx, "k"); err == nil {
			t.Error("approved text that is no longer on GitHub")
		}
	})
}
