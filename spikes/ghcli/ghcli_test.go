package ghcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// reply is what the stand-in CLI does for one command. The texts were captured
// from gh 2.106.0 against a fake GitHub.
type reply struct {
	Out, Err string
	Exit     int
	Status   string // what "auth status" reports from now on
	Hang     bool
}

// TestMain lets the test program stand in for gh, which is not in the dev container.
func TestMain(m *testing.M) {
	dir := os.Getenv("STAND_IN")
	if dir == "" {
		os.Exit(m.Run())
	}
	key := strings.Join(os.Args[1:min(3, len(os.Args))], " ")
	log, _ := os.OpenFile(filepath.Join(dir, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	fmt.Fprintln(log, strings.Join(os.Args[1:], " "))
	var replies map[string]reply
	b, _ := os.ReadFile(filepath.Join(dir, "replies"))
	_ = json.Unmarshal(b, &replies)
	r := replies[key]
	if key == "auth logout" && strings.HasSuffix(strings.Join(os.Args, " "), "--no-revoke") {
		r = reply{Status: signedOut}
	}
	if key == "auth status" {
		if saved, err := os.ReadFile(filepath.Join(dir, "status")); err == nil {
			r.Out = string(saved)
		}
	}
	fmt.Print(r.Out)
	fmt.Fprint(os.Stderr, r.Err)
	if r.Hang {
		time.Sleep(5 * time.Second)
	}
	if r.Status != "" {
		_ = os.WriteFile(filepath.Join(dir, "status"), []byte(r.Status), 0o600)
	}
	os.Exit(r.Exit)
}

const (
	host      = "github.com"
	signedOut = `{"hosts":{}}`
	prompt    = "\n! First copy your one-time code: ABCD-1234\nOpen this URL to continue in your web browser: https://github.com/login/device\n"
)

func account(state, problem, source, scopes string) string {
	return fmt.Sprintf(`{"hosts":{"github.com":[{"state":%q,"error":%q,"active":true,"host":"github.com","login":"octo","tokenSource":%q,"scopes":%q,"gitProtocol":"https"}]}}`,
		state, problem, source, scopes)
}

var good = account("success", "", "keyring", "repo, read:org, gist")

func standIn(t *testing.T, replies map[string]reply) (*CLI, func() string) {
	t.Helper()
	dir := t.TempDir()
	b, err := json.Marshal(replies)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "replies"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(self, host, []string{"STAND_IN=" + dir})
	if err != nil {
		t.Fatal(err)
	}
	c.secure = func(context.Context) error { return nil }
	return c, func() string {
		b, _ := os.ReadFile(filepath.Join(dir, "calls")) // absent if there were none
		return string(b)
	}
}

func TestStatusAllowsOnlyAProvenSecureConnection(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		out  string
		want State
	}{
		"connected":        {good, Connected},
		"signed out":       {signedOut, SignedOut},
		"plain file":       {account("success", "", "/x/hosts.yml", "repo"), Insecure},
		"environment":      {account("success", "", "GH_TOKEN", "repo"), Insecure},
		"refused":          {account("error", "HTTP 401: Bad credentials (https://api.github.com/)", "keyring", ""), Expired},
		"offline":          {account("error", `Get "https://api.github.com/": dial tcp: connection refused`, "keyring", ""), Unreachable},
		"timeout":          {account("timeout", "", "keyring", ""), Unreachable},
		"unknown state":    {account("new", "", "keyring", "repo"), Unreachable},
		"too little scope": {account("success", "", "keyring", "gist, public_repo"), Limited},
	} {
		c, _ := standIn(t, map[string]reply{"auth status": {Out: tc.out}})
		if got, err := c.Status(t.Context()); err != nil || got.State != tc.want {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
	c, _ := standIn(t, map[string]reply{"auth status": {Out: "no JSON"}})
	if got, err := c.Status(t.Context()); err == nil {
		t.Errorf("an unreadable status gave %+v", got)
	}
}

func TestSignIn(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		first string // the status before
		login reply
		want  string // part of the error, or empty
		shown bool
	}{
		"approved":     {signedOut, reply{Err: prompt, Status: good}, "", true},
		"expired":      {account("error", "HTTP 401: Bad", "keyring", ""), reply{Err: prompt, Status: good}, "", true},
		"refused":      {signedOut, reply{Err: prompt + "failed to authenticate via web browser: access_denied\n", Exit: 1}, "refused on GitHub", true},
		"too late":     {signedOut, reply{Err: prompt + "failed to authenticate via web browser: expired_token\n", Exit: 1}, "code expired", true},
		"other site":   {signedOut, reply{Err: strings.Replace(prompt, "github.com", "github.com.example.net", 1), Hang: true}, "another site", false},
		"no token":     {signedOut, reply{Err: prompt}, string(SignedOut), true},
		"already done": {good, reply{Exit: 1}, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, calls := standIn(t, map[string]reply{"auth status": {Out: tc.first}, "auth login": tc.login})
			var shown []Prompt
			err := c.SignIn(t.Context(), func(p Prompt) { shown = append(shown, p) })
			if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
			want := []Prompt(nil)
			if tc.shown {
				want = []Prompt{{"ABCD-1234", "https://github.com/login/device"}}
			}
			if !reflect.DeepEqual(shown, want) {
				t.Errorf("shown = %+v", shown)
			}
			if tc.shown && !strings.Contains(calls(), "--clipboard=false") {
				t.Errorf("the CLI may replace the clipboard: %s", calls())
			}
		})
	}
}

func TestSignInNeverKeepsAPlainTextToken(t *testing.T) {
	t.Parallel()
	c, calls := standIn(t, map[string]reply{"auth status": {Out: signedOut}})
	c.secure = func(context.Context) error { return ErrInsecureStore }
	if err := c.SignIn(t.Context(), func(Prompt) {}); !errors.Is(err, ErrInsecureStore) || strings.Contains(calls(), "login") {
		t.Errorf("no store: %v, calls %q", err, calls())
	}
	// The store can also fail later, when the CLI saves the token.
	plain := account("success", "", "/x/hosts.yml", "repo")
	c, _ = standIn(t, map[string]reply{"auth status": {Out: signedOut}, "auth login": {Err: prompt, Status: plain}, "auth logout": {Exit: 1}})
	if err := c.SignIn(t.Context(), func(Prompt) {}); !errors.Is(err, ErrInsecureStore) {
		t.Errorf("plain text: %v", err)
	}
	if s, err := c.Status(t.Context()); err != nil || s.State != SignedOut {
		t.Errorf("the plain text token was kept: %+v, %v", s, err)
	}
}

func TestSignInStopsWhenCancelled(t *testing.T) {
	t.Parallel()
	c, _ := standIn(t, map[string]reply{"auth status": {Out: signedOut}, "auth login": {Err: prompt, Hang: true}})
	ctx, cancel := context.WithCancel(t.Context())
	start := time.Now()
	if err := c.SignIn(ctx, func(Prompt) { cancel() }); !errors.Is(err, context.Canceled) || time.Since(start) > 4*time.Second {
		t.Errorf("err = %v after %s", err, time.Since(start))
	}
}

func TestSignOutIsHonest(t *testing.T) {
	t.Parallel()
	c, _ := standIn(t, map[string]reply{"auth status": {Out: good}, "auth logout": {Exit: 1}})
	if c.SignOut(t.Context()) == nil {
		t.Error("reported a sign-out that did not happen")
	}
	c, _ = standIn(t, map[string]reply{"auth status": {Out: good}, "auth logout": {Status: signedOut}})
	if err := c.SignOut(t.Context()); err != nil {
		t.Error(err)
	}
}

func TestGetTellsFailuresApart(t *testing.T) {
	t.Parallel()
	var got struct{ ID int }
	c, _ := standIn(t, map[string]reply{"api --hostname": {Out: `{"id":7}`}})
	if err := c.Get(t.Context(), "repos/o/r", &got); err != nil || got.ID != 7 {
		t.Errorf("got %+v, %v", got, err)
	}
	for name, tc := range map[string]struct {
		reply  reply
		status int
		off    bool
	}{
		"missing": {reply{Err: "gh: Not Found (HTTP 404)\n", Exit: 1}, 404, false},
		"refused": {reply{Err: "gh: Bad credentials (HTTP 401)\n", Exit: 1}, 401, true},
		"offline": {reply{Err: "error connecting to api.github.com\n", Exit: 1}, 0, true},
	} {
		c, _ := standIn(t, map[string]reply{"api --hostname": tc.reply})
		err := c.Get(t.Context(), "repos/o/r", &got)
		var ae *APIError
		status := 0
		if errors.As(err, &ae) {
			status = ae.Status
		}
		if err == nil || status != tc.status || errors.Is(err, ErrNotConnected) != tc.off {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestNewRefusesAWrapperScript(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexec gh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := New(path, host, nil); err == nil {
		t.Error("accepted a script")
	}
	if _, err := New("gh", host, nil); err == nil {
		t.Error("accepted a relative path")
	}
}

func TestHelperQuotesEveryWord(t *testing.T) {
	t.Parallel()
	c := &CLI{path: "/bin/echo", env: []string{"A=it's $(id) `id`"}}
	out, err := exec.Command("/bin/sh", "-c", strings.TrimPrefix(c.Helper(), "!")+" get").Output()
	if err != nil || string(out) != "auth git-credential get\n" {
		t.Errorf("ran %q, %v", out, err)
	}
	c.path = "/usr/bin/env"
	if out, _ = exec.Command("/bin/sh", "-c", strings.Replace(strings.TrimPrefix(c.Helper(), "!"), "'auth' 'git-credential'", "", 1)).Output(); string(out) != "A=it's $(id) `id`\n" {
		t.Errorf("environment = %q", out)
	}
}
