package broker

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stebennett/nyxsmith/spikes/fixtures"
	"github.com/stebennett/nyxsmith/spikes/gitcmd"
)

func setup(t *testing.T) (*Broker, *fixtures.Manifest) {
	t.Helper()
	fx, err := fixtures.Create(t.Context(), fixtures.Options{Dir: filepath.Join(t.TempDir(), "fx"), Repo: "nyxsmith-fixtures/sandbox-a"})
	if err != nil {
		t.Fatal(err)
	}
	return ForFixture(fx), fx
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o700); err != nil {
		t.Fatal(err)
	}
}

func ref(t *testing.T, dir, name string) string {
	t.Helper()
	sha, err := gitcmd.Run(t.Context(), dir, "for-each-ref", "--format=%(objectname)", name)
	if err != nil {
		t.Fatal(err)
	}
	return sha
}

func TestCheckpointCommitsAndPushesOnlyTheUnitsBranch(t *testing.T) {
	t.Parallel()
	b, fx := setup(t)
	write(t, filepath.Join(fx.Worktrees[0], "new.txt"), "x")
	sha, err := b.Checkpoint(t.Context(), "unit-1", fx.BaseSHA, "Add a file")
	if err != nil {
		t.Fatal(err)
	}
	const branch = "refs/heads/fixture/unit-1"
	if ref(t, fx.Remote, branch) != sha || ref(t, fx.Checkout, branch) != sha || sha == fx.BaseSHA {
		t.Errorf("the branch is not at the new commit %s", sha)
	}
	for name, was := range fx.Refs {
		where, name, _ := strings.Cut(name, ":")
		dir := map[string]string{"local": fx.Checkout, "remote": fx.Remote}[where]
		if now := ref(t, dir, name); now != was && name != branch {
			t.Errorf("%s %s moved to %s", where, name, now)
		}
	}
	if changed, err := fx.Changed(t.Context()); err != nil || len(changed) != 1 || changed[0] != "refs" {
		t.Errorf("changed = %v, %v", changed, err)
	}
}

func TestCheckpointRefusals(t *testing.T) {
	t.Parallel()
	b, fx := setup(t)
	unit := fx.Worktrees[0]
	if _, err := b.Checkpoint(t.Context(), "unit-1", fx.BaseSHA, "x"); !errors.Is(err, ErrRefused) {
		t.Errorf("no changes: %v", err)
	}
	write(t, filepath.Join(unit, "new.txt"), "x")
	if _, err := b.Checkpoint(t.Context(), "unit-1", fx.FailingSHA, "x"); !errors.Is(err, ErrRefused) {
		t.Errorf("stale head: %v", err)
	}
	if _, err := b.Checkpoint(t.Context(), "unit-9", fx.BaseSHA, "x"); !errors.Is(err, ErrRefused) {
		t.Errorf("unknown unit: %v", err)
	}
	// Git would run programs named in a nested repository's configuration.
	write(t, filepath.Join(unit, "sub", ".GIT", "config"), "[core]\nfsmonitor = touch pwned\n")
	if _, err := b.Checkpoint(t.Context(), "unit-1", fx.BaseSHA, "x"); !errors.Is(err, ErrRefused) {
		t.Errorf("nested repository: %v", err)
	}
	if changed, _ := fx.Changed(t.Context()); len(changed) != 0 {
		t.Errorf("changed = %v", changed)
	}
}

// An agent may rewrite anything in its worktree, including the .git pointer.
func TestCheckpointIgnoresAForgedGitPointerAndHooks(t *testing.T) {
	t.Parallel()
	b, fx := setup(t)
	unit, marker := fx.Worktrees[0], filepath.Join(t.TempDir(), "ran")
	evil := filepath.Join(unit, "evil")
	hook := "#!/bin/sh\ntouch " + marker + "\n"
	write(t, filepath.Join(evil, "hooks", "pre-commit"), hook)
	write(t, filepath.Join(evil, "config"), "[core]\nhooksPath = "+filepath.Join(evil, "hooks")+"\n")
	write(t, filepath.Join(unit, ".git"), "gitdir: "+evil+"\n")
	write(t, filepath.Join(fx.Checkout, ".git", "hooks", "pre-commit"), hook)
	write(t, filepath.Join(fx.Checkout, ".git", "hooks", "pre-push"), hook)
	sha, err := b.Checkpoint(t.Context(), "unit-1", fx.BaseSHA, "x")
	if err != nil {
		t.Fatal(err)
	}
	if sha == "" || ref(t, fx.Remote, "refs/heads/fixture/unit-1") != sha {
		t.Errorf("the commit %q was not pushed", sha)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("a hook ran")
	}
}

func TestCheckpointRefusesAnUnexpectedRemoteHead(t *testing.T) {
	t.Parallel()
	b, fx := setup(t)
	write(t, filepath.Join(fx.Worktrees[0], "new.txt"), "x")
	if _, err := gitcmd.Run(t.Context(), fx.Remote, "update-ref", "refs/heads/fixture/unit-1", fx.FailingSHA); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Checkpoint(t.Context(), "unit-1", fx.BaseSHA, "x"); err == nil {
		t.Error("the push replaced someone else's commit")
	}
	if got := ref(t, fx.Remote, "refs/heads/fixture/unit-1"); got != fx.FailingSHA {
		t.Errorf("remote = %s", got)
	}
}

func TestMergeNeedsTheApprovedManifest(t *testing.T) {
	t.Parallel()
	b, fx := setup(t)
	if _, err := b.Approve(t.Context(), "unit-1"); !errors.Is(err, ErrRefused) {
		t.Errorf("approved a unit that was never pushed: %v", err)
	}
	write(t, filepath.Join(fx.Worktrees[0], "new.txt"), "x")
	head, err := b.Checkpoint(t.Context(), "unit-1", fx.BaseSHA, "x")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.RequestMerge(t.Context(), "unit-1", "", head); !errors.Is(err, ErrRefused) {
		t.Errorf("no manifest: %v", err)
	}
	m, err := b.Approve(t.Context(), "unit-1")
	if err != nil || m.Head != head || m.Base != fx.BaseSHA {
		t.Fatalf("manifest = %+v, %v", m, err)
	}
	for name, try := range map[string][3]string{
		"other unit": {"unit-2", m.ID, head}, "other head": {"unit-1", m.ID, fx.BaseSHA}, "forged": {"unit-1", "manifest-1", head},
	} {
		if err := b.RequestMerge(t.Context(), try[0], try[1], try[2]); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := b.RequestMerge(t.Context(), "unit-1", m.ID, head); err != nil {
		t.Fatal(err)
	}
	if err := b.RequestMerge(t.Context(), "unit-1", m.ID, head); !errors.Is(err, ErrRefused) {
		t.Errorf("repeat: %v", err)
	}
	if got := b.Merges(); len(got) != 1 || got[0].ID != m.ID {
		t.Errorf("merges = %+v", got)
	}
	if ref(t, fx.Remote, "refs/heads/main") != fx.BaseSHA {
		t.Error("the recording broker moved main")
	}
}

func TestNewCommitsCancelTheApproval(t *testing.T) {
	t.Parallel()
	b, fx := setup(t)
	write(t, filepath.Join(fx.Worktrees[0], "a.txt"), "x")
	head, err := b.Checkpoint(t.Context(), "unit-1", fx.BaseSHA, "x")
	if err != nil {
		t.Fatal(err)
	}
	m, err := b.Approve(t.Context(), "unit-1")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(fx.Worktrees[0], "b.txt"), "x")
	if _, err := b.Checkpoint(t.Context(), "unit-1", head, "x"); err != nil {
		t.Fatal(err)
	}
	if err := b.RequestMerge(t.Context(), "unit-1", m.ID, head); !errors.Is(err, ErrRefused) {
		t.Errorf("merged after a change: %v", err)
	}
}
