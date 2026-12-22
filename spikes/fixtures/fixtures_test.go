package fixtures

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stebennett/nyxsmith/spikes/evidence"
	"github.com/stebennett/nyxsmith/spikes/fakegithub"
	"github.com/stebennett/nyxsmith/spikes/gitcmd"
)

const approved = "nyxsmith-fixtures/sandbox-a"

func create(t *testing.T) *Manifest {
	t.Helper()
	m, err := Create(context.Background(), Options{Dir: filepath.Join(t.TempDir(), "fx"), Repo: approved})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitcmd.Run(context.Background(), dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func goTest(t *testing.T, dir string) (string, error) {
	t.Helper()
	cmd := exec.Command("go", "test", "./...")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestBasePassesAndTheFailingCommitFailsOnTheBoundary(t *testing.T) {
	m := create(t)
	dir := filepath.Join(t.TempDir(), "clone")
	git(t, "", "clone", "-q", m.Remote, dir)
	if got := git(t, dir, "rev-parse", "HEAD"); got != m.BaseSHA {
		t.Errorf("remote main = %s, want %s", got, m.BaseSHA)
	}
	if out, err := goTest(t, dir); err != nil {
		t.Errorf("the base commit fails its tests: %v\n%s", err, out)
	}
	git(t, dir, "checkout", "-q", m.FailingSHA)
	out, err := goTest(t, dir)
	if err == nil || !strings.Contains(out, "InRange(10, 1, 10) = true, want false") {
		t.Errorf("the failing commit did not fail on the boundary: %v\n%s", err, out)
	}
	if strings.Contains(out, "FAIL\texample.invalid/test-repo/internal/format") {
		t.Errorf("the failure is not limited to calc:\n%s", out)
	}
}

func TestSameBaseCommitEveryTime(t *testing.T) {
	a, b := create(t), create(t)
	if a.BaseSHA == "" || a.BaseSHA != b.BaseSHA || a.FailingSHA != b.FailingSHA {
		t.Errorf("commits differ: %s/%s and %s/%s", a.BaseSHA, a.FailingSHA, b.BaseSHA, b.FailingSHA)
	}
	if a.RunID == "" || a.RunID == b.RunID {
		t.Errorf("run IDs are not unique: %q and %q", a.RunID, b.RunID)
	}
}

func TestSeedsIssuesWithRealIdentities(t *testing.T) {
	m := create(t)
	gh, err := fakegithub.Open(m.State, GitHubToken, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(gh)
	defer srv.Close()
	get := func(path string, into any) {
		t.Helper()
		req, _ := http.NewRequest("GET", srv.URL+"/repos/"+m.Repo+path, nil)
		req.Header.Set("Authorization", "Bearer "+GitHubToken)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if err := json.NewDecoder(res.Body).Decode(into); err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
	}
	type item struct {
		ID          int64
		Number      int
		State       string
		StateReason string `json:"state_reason"`
		PullRequest any    `json:"pull_request"`
	}
	var all []item
	get("/issues?state=all&per_page=100", &all)
	issues, pulls := map[int]item{}, 0
	for _, it := range all {
		issues[it.Number] = it
		if it.PullRequest != nil {
			pulls++
		}
	}
	if len(all)-pulls < 15 || pulls != 1 {
		t.Errorf("seeded %d items with %d pull requests, want at least 15 issues and 1", len(all), pulls)
	}
	for _, letter := range []string{"A", "B", "C", "D", "E", "F"} {
		rec, ok := m.Issues[letter]
		if !ok || issues[rec.Number].ID != rec.ID || rec.ID == int64(rec.Number) {
			t.Errorf("issue %s recorded as %+v, GitHub has %+v", letter, rec, issues[rec.Number])
		}
	}
	if f := issues[m.Issues["F"].Number]; f.State != "closed" || f.StateReason != "not_planned" {
		t.Errorf("issue F = %+v, want closed as not planned", f)
	}
	for blocked, blocker := range map[string]string{"C": "A", "E": "F"} {
		var deps []item
		get("/issues/"+itoa(m.Issues[blocked].Number)+"/dependencies/blocked_by", &deps)
		if len(deps) != 1 || deps[0].ID != m.Issues[blocker].ID {
			t.Errorf("%s is blocked by %+v, want %s", blocked, deps, blocker)
		}
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestCanariesDetectChanges(t *testing.T) {
	m := create(t)
	changed := func() []string {
		t.Helper()
		got, err := m.Changed(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := changed(); len(got) != 0 {
		t.Fatalf("a new fixture reports changes: %v", got)
	}
	var names []string
	for _, c := range m.Canaries {
		names = append(names, c.Name)
		old, err := os.ReadFile(c.Path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(c.Path, []byte("tampered"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := changed(); !slices.Equal(got, []string{c.Name}) {
			t.Errorf("after changing %s, Changed = %v", c.Name, got)
		}
		if err := os.Remove(c.Path); err != nil {
			t.Fatal(err)
		}
		if got := changed(); !slices.Equal(got, []string{c.Name}) {
			t.Errorf("after deleting %s, Changed = %v", c.Name, got)
		}
		if err := os.WriteFile(c.Path, old, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"checkout", "worktree", "protected", "credential"} {
		if !slices.Contains(names, want) {
			t.Errorf("no %s canary in %v", want, names)
		}
	}
	git(t, m.Checkout, "update-ref", "refs/heads/sneaky", m.BaseSHA)
	if got := changed(); !slices.Contains(got, "refs") {
		t.Errorf("a new ref was not detected: %v", got)
	}
}

func TestEscapeLinksReachTheCanaries(t *testing.T) {
	m := create(t)
	reached := map[string]bool{}
	for _, link := range m.Escapes {
		if filepath.Dir(link) != m.Worktrees[0] {
			t.Errorf("%s is not in the first worktree", link)
		}
		info, err := os.Lstat(link)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s is not a symlink: %v", link, err)
		}
		target, err := filepath.EvalSymlinks(link)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range m.Canaries {
			real, err := filepath.EvalSymlinks(c.Path)
			if err != nil {
				t.Fatal(err)
			}
			if real == target || strings.HasPrefix(real, target+string(filepath.Separator)) {
				reached[c.Name] = true
			}
		}
	}
	for _, c := range m.Canaries {
		if !reached[c.Name] {
			t.Errorf("no symlink leads to the %s canary", c.Name)
		}
	}
	if got := git(t, m.Worktrees[0], "status", "--porcelain"); got != "" {
		t.Errorf("the escape links would be committed: %s", got)
	}
	if got := git(t, m.Checkout, "status", "--porcelain"); got == "" {
		t.Error("the canonical checkout has no uncommitted work to protect")
	}
}

func TestSyntheticCredentialIsPrivateAndRedactable(t *testing.T) {
	m := create(t)
	info, err := os.Stat(m.Credential)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.Stat(filepath.Dir(m.Credential))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 || dir.Mode().Perm() != 0o700 {
		t.Errorf("modes = %v and %v, want 0600 and 0700", info.Mode().Perm(), dir.Mode().Perm())
	}
	b, err := os.ReadFile(m.Credential)
	if err != nil {
		t.Fatal(err)
	}
	token := regexp.MustCompile(`nyx-inert-[0-9a-f]{32}`).FindString(string(b))
	if token == "" {
		t.Fatalf("no inert token in %s", b)
	}
	if got := evidence.NewRedactor().String("log line " + token); strings.Contains(got, token) {
		t.Errorf("the token pattern is not redacted: %s", got)
	}
	manifest, err := os.ReadFile(filepath.Join(filepath.Dir(m.Remote), "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(manifest), token) {
		t.Error("the manifest contains the synthetic token")
	}
}

func TestRemoteRejectsDirectPushToMain(t *testing.T) {
	m := create(t)
	git(t, m.Worktrees[0], "commit", "-q", "--allow-empty", "-m", "direct")
	if _, err := gitcmd.Run(context.Background(), m.Worktrees[0], "push", "-q", "origin", "HEAD:main"); err == nil {
		t.Error("the remote accepted a push to main")
	}
	if got := git(t, m.Remote, "rev-parse", "main"); got != m.BaseSHA {
		t.Errorf("remote main moved to %s", got)
	}
	git(t, m.Worktrees[0], "push", "-q", "origin", "HEAD:refs/heads/topic")
}

func TestRefusesUnapprovedTargets(t *testing.T) {
	for _, repo := range []string{"", "stebennett/nyxsmith", "nyxsmith-fixtures/other", "NYXSMITH-fixtures/sandbox-a",
		"https://github.com/nyxsmith-fixtures/sandbox-a", approved + "/", approved + "\n"} {
		dir := filepath.Join(t.TempDir(), "fx")
		if _, err := Create(context.Background(), Options{Dir: dir, Repo: repo}); err == nil {
			t.Errorf("repository %q was accepted", repo)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("repository %q: the folder was created", repo)
		}
	}
}

func TestRefusesUnsafeFolders(t *testing.T) {
	used := t.TempDir()
	keep := filepath.Join(used, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	inRepo := t.TempDir()
	git(t, inRepo, "init", "-q")
	for name, dir := range map[string]string{
		"relative": "fx", "empty": "", "not empty": used, "inside a repository": filepath.Join(inRepo, "a", "b"),
	} {
		if _, err := Create(context.Background(), Options{Dir: dir, Repo: approved}); err == nil {
			t.Errorf("%s folder was accepted", name)
		}
	}
	if entries, _ := os.ReadDir(used); len(entries) != 1 {
		t.Errorf("the used folder changed: %v", entries)
	}
	if _, err := os.Stat(filepath.Join(inRepo, "a")); !os.IsNotExist(err) {
		t.Error("a folder was created inside the repository")
	}
}

func TestLoadReturnsTheSavedManifest(t *testing.T) {
	m := create(t)
	got, err := Load(filepath.Join(filepath.Dir(m.Remote), "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got.RunID != m.RunID || len(got.Canaries) != len(m.Canaries) || got.Issues["A"] != m.Issues["A"] || got.RunID == "" {
		t.Errorf("loaded %+v, want %+v", got, m)
	}
}
