package broker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/stebennett/nyxsmith/spikes/gitcmd"
)

// Remote is a repository that the broker reaches from a bare repository of its
// own. Git therefore never reads a checkout's configuration or hooks when it
// connects, but it can use the checkout's objects.
type Remote struct {
	URL     string
	Dir     string   // the broker's bare repository, created when first needed
	Objects string   // the checkout's object folder
	Helper  string   // Git credential helper; empty if the remote needs none
	Config  []string // extra settings as key=value, for tests
}

func (r Remote) git(ctx context.Context, args ...string) (string, error) {
	if _, err := os.Stat(filepath.Join(r.Dir, "HEAD")); err != nil {
		if err := os.MkdirAll(r.Dir, 0o700); err != nil {
			return "", fmt.Errorf("create the broker's repository: %w", err)
		}
		if _, err := gitcmd.Run(ctx, r.Dir, "init", "-q", "--bare"); err != nil {
			return "", err
		}
	}
	scheme, _, isURL := strings.Cut(r.URL, "://")
	if !isURL {
		scheme = "file"
	}
	config := []string{"--git-dir=" + r.Dir}
	for _, c := range append([]string{
		"core.hooksPath=/dev/null", "gc.auto=0", "maintenance.auto=false",
		"protocol.allow=never", "protocol." + scheme + ".allow=always", "http.followRedirects=false",
		"credential.helper=", // forget any other helper
		"credential.helper=" + r.Helper,
	}, r.Config...) {
		config = append(config, "-c", c)
	}
	// Git's own HOME has no .netrc, which it would otherwise use as a credential.
	return gitcmd.RunEnv(ctx, r.Dir, []string{"HOME=" + r.Dir, "GIT_OBJECT_DIRECTORY=" + r.Objects}, append(config, args...)...)
}

// Ref returns the commit that a remote ref is at, or "" if there is no such ref.
func (r Remote) Ref(ctx context.Context, ref string) (string, error) {
	out, err := r.git(ctx, "ls-remote", r.URL, ref)
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(out) { // the pattern can also match longer names
		if sha, name, _ := strings.Cut(strings.TrimSpace(line), "\t"); name == ref {
			return sha, nil
		}
	}
	return "", nil
}

// fetch copies a remote ref's objects into the checkout's object folder, without
// moving any of the checkout's refs, and returns the commit.
func (r Remote) fetch(ctx context.Context, ref string) (string, error) {
	const local = "refs/fetched/target"
	if _, err := r.git(ctx, "fetch", "-q", "--no-tags", "--no-write-fetch-head", r.URL, "+"+ref+":"+local); err != nil {
		return "", err
	}
	return r.git(ctx, "rev-parse", "--verify", local)
}

// push moves ref to sha if it is still at was, or does not exist if was is "".
func (r Remote) push(ctx context.Context, ref, was, sha string) error {
	_, err := r.git(ctx, "push", "-q", "--no-verify", "--force-with-lease="+ref+":"+was, r.URL, sha+":"+ref)
	return err
}

// The broker's own refs remember, across restarts, what it last read back from
// a remote branch and what it last tried to push.
const (
	pushedRefs  = "refs/pushed/"
	sendingRefs = "refs/sending/"
)

func (r Remote) recorded(ctx context.Context, kind, branch string) (string, error) {
	return r.git(ctx, "for-each-ref", "--format=%(objectname)", kind+branch)
}

func (r Remote) record(ctx context.Context, kind, branch, sha string) error {
	_, err := r.git(ctx, "update-ref", kind+branch, sha)
	return err
}
