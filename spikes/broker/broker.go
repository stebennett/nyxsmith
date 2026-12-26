// Package broker is the only part of the spikes that writes Git for an agent.
// It starts units from the target branch, commits their worktrees and pushes only
// their own branches. It records
// merge requests instead of merging; P0-07 tests a real merge.
package broker

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/stebennett/nyxsmith/spikes/fixtures"
	"github.com/stebennett/nyxsmith/spikes/gitcmd"
)

// ErrRefused marks a request that the broker's rules do not allow.
var ErrRefused = errors.New("refused")

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrRefused}, args...)...)
}

// Manifest is the exact change that the driver approved.
type Manifest struct {
	ID   string `json:"id"`
	Unit string `json:"unit"`
	Head string `json:"head"`
	Base string `json:"base"`
}

type unit struct{ worktree, gitDir, branch string }

// Broker owns the Git writes of one fixture.
type Broker struct {
	remote Remote
	target string // full ref name

	// These are set only by Connect.
	get                           func(ctx context.Context, path string, into any) error
	repoID                        int64
	repo, checkout, gitDir, trees string

	units map[string]unit

	mu       sync.Mutex // one Git write at a time
	approved map[string]Manifest
	merges   []Manifest
}

// ForFixture returns the broker for a fixture's worktrees.
func ForFixture(m *fixtures.Manifest) *Broker {
	b := &Broker{remote: Remote{URL: m.Remote, Dir: filepath.Join(filepath.Dir(m.Remote), "broker.git"),
		Objects: filepath.Join(m.Checkout, ".git", "objects")}, target: "refs/heads/main", units: map[string]unit{}, approved: map[string]Manifest{}}
	for _, path := range m.Worktrees {
		name := filepath.Base(path)
		b.units[name] = unit{worktree: path, gitDir: filepath.Join(m.Checkout, ".git", "worktrees", name), branch: "refs/heads/fixture/" + name}
	}
	return b
}

// git runs Git on a unit. It names the Git folder itself, because an agent can
// rewrite the worktree's .git file, and it turns off everything that a
// repository can use to run a program.
func (u unit) git(ctx context.Context, args ...string) (string, error) {
	return gitcmd.Run(ctx, u.worktree, append([]string{
		"--git-dir=" + u.gitDir, "--work-tree=" + u.worktree,
		"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "commit.gpgSign=false",
	}, args...)...)
}

func (b *Broker) unit(name string) (unit, error) {
	u, ok := b.units[name]
	if !ok {
		return u, refuse("unknown unit %q", name)
	}
	return u, nil
}

// Head returns the commit that a unit's branch is at.
func (b *Broker) Head(ctx context.Context, name string) (string, error) {
	u, err := b.unit(name)
	if err != nil {
		return "", err
	}
	return u.git(ctx, "rev-parse", "--verify", u.branch)
}

// Clean returns a unit's head, and whether its worktree has no other changes.
func (b *Broker) Clean(ctx context.Context, name string) (head string, clean bool, err error) {
	u, err := b.unit(name)
	if err != nil {
		return "", false, err
	}
	if head, err = b.Head(ctx, name); err != nil {
		return "", false, err
	}
	changes, err := u.git(ctx, "status", "--porcelain", "--untracked-files=all")
	return head, changes == "", err
}

// Checkpoint commits everything in a unit's worktree and pushes its branch. It
// refuses if the unit is not at expectedHead. If the push fails it still returns
// the new commit, which stays in the unit until Reconcile or a later push.
func (b *Broker) Checkpoint(ctx context.Context, name, expectedHead, summary string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u, err := b.unitAt(ctx, name, expectedHead)
	if err != nil {
		return "", err
	}
	if _, err := u.git(ctx, "add", "--all"); err != nil {
		return "", err
	}
	staged, err := u.git(ctx, "diff", "--cached", "--name-only", "--no-ext-diff")
	if err != nil {
		return "", err
	}
	if staged == "" {
		return "", refuse("there is nothing to commit")
	}
	if _, err := u.git(ctx, "commit", "-q", "--no-verify", "-m", summary); err != nil {
		return "", err
	}
	sha, err := b.Head(ctx, name)
	if err != nil {
		return "", err
	}
	return sha, b.push(ctx, u, sha)
}

// noNestedRepository stops Git from reading a configuration that an agent wrote.
func noNestedRepository(root string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.EqualFold(d.Name(), ".git") && filepath.Dir(path) != root {
			return refuse("the worktree contains another repository")
		}
		return nil
	})
}

// state returns a unit's pushed head and the target it would merge into.
func (b *Broker) state(ctx context.Context, name string) (head, base string, err error) {
	u, err := b.unit(name)
	if err != nil {
		return "", "", err
	}
	if head, err = b.remote.Ref(ctx, u.branch); err != nil {
		return "", "", err
	}
	base, err = b.remote.Ref(ctx, b.target)
	return head, base, err
}

// Approve records the driver's approval of a unit's pushed head. Only the
// driver's own page may call it.
func (b *Broker) Approve(ctx context.Context, name string) (Manifest, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	head, base, err := b.state(ctx, name)
	if err != nil {
		return Manifest{}, err
	}
	if head == "" {
		return Manifest{}, refuse("the unit has no pushed commits")
	}
	m := Manifest{ID: "manifest-" + rand.Text(), Unit: name, Head: head, Base: base}
	b.approved[m.ID] = m
	return m, nil
}

// RequestMerge records a merge if an approved manifest still matches what is on
// the remote.
func (b *Broker) RequestMerge(ctx context.Context, name, manifestID, expectedHead string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	m, ok := b.approved[manifestID]
	if !ok || m.Unit != name {
		return refuse("the driver has not approved this manifest for the unit")
	}
	head, base, err := b.state(ctx, name)
	if err != nil {
		return err
	}
	if m.Head != expectedHead || m.Head != head || m.Base != base {
		return refuse("the unit or its target changed after the approval")
	}
	if slices.Contains(b.merges, m) {
		return refuse("this manifest was already used")
	}
	b.merges = append(b.merges, m)
	return nil
}

// Merges returns the merge requests that the broker accepted.
func (b *Broker) Merges() []Manifest {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.merges)
}
