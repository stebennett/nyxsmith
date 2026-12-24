package broker

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/stebennett/nyxsmith/spikes/gitcmd"
)

var (
	// ErrBlocked means that GitHub could not be used and nothing changed there.
	ErrBlocked = errors.New("GitHub is not available")
	// ErrUnconfirmed means that a push may have reached GitHub. Reconcile settles it.
	ErrUnconfirmed = errors.New("GitHub has not confirmed the push")
)

// Project identifies the driver's checkout and the repository chosen for it.
type Project struct {
	Checkout string // the top folder of the main checkout, not of a worktree
	RepoID   int64  // GitHub's stable ID; names can change hands
	Target   string // branch name; empty for the repository's default
	Dir      string // folder for the broker's files and worktrees, outside the checkout
	Host     string
	BaseURL  string // for tests; empty means https:// and Host
	Get      func(ctx context.Context, path string, into any) error
	Helper   string   // Git credential helper
	Config   []string // extra Git settings, for tests
}

// Unit is a managed branch and its worktree.
type Unit struct{ Name, Branch, Worktree, Base string }

type repository struct {
	ID            int64
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
	Permissions   struct{ Push bool }
}

// remoteAddress accepts the forms GitHub offers, without a password.
var remoteAddress = regexp.MustCompile(`^(?:https://|ssh://git@|git@)([A-Za-z0-9.-]+)[/:]([A-Za-z0-9-]+/[A-Za-z0-9._-]+?)(?:\.git)?/?$`)

var unitName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Connect checks that the checkout belongs to the chosen repository and returns
// its broker. It changes nothing in the checkout or on GitHub.
func Connect(ctx context.Context, p Project) (*Broker, error) {
	gitDir, err := checkoutGitDir(ctx, p)
	if err != nil {
		return nil, err
	}
	name, err := originName(ctx, p)
	if err != nil {
		return nil, err
	}
	b := &Broker{get: p.Get, repoID: p.RepoID, repo: name, gitDir: gitDir, checkout: p.Checkout, trees: filepath.Join(p.Dir, "worktrees"),
		units: map[string]unit{}, approved: map[string]Manifest{}}
	r, err := b.verify(ctx)
	if err != nil {
		return nil, err
	}
	b.repo = r.FullName // GitHub follows a renamed repository when it is read
	target := p.Target
	if target == "" {
		target = r.DefaultBranch
	}
	if _, err := gitcmd.Run(ctx, p.Checkout, "check-ref-format", "refs/heads/"+target); err != nil || strings.HasPrefix(target, "-") {
		return nil, refuse("%q is not a branch name", target)
	}
	b.target = "refs/heads/" + target
	base := p.BaseURL
	if base == "" {
		base = "https://" + p.Host
	}
	b.remote = Remote{URL: base + "/" + b.repo + ".git", Dir: filepath.Join(p.Dir, "remote.git"),
		Objects: filepath.Join(gitDir, "objects"), Helper: p.Helper, Config: p.Config}
	sha, err := b.remote.Ref(ctx, b.target)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBlocked, err)
	}
	if sha == "" {
		return nil, refuse("the target branch %q does not exist on GitHub", target)
	}
	return b, nil
}

// checkoutGitDir returns the Git folder of the driver's main checkout.
func checkoutGitDir(ctx context.Context, p Project) (string, error) {
	top, err := filepath.EvalSymlinks(p.Checkout)
	if err != nil {
		return "", refuse("the checkout cannot be opened")
	}
	out, err := gitcmd.Run(ctx, p.Checkout, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir")
	paths := strings.Split(out, "\n")
	if err != nil || len(paths) != 3 || paths[0] != top {
		return "", refuse("%s is not the top folder of a Git checkout", p.Checkout)
	}
	if paths[1] != paths[2] {
		return "", refuse("%s is a linked worktree; choose the main checkout", p.Checkout)
	}
	if err := os.MkdirAll(filepath.Dir(p.Dir), 0o700); err != nil {
		return "", err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(p.Dir))
	if err != nil {
		return "", err
	}
	if rel, err := filepath.Rel(top, parent); err != nil || rel == "." || filepath.IsLocal(rel) {
		return "", refuse("the broker's folder must be outside the checkout")
	}
	return paths[2], nil
}

// originName returns the repository that every origin address names, after the
// checkout's own rewriting rules.
func originName(ctx context.Context, p Project) (string, error) {
	name := ""
	for _, args := range [][]string{{"--all"}, {"--push", "--all"}} {
		out, err := gitcmd.Run(ctx, p.Checkout, append(append([]string{"remote", "get-url"}, args...), "origin")...)
		if err != nil {
			return "", refuse("the checkout has no origin remote")
		}
		for line := range strings.Lines(out) {
			m := remoteAddress.FindStringSubmatch(strings.TrimSpace(line)) // never shown: it may hold a password
			if m == nil || !strings.EqualFold(m[1], p.Host) {
				return "", refuse("origin is not a plain address on %s", p.Host)
			}
			if name != "" && !strings.EqualFold(name, m[2]) {
				return "", refuse("origin names more than one repository")
			}
			name = m[2]
		}
	}
	return name, nil
}

// verify checks that the repository name still belongs to the chosen repository.
func (b *Broker) verify(ctx context.Context) (repository, error) {
	var r repository
	if b.get == nil { // a local fixture has no GitHub identity
		return r, nil
	}
	if err := b.get(ctx, "repos/"+b.repo, &r); err != nil {
		return r, fmt.Errorf("%w: %w", ErrBlocked, err)
	}
	switch {
	case r.ID == 0 || r.ID != b.repoID:
		return r, refuse("%s is not the repository that was chosen", b.repo)
	case !r.Permissions.Push:
		return r, refuse("this account cannot push to %s", b.repo)
	}
	return r, nil
}

// StartUnit creates a branch and worktree at the target's current commit.
func (b *Broker) StartUnit(ctx context.Context, name string) (Unit, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !unitName.MatchString(name) {
		return Unit{}, refuse("%q is not a unit name", name)
	}
	if _, ok := b.units[name]; ok {
		return Unit{}, refuse("unit %q has already started", name)
	}
	if _, err := b.verify(ctx); err != nil {
		return Unit{}, err
	}
	base, err := b.remote.fetch(ctx, b.target)
	if err != nil {
		return Unit{}, fmt.Errorf("%w: %w", ErrBlocked, err)
	}
	id := strings.ToLower(rand.Text()[:12])
	u := Unit{Name: name, Branch: "refs/heads/nyxsmith/" + name + "/" + id, Worktree: filepath.Join(b.trees, name+"-"+id), Base: base}
	if err := os.MkdirAll(b.trees, 0o700); err != nil {
		return Unit{}, err
	}
	if _, err := gitcmd.Run(ctx, b.checkout, "-c", "core.hooksPath=/dev/null", "worktree", "add", "-q", "--no-track",
		"-b", strings.TrimPrefix(u.Branch, "refs/heads/"), u.Worktree, base); err != nil {
		return Unit{}, err
	}
	b.units[name] = b.managed(u)
	return u, nil
}

func (b *Broker) managed(u Unit) unit {
	// Not read from the worktree, where an agent can change it.
	return unit{worktree: u.Worktree, branch: u.Branch, gitDir: filepath.Join(b.gitDir, "worktrees", filepath.Base(u.Worktree))}
}

// Resume takes back a unit that StartUnit created before a restart.
func (b *Broker) Resume(ctx context.Context, u Unit) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	id, ok := strings.CutPrefix(u.Branch, "refs/heads/nyxsmith/"+u.Name+"/")
	if !ok || !unitName.MatchString(u.Name) || !unitName.MatchString(id) || u.Worktree != filepath.Join(b.trees, u.Name+"-"+id) {
		return refuse("this is not a unit that the broker started")
	}
	m := b.managed(u)
	if current, err := m.git(ctx, "symbolic-ref", "HEAD"); err != nil || current != u.Branch {
		return refuse("the worktree is not on its own branch")
	}
	b.units[u.Name] = m
	return nil
}

// Push sends a unit's local commits. It refuses any destination but the unit's
// own branch, and an expectedRemote that is not what the broker last read back.
func (b *Broker) Push(ctx context.Context, name, destination, expectedRemote string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	u, err := b.unit(name)
	if err != nil {
		return err
	}
	if destination != u.branch {
		return refuse("the unit may not push to %q", destination)
	}
	if pushed, err := b.remote.recorded(ctx, pushedRefs, u.branch); err != nil {
		return err
	} else if pushed != expectedRemote {
		return refuse("the remote branch was last seen at %q", pushed)
	}
	head, err := b.Head(ctx, name)
	if err != nil {
		return err
	}
	return b.push(ctx, u, head)
}

// Reconcile compares a unit with GitHub after a failed or unconfirmed push, and
// pushes only if the commit did not arrive. It returns the confirmed commit.
func (b *Broker) Reconcile(ctx context.Context, name string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u, err := b.unit(name)
	if err != nil {
		return "", err
	}
	head, err := b.Head(ctx, name)
	if err != nil {
		return "", err
	}
	return head, b.push(ctx, u, head)
}

// push moves a unit's remote branch to sha and succeeds only once GitHub shows
// it there. It never replaces a commit that the broker did not put there.
func (b *Broker) push(ctx context.Context, u unit, sha string) error {
	if _, err := b.verify(ctx); err != nil {
		return err
	}
	remote, err := b.remote.Ref(ctx, u.branch)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBlocked, err)
	}
	pushed, err := b.remote.recorded(ctx, pushedRefs, u.branch)
	if err != nil {
		return err
	}
	if remote != pushed {
		sent, err := b.remote.recorded(ctx, sendingRefs, u.branch)
		if err != nil {
			return err
		}
		if remote == "" || remote != sent { // otherwise an unconfirmed push did arrive
			return refuse("the remote branch is at an unexpected commit %q", remote)
		}
		if err := b.remote.record(ctx, pushedRefs, u.branch, remote); err != nil {
			return err
		}
	}
	if remote == sha {
		return nil
	}
	if err := b.remote.record(ctx, sendingRefs, u.branch, sha); err != nil {
		return err
	}
	pushErr := b.remote.push(ctx, u.branch, remote, sha)
	now, err := b.remote.Ref(ctx, u.branch)
	switch {
	case err != nil:
		return errors.Join(ErrUnconfirmed, pushErr, err)
	case now == sha:
		return b.remote.record(ctx, pushedRefs, u.branch, sha)
	case now == remote:
		return errors.Join(ErrBlocked, pushErr)
	}
	return refuse("the remote branch moved to %q during the push", now)
}

// Sync rebases a unit on the target's current commit and replaces its remote
// branch. The worktree must be clean and at expectedHead. On a conflict the unit
// stays as it was.
func (b *Broker) Sync(ctx context.Context, name, expectedHead string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	u, err := b.unitAt(ctx, name, expectedHead)
	if err != nil {
		return "", err
	}
	if dirty, err := u.git(ctx, "status", "--porcelain"); err != nil {
		return "", err
	} else if dirty != "" {
		return "", refuse("the worktree has uncommitted changes")
	}
	if _, err := b.verify(ctx); err != nil {
		return "", err
	}
	base, err := b.remote.fetch(ctx, b.target)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrBlocked, err)
	}
	if _, err := u.git(ctx, "rebase", "-q", base); err != nil {
		if _, abortErr := u.git(ctx, "rebase", "--abort"); abortErr != nil {
			return "", errors.Join(err, abortErr)
		}
		return "", refuse("the unit conflicts with the target")
	}
	head, err := b.Head(ctx, name)
	if err != nil {
		return "", err
	}
	return head, b.push(ctx, u, head)
}

// unitAt returns a unit if it is on its own branch at expectedHead and its
// worktree holds no other repository.
func (b *Broker) unitAt(ctx context.Context, name, expectedHead string) (unit, error) {
	u, err := b.unit(name)
	if err != nil {
		return u, err
	}
	head, err := b.Head(ctx, name)
	if err != nil {
		return u, err
	}
	current, err := u.git(ctx, "symbolic-ref", "HEAD")
	if err != nil {
		return u, err
	}
	if head != expectedHead || current != u.branch {
		return u, refuse("the unit is at %s on %s", head, current)
	}
	return u, noNestedRepository(u.worktree)
}
