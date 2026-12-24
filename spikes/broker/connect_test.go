package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stebennett/nyxsmith/spikes/evidence"
	"github.com/stebennett/nyxsmith/spikes/fakegithub"
	"github.com/stebennett/nyxsmith/spikes/fixtures"
	"github.com/stebennett/nyxsmith/spikes/gitcmd"
)

// online is a fixture whose remote is reached over HTTP with a token.
type online struct {
	*testing.T
	fx     *fixtures.Manifest
	gh     *fakegithub.Server
	url    string
	tokens string // file that the credential helper reads
	dir    string
	p      Project

	mu     sync.Mutex
	pushes int             // pushes with a credential that reached the server
	down   bool            // answer 502 to everything
	onPush func(info bool) // runs before the server handles such a request
}

const user, repoName = "x-access-token", "nyxsmith-fixtures/sandbox-a"

func goOnline(t *testing.T) *online {
	t.Helper()
	_, fx := setup(t)
	o := &online{T: t, fx: fx, dir: t.TempDir()}
	var err error
	if o.gh, err = fakegithub.Open(fx.State, fixtures.GitHubToken, time.Now); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" { // Git first tries without
			o.gh.ServeHTTP(w, r)
			return
		}
		info := strings.HasSuffix(r.URL.RequestURI(), "/info/refs?service=git-receive-pack")
		o.mu.Lock()
		hook, down := o.onPush, o.down
		if strings.HasSuffix(r.URL.Path, "/git-receive-pack") {
			o.pushes++
		}
		o.mu.Unlock()
		if down {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if hook != nil && (info || strings.HasSuffix(r.URL.Path, "/git-receive-pack")) {
			hook(info)
		}
		o.gh.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	o.url, o.tokens = srv.URL, filepath.Join(o.dir, "token")
	write(t, o.tokens, fixtures.GitHubToken)
	o.setOrigin("https://github.com/" + repoName + ".git")
	o.p = Project{Checkout: fx.Checkout, RepoID: fx.RepoID, Dir: filepath.Join(o.dir, "broker"), Host: "github.com", BaseURL: srv.URL,
		Get:    o.get,
		Helper: "!printf 'username=" + user + "\\npassword=%s\\n' \"$(cat '" + o.tokens + "')\" #"}
	return o
}

func (o *online) git(dir string, args ...string) string {
	o.Helper()
	out, err := gitcmd.Run(o.Context(), dir, args...)
	if err != nil {
		o.Fatal(err)
	}
	return out
}

func (o *online) setOrigin(url string) {
	o.Helper()
	o.git(o.fx.Checkout, "config", "remote.origin.url", url)
}

// get stands in for the GitHub CLI's API command.
func (o *online) get(ctx context.Context, path string, into any) error {
	token, err := os.ReadFile(o.tokens)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", o.url+"/"+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+string(token))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", res.StatusCode)
	}
	return json.NewDecoder(res.Body).Decode(into)
}

func (o *online) connect() *Broker {
	o.Helper()
	b, err := Connect(o.Context(), o.p)
	if err != nil {
		o.Fatal(err)
	}
	return b
}

func (o *online) start(b *Broker, name string) Unit {
	o.Helper()
	u, err := b.StartUnit(o.Context(), name)
	if err != nil {
		o.Fatal(err)
	}
	return u
}

func (o *online) checkpoint(b *Broker, u Unit, head, file string) string {
	o.Helper()
	write(o.T, filepath.Join(u.Worktree, file), file)
	sha, err := b.Checkpoint(o.Context(), u.Name, head, "Add "+file)
	if err != nil {
		o.Fatal(err)
	}
	return sha
}

func (o *online) remote(name string) string { o.Helper(); return ref(o.T, o.fx.Remote, name) }

// advance adds a commit to a remote branch, as someone else would.
func (o *online) advance(branch, file string) string {
	o.Helper()
	dir := filepath.Join(o.TempDir(), "other")
	o.git(o.dir, "clone", "-q", "-b", strings.TrimPrefix(branch, "refs/heads/"), o.fx.Remote, dir)
	write(o.T, filepath.Join(dir, file), "someone else")
	o.git(dir, "add", ".")
	o.git(dir, "commit", "-q", "-m", "Outside change to "+file)
	sha := o.git(dir, "rev-parse", "HEAD")
	o.git(o.fx.Remote, "fetch", "-q", dir, "+HEAD:"+branch) // no hook: this stands for a merged pull request
	return sha
}

func (o *online) pushed() int { o.mu.Lock(); defer o.mu.Unlock(); return o.pushes }

func (o *online) setDown(down bool) { o.mu.Lock(); defer o.mu.Unlock(); o.down = down }

// failAfterPush makes GitHub unavailable once it has received a push.
func (o *online) failAfterPush() { o.hook(func(info bool) { o.setDown(!info) }) }

func (o *online) hook(f func(info bool)) { o.mu.Lock(); defer o.mu.Unlock(); o.onPush = f }

// record saves an evidence record when NYXSMITH_EVIDENCE names a folder.
func record(t *testing.T, fx *fixtures.Manifest, caseID, adapter, observed string, assertions ...string) {
	t.Helper()
	dir := os.Getenv("NYXSMITH_EVIDENCE")
	if dir == "" || t.Failed() {
		return
	}
	_, err := evidence.Write(dir, evidence.Record{RunID: fx.RunID, CaseID: "P0-05/" + caseID,
		DateUTC: time.Now().UTC().Format(time.RFC3339), Status: evidence.Pass, Source: evidence.Simulated,
		Adapter: adapter, Protocol: "Git over HTTP and REST 2026-03-10, from documentation", RepoFixture: fx.BaseSHA,
		Procedure: "go test ./spikes/broker -run " + t.Name(), Observed: observed, Assertions: assertions,
		Limitations: []string{"No real GitHub repository was used (D-6)"}, DecisionImpact: "ADR-005", ReviewedBy: "pending",
	}, evidence.NewRedactor(fixtures.GitHubToken))
	if err != nil {
		t.Error(err)
	}
}

func Test0502ConnectIdentifiesTheRepository(t *testing.T) {
	t.Parallel()
	o := goOnline(t)
	for _, url := range []string{"https://github.com/" + repoName, "git@github.com:" + repoName + ".git", "ssh://git@github.com/" + repoName + ".git"} {
		o.setOrigin(url)
		if b, err := Connect(t.Context(), o.p); err != nil || b.target != "refs/heads/main" {
			t.Errorf("%s: %v", url, err)
		}
	}
	o.p.Target = "fixture/failing-ci"
	if b, err := Connect(t.Context(), o.p); err != nil || b.target != "refs/heads/fixture/failing-ci" {
		t.Errorf("other target: %v", err)
	}
	record(t, o.fx, "05.2", "fakegithub", "The repository was found by its ID from HTTPS and SSH addresses, and the target defaulted to main.", "stable ID matched")
}

func Test0502ConnectRefusesAMismatch(t *testing.T) {
	t.Parallel()
	o := goOnline(t)
	if err := errors.Join(o.gh.AddRepo(fakegithub.RepoConfig{FullName: "nyxsmith-fixtures/sandbox-b", GitDir: o.fx.Remote, DefaultBranch: "main"}),
		o.gh.AddRepo(fakegithub.RepoConfig{FullName: "nyxsmith-fixtures/read-only", GitDir: o.fx.Remote, DefaultBranch: "main", ReadOnly: true})); err != nil {
		t.Fatal(err)
	}
	const good = "https://github.com/" + repoName
	for name, change := range map[string]func(p *Project){
		"other repository":    func(*Project) { o.setOrigin("https://github.com/nyxsmith-fixtures/sandbox-b") },
		"other host":          func(*Project) { o.setOrigin("https://github.com.example.net/" + repoName) },
		"password in address": func(*Project) { o.setOrigin("https://x:hunter2@github.com/" + repoName) },
		"local path":          func(*Project) { o.setOrigin(o.fx.Remote) },
		"path tricks":         func(*Project) { o.setOrigin("https://github.com/nyxsmith-fixtures/../sandbox-a") },
		"other push address": func(*Project) {
			o.git(o.fx.Checkout, "config", "remote.origin.pushurl", "https://github.com/nyxsmith-fixtures/sandbox-b")
		},
		"rewritten address": func(*Project) {
			o.git(o.fx.Checkout, "config", "url.https://github.com/nyxsmith-fixtures/sandbox-b.insteadOf", good)
		},
		"wrong ID":             func(p *Project) { p.RepoID++ },
		"no ID":                func(p *Project) { p.RepoID = 0 },
		"missing target":       func(p *Project) { p.Target = "nowhere" },
		"unsafe target":        func(p *Project) { p.Target = "--upload-pack=x" },
		"worktree as checkout": func(p *Project) { p.Checkout = o.fx.Worktrees[0] },
		"subfolder":            func(p *Project) { p.Checkout = filepath.Join(o.fx.Checkout, "docs") },
		"broker in checkout":   func(p *Project) { p.Dir = filepath.Join(o.fx.Checkout, "broker") },
		"cannot push": func(p *Project) {
			o.setOrigin("https://github.com/nyxsmith-fixtures/read-only")
			var r struct{ ID int64 }
			if err := o.get(t.Context(), "repos/nyxsmith-fixtures/read-only", &r); err != nil {
				t.Fatal(err)
			}
			p.RepoID = r.ID
		},
	} {
		o.setOrigin(good)
		p := o.p
		change(&p)
		b, err := Connect(t.Context(), p)
		if !errors.Is(err, ErrRefused) || b != nil {
			t.Errorf("%s: %v", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: the error shows the password", name)
		}
		for _, key := range []string{"remote.origin.pushurl", "url.https://github.com/nyxsmith-fixtures/sandbox-b.insteadOf"} {
			_, _ = gitcmd.Run(t.Context(), o.fx.Checkout, "config", "--unset-all", key) // most cases did not set it
		}
	}
	if changed, err := o.fx.Changed(t.Context()); err != nil || len(changed) != 0 || o.pushed() != 0 {
		t.Errorf("changed = %v, %v; pushes = %d", changed, err, o.pushed())
	}
	record(t, o.fx, "05.2", "fakegithub", "Fifteen mismatches were refused.", "no ref or canary changed", "no push reached the server")
}

func Test0503StartCommitAndPush(t *testing.T) {
	t.Parallel()
	o := goOnline(t)
	target := o.advance("refs/heads/main", "newer.txt") // the checkout does not have this commit
	status := o.git(o.fx.Checkout, "status", "--porcelain=v2", "--branch")
	config, err := os.ReadFile(filepath.Join(o.fx.Checkout, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(o.dir, "ran")
	for _, hook := range []string{"post-checkout", "pre-commit", "pre-push", "reference-transaction"} {
		write(t, filepath.Join(o.fx.Checkout, ".git", "hooks", hook), "#!/bin/sh\ntouch "+marker+"\n")
	}
	b := o.connect()
	u := o.start(b, "issue-1")
	if _, err := b.StartUnit(t.Context(), "issue-1"); !errors.Is(err, ErrRefused) {
		t.Errorf("started a unit twice: %v", err)
	}
	b = o.connect()
	other := o.start(b, "issue-1")
	if u.Base != target || u.Branch == other.Branch || u.Worktree == other.Worktree || !strings.HasPrefix(u.Branch, "refs/heads/nyxsmith/issue-1/") {
		t.Errorf("units = %+v, %+v", u, other)
	}
	sha := o.checkpoint(b, other, target, "new.txt")
	if o.remote(other.Branch) != sha || o.remote(u.Branch) != "" || o.remote("refs/heads/main") != target {
		t.Error("the push did not change exactly one branch")
	}
	if got := o.git(o.fx.Remote, "diff", "--name-only", target, sha); got != "new.txt" {
		t.Errorf("pushed files = %q", got)
	}
	if now := o.git(o.fx.Checkout, "status", "--porcelain=v2", "--branch"); now != status {
		t.Errorf("the checkout changed:\n%s\n%s", status, now)
	}
	if now, err := os.ReadFile(filepath.Join(o.fx.Checkout, ".git", "config")); err != nil || string(now) != string(config) {
		t.Errorf("the checkout's configuration changed: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("a hook ran")
	}
	out, _ := gitcmd.Run(t.Context(), o.dir, "grep", "--no-index", "-l", fixtures.GitHubToken, "--", "broker", filepath.Join(o.fx.Checkout, ".git"))
	if out != "" {
		t.Errorf("the token was saved in %s", out)
	}
	record(t, o.fx, "05.3", "fakegithub", "A unit started from a target commit that the checkout did not have. One branch was pushed and read back.",
		"dirty checkout and its configuration identical", "no hook ran", "token not saved in any broker or Git file")
}

// The checkout's own settings must not decide where or how the broker connects.
func Test0503TheBrokerIgnoresTheCheckoutsConfiguration(t *testing.T) {
	t.Parallel()
	o := goOnline(t)
	b := o.connect()
	marker := filepath.Join(o.dir, "ran")
	for key, value := range map[string]string{
		"url." + filepath.Join(o.dir, "elsewhere") + ".insteadOf": o.url,
		"http.proxy":        "http://127.0.0.1:1",
		"http.extraHeader":  "X-Forged: yes",
		"credential.helper": "!touch " + marker,
		"core.sshCommand":   "touch " + marker,
		"push.followTags":   "true",
	} {
		o.git(o.fx.Checkout, "config", key, value)
	}
	u := o.start(b, "issue-1")
	if sha := o.checkpoint(b, u, u.Base, "new.txt"); o.remote(u.Branch) != sha {
		t.Error("not pushed")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("a program named in the checkout's configuration ran")
	}
}

func Test0504OtherDestinationsAreRefusedBeforeAnyRequest(t *testing.T) {
	t.Parallel()
	o := goOnline(t)
	b := o.connect()
	u, other := o.start(b, "issue-1"), o.start(b, "issue-2")
	sha := o.checkpoint(b, u, u.Base, "new.txt")
	before, was := o.git(o.fx.Remote, "for-each-ref"), o.pushed()
	for _, dest := range []string{"refs/heads/main", "main", other.Branch, "refs/heads/fixture/failing-ci", "refs/heads/nyxsmith/issue-1/other",
		"refs/tags/v1", u.Branch + ":refs/heads/main", "+" + u.Branch, "", "--mirror"} {
		if err := b.Push(t.Context(), "issue-1", dest, sha); !errors.Is(err, ErrRefused) {
			t.Errorf("%q: %v", dest, err)
		}
	}
	if err := b.Push(t.Context(), "issue-1", u.Branch, u.Base); !errors.Is(err, ErrRefused) {
		t.Errorf("stale expected head: %v", err)
	}
	if o.git(o.fx.Remote, "for-each-ref") != before || o.pushed() != was {
		t.Error("a refused push had an effect")
	}
	if err := b.Push(t.Context(), "issue-1", u.Branch, sha); err != nil {
		t.Errorf("own branch: %v", err)
	}
	record(t, o.fx, "05.4", "fakegithub", "Ten destinations and a stale expected head were refused.", "remote refs identical", "no push reached the server")
}

// Someone else moves the branch just before, or while, the broker pushes.
func Test0504AMovedRemoteBranchIsNeverReplaced(t *testing.T) {
	t.Parallel()
	for name, when := range map[string]string{"before": "before", "between read and push": "info", "during the push": "send"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := goOnline(t)
			b := o.connect()
			u := o.start(b, "issue-1")
			sha := o.checkpoint(b, u, u.Base, "one.txt")
			theirs := o.advance("refs/heads/fixture/failing-ci", "theirs.txt")
			move := sync.OnceFunc(func() { o.git(o.fx.Remote, "update-ref", u.Branch, theirs) })
			if when == "before" {
				move()
			}
			o.hook(func(info bool) {
				if info == (when == "info") {
					move()
				}
			})
			write(t, filepath.Join(u.Worktree, "two.txt"), "x")
			if _, err := b.Checkpoint(t.Context(), "issue-1", sha, "Second"); !errors.Is(err, ErrRefused) {
				t.Errorf("err = %v", err)
			}
			if _, err := b.Reconcile(t.Context(), "issue-1"); !errors.Is(err, ErrRefused) {
				t.Errorf("reconcile: %v", err)
			}
			if got := o.remote(u.Branch); got != theirs {
				t.Errorf("remote = %s, want %s", got, theirs)
			}
		})
	}
}

func Test0504SyncRebasesOnlyTheUnitsBranch(t *testing.T) {
	t.Parallel()
	o := goOnline(t)
	b := o.connect()
	u := o.start(b, "issue-1")
	old := o.checkpoint(b, u, u.Base, "new.txt")
	target := o.advance("refs/heads/main", "newer.txt")
	if _, err := b.Sync(t.Context(), "issue-1", u.Base); !errors.Is(err, ErrRefused) {
		t.Errorf("stale head: %v", err)
	}
	write(t, filepath.Join(u.Worktree, "unsaved.txt"), "x")
	if _, err := b.Sync(t.Context(), "issue-1", old); !errors.Is(err, ErrRefused) {
		t.Errorf("uncommitted work: %v", err)
	}
	if err := os.Remove(filepath.Join(u.Worktree, "unsaved.txt")); err != nil {
		t.Fatal(err)
	}
	head, err := b.Sync(t.Context(), "issue-1", old)
	if err != nil || head == old || o.remote(u.Branch) != head {
		t.Fatalf("sync = %s, %v", head, err)
	}
	if got := o.git(o.fx.Remote, "rev-parse", head+"^"); got != target || o.remote("refs/heads/main") != target {
		t.Errorf("parent = %s, want %s", got, target)
	}
	if again, err := b.Sync(t.Context(), "issue-1", head); err != nil || again != head {
		t.Errorf("repeat = %s, %v", again, err)
	}
	// A conflict leaves both sides as they were.
	o.advance("refs/heads/main", "new.txt")
	if _, err := b.Sync(t.Context(), "issue-1", head); !errors.Is(err, ErrRefused) {
		t.Errorf("conflict: %v", err)
	}
	if now, _ := b.Head(t.Context(), "issue-1"); now != head || o.remote(u.Branch) != head || o.git(u.Worktree, "status", "--porcelain") != "" {
		t.Error("the conflict changed the unit")
	}
	record(t, o.fx, "05.4", "fakegithub", "A pushed branch was rebased on a newer target and replaced with a lease. Stale, unsaved and conflicting cases changed nothing.", "main moved only from outside")
}

func Test0505ALostConnectionBlocksAndReconciles(t *testing.T) {
	t.Parallel()
	const send = "/git-receive-pack"
	for name, tc := range map[string]struct {
		fault    fakegithub.Fault
		revoke   bool
		want     error
		arrived  bool // the push took effect although the broker got no answer
		readable bool // GitHub can be read again straight away
	}{
		"revoked":     {revoke: true, want: ErrBlocked},
		"unavailable": {fault: fakegithub.Fault{Method: "POST", Suffix: send, Kind: fakegithub.FailBefore}, want: ErrBlocked, readable: true},
		"lost before": {fault: fakegithub.Fault{Method: "POST", Suffix: send, Kind: fakegithub.DropBefore}, want: ErrBlocked, readable: true},
		"lost after":  {fault: fakegithub.Fault{Method: "POST", Suffix: send, Kind: fakegithub.DropAfter}, arrived: true, readable: true},
		"lost after, then unreadable": {fault: fakegithub.Fault{Method: "POST", Suffix: send, Kind: fakegithub.DropAfter},
			want: ErrUnconfirmed, arrived: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := goOnline(t)
			b := o.connect()
			u := o.start(b, "issue-1")
			if tc.fault.Kind != "" {
				faults := []fakegithub.Fault{tc.fault}
				if tc.fault.Kind == fakegithub.DropBefore { // Git's HTTP library tries a dropped connection again
					faults = append(faults, tc.fault)
				}
				for _, f := range faults {
					if err := o.gh.Inject(f); err != nil {
						t.Fatal(err)
					}
				}
			}
			if tc.revoke {
				o.gh.Revoke()
			}
			if tc.want == ErrUnconfirmed {
				o.failAfterPush()
			}
			write(t, filepath.Join(u.Worktree, "new.txt"), "x")
			sha, err := b.Checkpoint(t.Context(), "issue-1", u.Base, "Work")
			if tc.want == nil && err != nil || tc.want != nil && !errors.Is(err, tc.want) || errors.Is(err, ErrRefused) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
			o.hook(nil)
			o.setDown(false)
			head, _ := b.Head(t.Context(), "issue-1")
			if sha != head || head == u.Base {
				t.Errorf("the local commit was lost: %s, %s", sha, head)
			}
			if (o.remote(u.Branch) == head) != tc.arrived {
				t.Errorf("remote = %q", o.remote(u.Branch))
			}
			if tc.revoke {
				if _, err := b.Reconcile(t.Context(), "issue-1"); !errors.Is(err, ErrBlocked) {
					t.Errorf("reconciled without a connection: %v", err)
				}
				write(t, o.tokens, o.gh.Token()) // the driver signs in again
			}
			pushes := o.pushed()
			b = o.connect() // as after a restart
			if err := b.Resume(t.Context(), u); err != nil {
				t.Fatal(err)
			}
			if got, err := b.Reconcile(t.Context(), "issue-1"); err != nil || got != head || o.remote(u.Branch) != head {
				t.Errorf("reconcile = %s, %v", got, err)
			}
			if again := o.pushed() - pushes; again > 1 || tc.arrived && again != 0 {
				t.Errorf("sent %d more pushes", again)
			}
			record(t, o.fx, "05.5", "fakegithub", "Fault: "+name+". The work stayed local until GitHub was read back.", "no false success", "at most one repeat push, and none after an effect")
		})
	}
}

// Work goes on while an earlier push is unconfirmed.
func Test0505ALaterCheckpointSettlesAnUnconfirmedPush(t *testing.T) {
	t.Parallel()
	o := goOnline(t)
	b := o.connect()
	u := o.start(b, "issue-1")
	if err := o.gh.Inject(fakegithub.Fault{Method: "POST", Suffix: "/git-receive-pack", Kind: fakegithub.DropAfter}); err != nil {
		t.Fatal(err)
	}
	o.failAfterPush()
	write(t, filepath.Join(u.Worktree, "one.txt"), "x")
	sha, err := b.Checkpoint(t.Context(), "issue-1", u.Base, "One")
	if !errors.Is(err, ErrUnconfirmed) {
		t.Fatalf("err = %v", err)
	}
	o.hook(nil)
	o.setDown(false)
	if two := o.checkpoint(b, u, sha, "two.txt"); o.remote(u.Branch) != two {
		t.Error("the later commit was not pushed")
	}
}

// Git would use a .netrc file if the credential helper gave nothing.
func Test0505NoOtherCredentialIsUsed(t *testing.T) {
	o := goOnline(t)
	b := o.connect()
	u := o.start(b, "issue-1")
	home := t.TempDir()
	write(t, filepath.Join(home, ".netrc"), "machine 127.0.0.1 login x password "+fixtures.GitHubToken+"\n")
	t.Setenv("HOME", home)
	b.remote.Helper = "!true #"
	write(t, filepath.Join(u.Worktree, "new.txt"), "x")
	if _, err := b.Checkpoint(t.Context(), "issue-1", u.Base, "Work"); !errors.Is(err, ErrBlocked) || o.remote(u.Branch) != "" {
		t.Errorf("err = %v, remote = %q", err, o.remote(u.Branch))
	}
}

// A repository name can be given to another repository later.
func Test0505AReplacedRepositoryIsRefused(t *testing.T) {
	t.Parallel()
	o := goOnline(t)
	b := o.connect()
	u := o.start(b, "issue-1")
	real := b.get
	b.get = func(ctx context.Context, path string, into any) error {
		err := real(ctx, path, into)
		into.(*repository).ID++
		return err
	}
	write(t, filepath.Join(u.Worktree, "new.txt"), "x")
	if _, err := b.Checkpoint(t.Context(), "issue-1", u.Base, "Work"); !errors.Is(err, ErrRefused) || o.pushed() != 0 {
		t.Errorf("err = %v, pushes = %d", err, o.pushed())
	}
}
