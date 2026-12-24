package fakegithub

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func (e *env) conditional(path, etag string) (int, string) {
	e.t.Helper()
	req, err := http.NewRequest("GET", e.url+path, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer test-token")
	req.Header.Set("If-None-Match", etag)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode, res.Header.Get("ETag")
}

func TestConditionalRequests(t *testing.T) {
	e := setup(t)
	e.call("POST", repo+"/issues", obj{"title": "A"}, 201)
	status, tag := e.conditional(repo+"/issues", "")
	if status != 200 || tag == "" {
		t.Fatalf("first read = %d with ETag %q", status, tag)
	}
	if status, _ := e.conditional(repo+"/issues", tag); status != 304 {
		t.Errorf("unchanged list = %d, want 304", status)
	}
	e.call("PATCH", repo+"/issues/1", obj{"title": "B"}, 200)
	if status, _ := e.conditional(repo+"/issues", tag); status != 200 {
		t.Errorf("changed list = %d, want 200", status)
	}
}

func TestListFiltersBySinceAndSortsByCreation(t *testing.T) {
	e := setup(t)
	now := clock()
	e.gh.now = func() time.Time { return now }
	for i := range 3 {
		e.call("POST", repo+"/issues", obj{"title": strconv.Itoa(i)}, 201)
		now = now.Add(time.Hour)
	}
	e.call("PATCH", repo+"/issues/1", obj{"title": "edited"}, 200)
	got, _ := e.list(repo + "/issues?sort=created&direction=asc&since=" + clock().Add(2*time.Hour).Format(time.RFC3339))
	if len(got) != 2 || got[0]["number"] != 1.0 || got[1]["number"] != 3.0 {
		t.Errorf("list = %v, want issues 1 and 3", got)
	}
}

func TestDependenciesPageAcrossRepositories(t *testing.T) {
	e := setup(t)
	if err := e.gh.AddRepo(RepoConfig{FullName: "org/other", GitDir: e.remote, DefaultBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	e.call("POST", repo+"/issues", obj{"title": "blocked"}, 201)
	near := e.call("POST", repo+"/issues", obj{"title": "near"}, 201)
	far := e.call("POST", "/repos/org/other/issues", obj{"title": "far"}, 201)
	deps := repo + "/issues/1/dependencies/blocked_by"
	e.call("POST", deps, obj{"issue_id": near["id"]}, 201)
	e.call("POST", deps, obj{"issue_id": far["id"]}, 201)
	e.call("PATCH", repo+"/issues/2", obj{"state": "closed"}, 200)

	page, h := e.list(deps + "?per_page=1")
	if len(page) != 1 || !strings.Contains(h.Get("Link"), `rel="next"`) {
		t.Errorf("first page = %v, Link %q", page, h.Get("Link"))
	}
	all, _ := e.list(deps)
	if len(all) != 2 {
		t.Fatalf("blocked_by = %v, want 2", all)
	}
	for _, it := range all {
		if url, _ := it["repository_url"].(string); it["id"] == far["id"] && !strings.HasSuffix(url, "/repos/org/other") {
			t.Errorf("repository_url = %q", url)
		}
	}
	summary := func() obj {
		return e.call("GET", repo+"/issues/1", nil, 200)["issue_dependencies_summary"].(obj)
	}
	if got := summary(); got["total_blocked_by"] != 2.0 || got["blocked_by"] != 1.0 {
		t.Errorf("summary = %v, want 2 in total and 1 open", got)
	}

	if err := e.gh.Hide("org/other", true); err != nil {
		t.Fatal(err)
	}
	if left, _ := e.list(deps); len(left) != 1 || summary()["total_blocked_by"] != 2.0 {
		t.Errorf("after hiding: blocked_by = %v, summary = %v", left, summary())
	}
	e.call("GET", "/repos/org/other/issues/1", nil, 404)
}

func TestDropBeforeHasNoEffect(t *testing.T) {
	e := setup(t)
	if err := e.gh.Inject(Fault{Method: "POST", Suffix: "/issues", Kind: DropBefore}); err != nil {
		t.Fatal(err)
	}
	if status, _, _, err := e.tryCall("POST", repo+"/issues", obj{"title": "x"}); err == nil {
		t.Errorf("drop_before returned status %d, want a lost connection", status)
	}
	if items, _ := e.list(repo + "/issues"); len(items) != 0 {
		t.Errorf("drop_before created %v", items)
	}
}
