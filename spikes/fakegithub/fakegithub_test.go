package fakegithub

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stebennett/nyxsmith/spikes/gitcmd"
)

const repo = "/repos/org/sandbox"

type env struct {
	t         *testing.T
	gh        *Server
	url       string
	statePath string
	remote    string
	work      string
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitcmd.Run(context.Background(), dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func clock() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }

func setup(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	e := &env{t: t, statePath: filepath.Join(dir, "github.json"),
		remote: filepath.Join(dir, "remote.git"), work: filepath.Join(dir, "work")}
	git(t, dir, "init", "-q", "--bare", "-b", "main", e.remote)
	git(t, dir, "clone", "-q", e.remote, e.work)
	git(t, e.work, "checkout", "-q", "-B", "main")
	e.commit("base.txt", "base")
	git(t, e.work, "push", "-q", "origin", "main")
	var err error
	if e.gh, err = Open(e.statePath, "test-token", clock); err != nil {
		t.Fatal(err)
	}
	if err := e.gh.AddRepo(RepoConfig{FullName: "org/sandbox", GitDir: e.remote, DefaultBranch: "main", RequiredCheck: "test"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(e.gh)
	t.Cleanup(srv.Close)
	e.url = srv.URL
	return e
}

func (e *env) commit(file, content string) string {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.work, file), []byte(content+"\n"), 0o600); err != nil {
		e.t.Fatal(err)
	}
	git(e.t, e.work, "add", file)
	git(e.t, e.work, "commit", "-q", "-m", "change "+file)
	return git(e.t, e.work, "rev-parse", "HEAD")
}

// branch pushes a branch made from main with one changed file.
func (e *env) branch(name, file, content string) string {
	e.t.Helper()
	git(e.t, e.work, "checkout", "-q", "-B", name, "origin/main")
	sha := e.commit(file, content)
	git(e.t, e.work, "push", "-q", "origin", name)
	return sha
}

func (e *env) tryCall(method, path string, body any) (int, http.Header, []byte, error) {
	e.t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		e.t.Fatal(err)
	}
	req, err := http.NewRequest(method, e.url+path, bytes.NewReader(b))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer test-token")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer res.Body.Close()
	var buf bytes.Buffer
	_, err = buf.ReadFrom(res.Body)
	return res.StatusCode, res.Header, buf.Bytes(), err
}

func (e *env) call(method, path string, body any, want int) map[string]any {
	e.t.Helper()
	status, _, b, err := e.tryCall(method, path, body)
	if err != nil {
		e.t.Fatal(err)
	}
	if status != want {
		e.t.Fatalf("%s %s = %d %s, want %d", method, path, status, b, want)
	}
	var out map[string]any
	if len(b) > 0 && b[0] == '{' {
		if err := json.Unmarshal(b, &out); err != nil {
			e.t.Fatal(err)
		}
	}
	return out
}

func (e *env) list(path string) ([]map[string]any, http.Header) {
	e.t.Helper()
	status, h, b, err := e.tryCall("GET", path, nil)
	if err != nil || status != 200 {
		e.t.Fatalf("GET %s = %d %s, %v", path, status, b, err)
	}
	var out []map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		e.t.Fatal(err)
	}
	return out, h
}

type obj = map[string]any

func TestIssuesPaginateAndIncludePullRequests(t *testing.T) {
	e := setup(t)
	ids := map[any]bool{}
	for i := range 5 {
		ids[e.call("POST", repo+"/issues", obj{"title": "issue " + strconv.Itoa(i)}, 201)["id"]] = true
	}
	e.branch("feature", "a.txt", "a")
	e.call("POST", repo+"/pulls", obj{"title": "pr", "head": "feature", "base": "main", "draft": true}, 201)
	e.call("PATCH", repo+"/issues/2", obj{"state": "closed", "state_reason": "not_planned"}, 200)

	path, seen, prs := repo+"/issues?state=all&per_page=2&page=1", map[any]bool{}, 0
	for pages := 0; path != ""; pages++ {
		if pages > 5 {
			t.Fatal("pagination does not end")
		}
		items, h := e.list(path)
		for _, it := range items {
			if seen[it["id"]] {
				t.Errorf("issue %v was listed twice", it["id"])
			}
			seen[it["id"]] = true
			if it["pull_request"] != nil {
				prs++
			}
		}
		path = ""
		if link := h.Get("Link"); strings.Contains(link, `rel="next"`) {
			path = strings.TrimPrefix(link[1:strings.Index(link, ">")], e.url)
		}
	}
	if len(seen) != 6 || prs != 1 {
		t.Errorf("listed %d items with %d pull requests, want 6 and 1", len(seen), prs)
	}
	open, _ := e.list(repo + "/issues?per_page=100")
	if len(open) != 5 {
		t.Errorf("default listing has %d items, want 5 open", len(open))
	}
	if got := e.call("GET", repo+"/issues/2", nil, 200)["state_reason"]; got != "not_planned" {
		t.Errorf("state_reason = %v", got)
	}
}

func TestDependenciesUseIssueIDs(t *testing.T) {
	e := setup(t)
	a := e.call("POST", repo+"/issues", obj{"title": "A"}, 201)
	e.call("POST", repo+"/issues", obj{"title": "C, see #1"}, 201)
	if deps, _ := e.list(repo + "/issues/2/dependencies/blocked_by"); len(deps) != 0 {
		t.Errorf("a text mention made a dependency: %v", deps)
	}
	e.call("POST", repo+"/issues/2/dependencies/blocked_by", obj{"issue_id": 999}, 404)
	e.call("POST", repo+"/issues/2/dependencies/blocked_by", obj{"issue_id": a["id"]}, 201)
	e.call("POST", repo+"/issues/2/dependencies/blocked_by", obj{"issue_id": a["id"]}, 422)
	if deps, _ := e.list(repo + "/issues/2/dependencies/blocked_by"); len(deps) != 1 || deps[0]["id"] != a["id"] {
		t.Errorf("blocked_by = %v", deps)
	}
	if deps, _ := e.list(repo + "/issues/1/dependencies/blocking"); len(deps) != 1 {
		t.Errorf("blocking = %v", deps)
	}
	id := strconv.Itoa(int(a["id"].(float64)))
	e.call("DELETE", repo+"/issues/2/dependencies/blocked_by/"+id, nil, 200)
	if deps, _ := e.list(repo + "/issues/2/dependencies/blocked_by"); len(deps) != 0 {
		t.Errorf("dependency was not removed: %v", deps)
	}
}

func TestMergeGuards(t *testing.T) {
	e := setup(t)
	head := e.branch("feature", "a.txt", "a")
	base := git(t, e.remote, "rev-parse", "main")
	pr := e.call("POST", repo+"/pulls", obj{"title": "pr", "head": "feature", "base": "main", "draft": true}, 201)
	e.call("POST", repo+"/pulls", obj{"title": "again", "head": "feature", "base": "main"}, 422)
	merge := repo + "/pulls/1/merge"

	e.call("PUT", merge, obj{"sha": head}, 405) // draft
	e.call("POST", "/graphql", obj{"query": "mutation { markPullRequestReadyForReview }", "variables": obj{"id": pr["node_id"]}}, 200)
	e.call("PUT", merge, obj{"sha": head, "merge_method": "squash"}, 405) // no check
	if err := e.gh.SetCheck("org/sandbox", head, "test", "failure"); err != nil {
		t.Fatal(err)
	}
	e.call("PUT", merge, obj{"sha": head, "merge_method": "squash"}, 405) // failed check
	if err := e.gh.SetCheck("org/sandbox", head, "test", "success"); err != nil {
		t.Fatal(err)
	}
	e.call("PUT", merge, obj{"sha": base, "merge_method": "squash"}, 409) // wrong head
	e.call("PUT", merge, obj{"sha": head, "merge_method": "rebase"}, 405) // method not allowed
	if got := git(t, e.remote, "rev-parse", "main"); got != base {
		t.Fatalf("a rejected merge moved main to %s", got)
	}

	// Another change lands first, so the branch is behind.
	git(t, e.work, "checkout", "-q", "main")
	moved := e.commit("b.txt", "b")
	git(t, e.work, "push", "-q", "origin", "main")
	e.call("PUT", merge, obj{"sha": head, "merge_method": "squash"}, 405)
	if got := git(t, e.remote, "rev-parse", "main"); got != moved {
		t.Fatalf("a stale merge moved main to %s", got)
	}

	git(t, e.work, "checkout", "-q", "feature")
	git(t, e.work, "rebase", "-q", "main")
	git(t, e.work, "push", "-q", "--force", "origin", "feature")
	head = git(t, e.work, "rev-parse", "HEAD")
	e.call("PUT", merge, obj{"sha": head, "merge_method": "squash"}, 405) // the check was for the old head
	if err := e.gh.SetCheck("org/sandbox", head, "test", "success"); err != nil {
		t.Fatal(err)
	}
	sha := e.call("PUT", merge, obj{"sha": head, "merge_method": "squash"}, 200)["sha"]
	if got := git(t, e.remote, "rev-parse", "main"); got != sha {
		t.Errorf("main = %s, want merge commit %v", got, sha)
	}
	if got := git(t, e.remote, "show", "main:a.txt"); got != "a" {
		t.Errorf("merged a.txt = %q", got)
	}
	if got := git(t, e.remote, "rev-parse", "main^"); got != moved {
		t.Errorf("squash parent = %s, want %s", got, moved)
	}
	if got := e.call("GET", repo+"/pulls/1", nil, 200); got["merged"] != true || got["merge_commit_sha"] != sha {
		t.Errorf("pull request after merge = %v", got)
	}
	e.call("PUT", merge, obj{"sha": head}, 405) // already merged
}

func TestMergeConflictIsRejected(t *testing.T) {
	e := setup(t)
	git(t, e.work, "push", "-q", "origin", "main:refs/heads/parent")
	e.branch("one", "same.txt", "one")
	two := e.branch("two", "same.txt", "two")
	git(t, e.work, "push", "-q", "--force", "origin", "one:parent")
	e.call("POST", repo+"/pulls", obj{"title": "stacked", "head": "two", "base": "parent"}, 201)
	e.call("PUT", repo+"/pulls/1/merge", obj{"sha": two}, 405)
}

func TestFaultsHappenOnceAtTheChosenPoint(t *testing.T) {
	e := setup(t)
	inject := func(k FaultKind) {
		t.Helper()
		if err := e.gh.Inject(Fault{Method: "POST", Suffix: "/issues", Kind: k}); err != nil {
			t.Fatal(err)
		}
	}
	count := func() int { items, _ := e.list(repo + "/issues"); return len(items) }

	inject(FailBefore)
	e.call("POST", repo+"/issues", obj{"title": "x"}, 502)
	if n := count(); n != 0 {
		t.Errorf("fail_before created %d issues", n)
	}
	inject(DropAfter)
	if status, _, _, err := e.tryCall("POST", repo+"/issues", obj{"title": "x"}); err == nil {
		t.Errorf("drop_after returned status %d, want a lost connection", status)
	}
	if n := count(); n != 1 {
		t.Errorf("drop_after left %d issues, want 1", n)
	}
	inject(RateLimited)
	status, h, _, err := e.tryCall("POST", repo+"/issues", obj{"title": "y"})
	if err != nil || status != 403 || h.Get("X-RateLimit-Remaining") != "0" || h.Get("X-RateLimit-Reset") == "" {
		t.Errorf("rate limit = %d %v, %v", status, h, err)
	}
	inject(Unauthorized)
	e.call("POST", repo+"/issues", obj{"title": "y"}, 401)
	if n := count(); n != 1 {
		t.Errorf("rejected calls changed the issue count to %d", n)
	}
	e.call("POST", repo+"/issues", obj{"title": "y"}, 201)
	if err := e.gh.Inject(Fault{Method: "POST", Suffix: "/issues", Kind: "typo"}); err == nil {
		t.Error("an unknown fault was accepted")
	}
}

func TestStateSurvivesRestart(t *testing.T) {
	e := setup(t)
	want := e.call("POST", repo+"/issues", obj{"title": "kept"}, 201)
	gh, err := Open(e.statePath, "test-token", clock)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(gh)
	defer srv.Close()
	e.url = srv.URL
	if got := e.call("GET", repo+"/issues/1", nil, 200); got["id"] != want["id"] || got["title"] != "kept" {
		t.Errorf("after restart = %v, want %v", got, want)
	}
	if next := e.call("POST", repo+"/issues", obj{"title": "new"}, 201); next["id"] == want["id"] || next["number"] != 2.0 {
		t.Errorf("new issue reuses an identity: %v", next)
	}
}

func TestRejectsBadRequests(t *testing.T) {
	e := setup(t)
	res, err := http.Get(e.url + repo + "/issues")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Errorf("no token = %d, want 401", res.StatusCode)
	}
	e.call("GET", "/repos/other/repo/issues", nil, 404)
	e.call("POST", repo+"/issues", obj{"title": ""}, 422)
	e.call("GET", repo+"/issues/77", nil, 404)
	e.call("POST", repo+"/pulls", obj{"title": "x", "head": "missing", "base": "main"}, 422)
}
