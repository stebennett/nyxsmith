// Package ghcli connects to GitHub through the official GitHub CLI. The CLI
// signs in, stores the token in the system credential store and gives it to Git.
// This package never asks for the token, so the harness never holds it.
package ghcli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	callTimeout   = 30 * time.Second
	signInTimeout = 16 * time.Minute // GitHub's codes last 15 minutes
	maxOutput     = 10 << 20
	apiVersion    = "2026-03-10"
)

// Reasons why GitHub cannot be used.
var (
	ErrNotConnected  = errors.New("GitHub is not connected")
	ErrInsecureStore = errors.New("the GitHub token would be kept outside the system credential store")
)

// State says whether GitHub can be used. Only Connected allows work.
type State string

// The connection states.
const (
	Connected   State = "connected"
	SignedOut   State = "signed_out"
	Expired     State = "expired"     // GitHub refused the token
	Unreachable State = "unreachable" // GitHub gave no usable answer, so the token is unproven
	Insecure    State = "insecure"    // the token is in a plain file or an environment variable
	Limited     State = "limited"     // the token lacks access to repositories
)

// Status is what the CLI and GitHub report. It never contains the token.
type Status struct {
	State  State    `json:"state"`
	Login  string   `json:"login,omitempty"`
	Scopes []string `json:"scopes,omitempty"`
}

// Prompt is what the driver needs to finish signing in.
type Prompt struct {
	Code string `json:"code"`
	URL  string `json:"url"`
}

// APIError is a reply from GitHub that was not a success.
type APIError struct{ Status int }

func (e *APIError) Error() string { return fmt.Sprintf("GitHub replied with status %d", e.Status) }

// CLI runs one GitHub CLI program for one host.
type CLI struct {
	path, host string
	env        []string
	secure     func(context.Context) error // checks for a credential store
}

// New returns a CLI that runs the program at path with only env, and with
// telemetry, update checks and terminal questions turned off. It refuses a script, because a wrapper can change which account is used.
func New(path, host string, env []string) (*CLI, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("the GitHub CLI path %q is not absolute", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open the GitHub CLI: %w", err)
	}
	defer f.Close()
	start := make([]byte, 2)
	if _, err := io.ReadFull(f, start); err != nil {
		return nil, fmt.Errorf("read the GitHub CLI: %w", err)
	}
	if string(start) == "#!" {
		return nil, fmt.Errorf("%s is a script that wraps the GitHub CLI; choose the program itself", path)
	}
	c := &CLI{path: path, host: host, env: append(slices.Clone(env), "GH_TELEMETRY=0", "GH_NO_UPDATE_NOTIFIER=1", "GH_PROMPT_DISABLED=1")}
	c.secure = c.credentialStore
	return c, nil
}

func (c *CLI) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.path, args...)
	cmd.Dir = "/" // the CLI otherwise reads settings from the current repository
	cmd.Env = c.env
	cmd.WaitDelay = time.Second
	return cmd
}

// run returns the program's standard output and standard error.
func (c *CLI) run(ctx context.Context, args ...string) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	cmd := c.command(ctx, args...)
	var stdout, stderr limited
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.String(), err
}

// limited is a buffer that refuses more than maxOutput bytes.
type limited struct{ bytes.Buffer }

func (l *limited) Write(b []byte) (int, error) {
	if l.Len()+len(b) > maxOutput {
		return 0, errors.New("too much output")
	}
	return l.Buffer.Write(b)
}

// Status asks the CLI where the token is and GitHub whether it still works.
func (c *CLI) Status(ctx context.Context) (Status, error) {
	out, _, err := c.run(ctx, "auth", "status", "--hostname", c.host, "--active", "--json", "hosts")
	if err != nil {
		return Status{}, fmt.Errorf("ask the GitHub CLI for its status: %w", err)
	}
	var reply struct {
		Hosts map[string][]struct{ State, Error, Login, TokenSource, Scopes string }
	}
	if err := json.Unmarshal(out, &reply); err != nil {
		return Status{}, errors.New("the GitHub CLI gave an unreadable status")
	}
	accounts := reply.Hosts[c.host]
	if len(accounts) == 0 {
		return Status{State: SignedOut}, nil
	}
	a := accounts[0]
	s := Status{State: Unreachable, Login: a.Login}
	for scope := range strings.SplitSeq(a.Scopes, ",") {
		if scope = strings.TrimSpace(scope); scope != "" {
			s.Scopes = append(s.Scopes, scope)
		}
	}
	switch {
	case a.TokenSource != "keyring":
		s.State = Insecure
	case a.State == "success" && slices.Contains(s.Scopes, "repo"):
		s.State = Connected
	case a.State == "success":
		s.State = Limited
	case strings.HasPrefix(a.Error, "HTTP 401"):
		s.State = Expired
	}
	return s, nil
}

// credentialStore fails if macOS has no keychain to keep the token in. The CLI
// would then write it to a plain file and still report success.
func (c *CLI) credentialStore(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, "/usr/bin/security", "default-keychain")
	cmd.Env = c.env
	if err := cmd.Run(); err != nil {
		return ErrInsecureStore
	}
	return nil
}

var (
	codeLine = regexp.MustCompile(`one-time code\W+([A-Z0-9]{4}-[A-Z0-9]{4})\b`)
	linkLine = regexp.MustCompile(`https?://\S+`)
)

// SignIn runs the CLI's device sign-in. It calls show once, with the code that
// the driver enters on GitHub's own page. It keeps a sign-in that still works.
func (c *CLI) SignIn(ctx context.Context, show func(Prompt)) error {
	if s, err := c.Status(ctx); err != nil || s.State == Connected {
		return err
	}
	if err := c.secure(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, signInTimeout)
	defer cancel()
	// Without --clipboard=false the CLI replaces what the driver last copied.
	cmd := c.command(ctx, "auth", "login", "--hostname", c.host, "--git-protocol", "https", "--web", "--skip-ssh-key", "--clipboard=false")
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start the GitHub sign-in: %w", err)
	}
	problem := c.follow(stderr, show)
	if problem != nil {
		cancel()
	}
	if err := cmd.Wait(); problem != nil || err != nil {
		return errors.Join(errors.New("the GitHub sign-in did not finish"), problem, context.Cause(ctx))
	}
	s, err := c.Status(ctx)
	switch {
	case err != nil:
		return err
	case s.State == Insecure:
		return errors.Join(ErrInsecureStore, c.discard(ctx, s.Login))
	case s.State != Connected:
		return fmt.Errorf("%w: the sign-in finished but the connection is %s", ErrNotConnected, s.State)
	}
	return nil
}

// follow reads the CLI's messages until it ends, and passes on the code.
func (c *CLI) follow(r io.Reader, show func(Prompt)) error {
	var p Prompt
	var problem error
	lines := bufio.NewScanner(r)
	for lines.Scan() {
		line := lines.Text()
		if m := codeLine.FindStringSubmatch(line); m != nil {
			p.Code = m[1]
		} else if link := linkLine.FindString(line); link != "" && p.Code != "" && p.URL == "" {
			if p.URL = link; !c.ownPage(link) {
				return errors.New("the GitHub CLI named a sign-in page on another site")
			}
			show(p)
		} else if reason, ok := strings.CutPrefix(line, "failed to authenticate via web browser: "); ok {
			problem = refusal(reason)
		}
	}
	return errors.Join(problem, lines.Err())
}

func refusal(reason string) error {
	switch reason {
	case "access_denied":
		return errors.New("the request was refused on GitHub")
	case "expired_token", "context deadline exceeded":
		return errors.New("the code expired")
	}
	return errors.New("GitHub gave an unexpected answer")
}

func (c *CLI) ownPage(link string) bool {
	return link == "https://"+c.host+"/login/device" ||
		c.host == "github.localhost" && link == "http://github.localhost/login/device" // the CLI's own test host
}

// discard revokes a token that must not be kept. If GitHub cannot be reached it
// still removes the local copy.
func (c *CLI) discard(ctx context.Context, login string) error {
	args := []string{"auth", "logout", "--hostname", c.host, "--user", login}
	if _, _, err := c.run(ctx, args...); err == nil {
		return nil
	}
	if _, _, err := c.run(ctx, append(args, "--no-revoke")...); err != nil {
		return errors.New("the token could not be removed")
	}
	return errors.New("the token was removed from this Mac but not revoked on GitHub")
}

// SignOut revokes the token on GitHub and removes it. Other programs that use
// the same CLI sign-in lose it too. If GitHub cannot be reached, nothing changes.
func (c *CLI) SignOut(ctx context.Context) error {
	s, err := c.Status(ctx)
	if err != nil || s.State == SignedOut {
		return err
	}
	if _, _, err := c.run(ctx, "auth", "logout", "--hostname", c.host, "--user", s.Login); err != nil {
		return errors.New("GitHub did not revoke the token, so the sign-in was kept")
	}
	return nil
}

var statusSuffix = regexp.MustCompile(`\(HTTP (\d{3})\)\s*$`)

// Get reads one REST resource. The CLI adds the token to the request.
func (c *CLI) Get(ctx context.Context, path string, into any) error {
	out, stderr, err := c.run(ctx, "api", "--hostname", c.host, "--method", "GET", "-H", "X-GitHub-Api-Version: "+apiVersion, path)
	if err != nil {
		if m := statusSuffix.FindStringSubmatch(stderr); m != nil {
			status, _ := strconv.Atoi(m[1]) // always three digits
			if status == 401 {
				return errors.Join(ErrNotConnected, &APIError{status})
			}
			return &APIError{status}
		}
		return fmt.Errorf("%w: no reply", ErrNotConnected)
	}
	if err := json.Unmarshal(out, into); err != nil {
		return errors.New("GitHub gave an unreadable reply")
	}
	return nil
}

// Helper returns the credential helper setting that lets Git ask the CLI for
// the token. Git runs it in a shell, so every part is quoted.
func (c *CLI) Helper() string {
	words := append([]string{"/usr/bin/env", "-i"}, c.env...)
	words = append(words, c.path, "auth", "git-credential")
	for i, w := range words {
		words[i] = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
	}
	return "!" + strings.Join(words, " ")
}
