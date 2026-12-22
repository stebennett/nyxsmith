package adapters

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stebennett/nyxsmith/spikes/fakeagent"
)

// The test binary doubles as the agent, so every test uses a real child process.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "fake-agent" {
		if err := fakeagent.Run(os.Stdin, os.Stdout, os.Stderr, os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) == 2 && os.Args[1] == "print-env" {
		for _, e := range os.Environ() {
			fmt.Fprintln(os.Stderr, e)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type recorder struct {
	mu     sync.Mutex
	events []Event
	added  chan struct{}
}

func newRecorder() *recorder { return &recorder{added: make(chan struct{}, 1000)} }

func (r *recorder) sink(e Event) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
	r.added <- struct{}{}
}

func (r *recorder) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var b strings.Builder
	for _, e := range r.events {
		if e.Kind == Message {
			b.WriteString(e.Text)
		}
	}
	return b.String()
}

// wait returns the first event of a kind.
func (r *recorder) wait(t *testing.T, kind EventKind) Event {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		r.mu.Lock()
		for _, e := range r.events {
			if e.Kind == kind {
				r.mu.Unlock()
				return e
			}
		}
		r.mu.Unlock()
		select {
		case <-r.added:
		case <-timeout:
			t.Fatalf("no %s event arrived", kind)
		}
	}
}

func config(state string) Config {
	return Config{Name: "fake", Kind: Fake, Command: []string{os.Args[0], "fake-agent", state}, SignInMethod: "fake-login"}
}

func start(t *testing.T, state string) (*Client, *recorder) {
	t.Helper()
	r := newRecorder()
	c, err := Start(t.Context(), config(state), t.TempDir(), r.sink)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c, r
}

func session(t *testing.T) (*Client, *recorder) {
	t.Helper()
	c, r := start(t, t.TempDir())
	if err := c.SignIn(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.NewSession(t.Context()); err != nil {
		t.Fatal(err)
	}
	return c, r
}

type turn struct {
	stop string
	err  error
}

func prompt(c *Client, text string) <-chan turn {
	ch := make(chan turn, 1)
	go func() {
		stop, err := c.Prompt(context.Background(), text)
		ch <- turn{stop, err}
	}()
	return ch
}

func result(t *testing.T, ch <-chan turn) turn {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("the turn did not end")
		return turn{}
	}
}

func TestSignInThenReuse(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	c, _ := start(t, state)
	if got, err := c.Status(t.Context()); err != nil || got.State != "unauthenticated" {
		t.Errorf("status = %+v, %v", got, err)
	}
	if _, err := c.NewSession(t.Context()); !errors.Is(err, ErrAuthRequired) {
		t.Errorf("session before sign-in = %v, want ErrAuthRequired", err)
	}
	if err := c.SignIn(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.Close()
	again, _ := start(t, state)
	if got, err := again.Status(t.Context()); err != nil || got.State != "authenticated" || got.Label != "Fake account" {
		t.Errorf("status after restart = %+v, %v", got, err)
	}
	if got := again.Agent(); got != "fake-runtime 1" {
		t.Errorf("agent = %q", got)
	}
}

func TestTurnsShareOneSession(t *testing.T) {
	t.Parallel()
	c, r := session(t)
	if got := result(t, prompt(c, "Summarise InRange")); got.stop != "end_turn" || got.err != nil {
		t.Fatalf("first turn = %+v", got)
	}
	if r.wait(t, Tool).Text != "Read internal/calc/calc.go" {
		t.Error("the tool call was not reported")
	}
	result(t, prompt(c, "And again"))
	if got := r.text(); !strings.HasPrefix(got, "Turn 1: InRange checks that a number is in a range.Turn 2:") ||
		!strings.HasSuffix(got, "You asked before: Summarise InRange") {
		t.Errorf("text = %q", got)
	}
}

func TestQuestionIsAnsweredOnce(t *testing.T) {
	t.Parallel()
	c, r := session(t)
	done := prompt(c, "fake:question")
	q := r.wait(t, Question).Request
	if q == nil || len(q.Fields) != 1 || q.Fields[0].Name != "strategy" || !q.Fields[0].Required || len(q.Fields[0].Choices) != 2 {
		t.Fatalf("question = %+v", q)
	}
	for name, a := range map[string]Answer{
		"not a choice": {Action: "accept", Content: map[string]string{"strategy": "reckless"}},
		"missing":      {Action: "accept"},
		"extra field":  {Action: "accept", Content: map[string]string{"strategy": "small", "x": "y"}},
		"bad action":   {Action: "maybe"},
	} {
		if err := c.Answer(q.ID, a); err == nil {
			t.Errorf("%s: the answer was accepted", name)
		}
	}
	if err := c.Answer("other", Answer{Action: "decline"}); err == nil {
		t.Error("an answer to an unknown request was accepted")
	}
	good := Answer{Action: "accept", Content: map[string]string{"strategy": "small"}}
	if err := c.Answer(q.ID, good); err != nil {
		t.Fatal(err)
	}
	if err := c.Answer(q.ID, good); err == nil {
		t.Error("a second answer was accepted")
	}
	result(t, done)
	if got := r.text(); got != "Answer: accept small" {
		t.Errorf("text = %q", got)
	}
	if got := r.wait(t, Resolved).Text; got != "strategy: small" {
		t.Errorf("the record of the answer = %q", got)
	}
	if got := r.wait(t, Question).Text; got != "Which approach should I take?" {
		t.Errorf("the record of the question = %q", got)
	}
}

func TestPermissionIsNeverAutomatic(t *testing.T) {
	t.Parallel()
	for option, want := range map[string]string{"yes": "Permission: selected yes", "no": "Permission: selected no"} {
		c, r := session(t)
		done := prompt(c, "fake:permission")
		p := r.wait(t, Approval).Request
		if p == nil || p.Text != "Write docs/test-note.md" || len(p.Options) != 2 {
			t.Fatalf("request = %+v", p)
		}
		select {
		case got := <-done:
			t.Fatalf("the turn ended without a decision: %+v", got)
		case <-time.After(50 * time.Millisecond):
		}
		if err := c.Answer(p.ID, Answer{Action: "accept", Option: "always"}); err == nil {
			t.Error("an option that was not offered was accepted")
		}
		if err := c.Answer(p.ID, Answer{Action: "accept", Option: option}); err != nil {
			t.Fatal(err)
		}
		result(t, done)
		if got := r.text(); got != want {
			t.Errorf("text = %q, want %q", got, want)
		}
		if got, want := r.wait(t, Resolved).Text, map[string]string{"yes": "Allow once", "no": "Reject"}[option]; got != want {
			t.Errorf("the record of the decision = %q, want %q", got, want)
		}
		if got := r.wait(t, Approval).Text; got != "Write docs/test-note.md" {
			t.Errorf("the record of the request = %q", got)
		}
	}
}

func TestInterruptIsAcknowledged(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"long", "question", "permission"} {
		t.Run(scenario, func(t *testing.T) {
			c, r := session(t)
			done := prompt(c, "fake:"+scenario)
			r.wait(t, map[string]EventKind{"long": Message, "question": Question, "permission": Approval}[scenario])
			if !c.Interrupt(5 * time.Second) {
				t.Error("the agent did not acknowledge")
			}
			if got := result(t, done); got.stop != "cancelled" && !strings.Contains(r.text(), "cancel") {
				t.Errorf("turn = %+v, text %q", got, r.text())
			}
		})
	}
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func waitDead(t *testing.T, pid int) {
	t.Helper()
	for range 200 {
		if !alive(pid) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("process %d is still running", pid)
}

func TestInterruptKillsAnAgentThatIgnoresIt(t *testing.T) {
	t.Parallel()
	c, r := session(t)
	done := prompt(c, "fake:hang")
	child, err := strconv.Atoi(strings.TrimPrefix(r.wait(t, Message).Text, "child "))
	if err != nil {
		t.Fatal(err)
	}
	if !alive(child) || !alive(c.PID()) {
		t.Fatal("the processes are not running")
	}
	if c.Interrupt(100 * time.Millisecond) {
		t.Error("the agent acknowledged")
	}
	if got := result(t, done); !errors.Is(got.err, ErrExited) {
		t.Errorf("turn = %+v, want ErrExited", got)
	}
	waitDead(t, child)
	waitDead(t, c.PID())
}

// A shell command in a session of its own must not outlive the agent, however
// the agent ends.
func TestDetachedCommandsEndWithTheAgent(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"detach", "detach-hang", "detach-crash"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			c, r := session(t)
			done := prompt(c, "fake:"+scenario)
			child, err := strconv.Atoi(strings.TrimPrefix(r.wait(t, Message).Text, "child "))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = syscall.Kill(-child, syscall.SIGKILL) })
			if !alive(child) {
				t.Fatal("the command is not running")
			}
			if scenario != "detach-crash" {
				c.Interrupt(100 * time.Millisecond)
			}
			result(t, done)
			c.Close()
			if alive(child) {
				t.Error("the command is still running after Close")
			}
		})
	}
}

func TestResumeInANewProcess(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	c, _ := start(t, state)
	if err := c.SignIn(t.Context()); err != nil {
		t.Fatal(err)
	}
	id, err := c.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	result(t, prompt(c, "first"))
	c.Close()
	again, r := start(t, state)
	if err := again.ResumeSession(t.Context(), "missing"); err == nil {
		t.Error("an unknown session was resumed")
	}
	if err := again.ResumeSession(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	result(t, prompt(again, "second"))
	if got := r.text(); !strings.HasPrefix(got, "Turn 2:") || !strings.HasSuffix(got, "You asked before: first") {
		t.Errorf("text = %q", got)
	}
}

func TestFaultsEndTheTurnClearly(t *testing.T) {
	t.Parallel()
	tests := map[string]error{
		"malformed": ErrProtocol, "oversized": ErrProtocol, "crash": ErrExited,
		"rate-limit": ErrLimit, "auth-lost": ErrAuthRequired,
	}
	for scenario, want := range tests {
		t.Run(scenario, func(t *testing.T) {
			c, _ := session(t)
			got := result(t, prompt(c, "fake:"+scenario))
			if !errors.Is(got.err, want) {
				t.Errorf("error = %v, want %v", got.err, want)
			}
			var e *Error
			if scenario == "rate-limit" && (!errors.As(got.err, &e) || e.ResetsAt != "2026-01-01T05:00:00Z") {
				t.Errorf("the reset time was lost: %#v", got.err)
			}
			if want == ErrProtocol {
				waitDead(t, c.PID())
			}
			if scenario == "crash" && !strings.Contains(c.Diagnostics(), "crashed as asked") {
				t.Errorf("diagnostics = %q", c.Diagnostics())
			}
		})
	}
}

func TestIgnoresTextThatIsNotForTheDriver(t *testing.T) {
	t.Parallel()
	c, r := session(t)
	result(t, prompt(c, "fake:thought"))
	result(t, prompt(c, "fake:stray"))
	if got := r.text(); got != "Public answertext for this session" {
		t.Errorf("text = %q", got)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if all := fmt.Sprint(r.events); strings.Contains(all, "private reasoning") {
		t.Errorf("reasoning was recorded: %s", all)
	}
}

func TestDuplicateResultIsIgnored(t *testing.T) {
	t.Parallel()
	c, _ := session(t)
	if got := result(t, prompt(c, "fake:duplicate")); got.stop != "end_turn" {
		t.Errorf("turn = %+v", got)
	}
	if got := result(t, prompt(c, "next")); got.stop != "end_turn" || got.err != nil {
		t.Errorf("the next turn = %+v", got)
	}
}

func TestAgentGetsACleanEnvironment(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "dummy-canary")
	cfg := Config{Name: "env", Kind: Fake, Command: []string{os.Args[0], "print-env"}}
	_, err := Start(t.Context(), cfg, t.TempDir(), func(Event) {})
	if !errors.Is(err, ErrExited) || !strings.Contains(err.Error(), "PATH=") {
		t.Fatalf("the environment was not reported: %v", err)
	}
	if strings.Contains(err.Error(), "dummy-canary") {
		t.Error("the agent saw OPENAI_API_KEY")
	}
	cfg.ExtraEnv = map[string]string{"OPENAI_API_KEY": "x"}
	if _, err := Start(t.Context(), cfg, t.TempDir(), func(Event) {}); err == nil || errors.Is(err, ErrExited) {
		t.Errorf("a credential variable was accepted: %v", err)
	}
}

func TestUnattendedRunsRefuseApprovals(t *testing.T) {
	t.Parallel()
	r := newRecorder()
	cfg := Config{Name: "fake", Kind: Fake, SignInMethod: "fake-login",
		Command: []string{os.Args[0], "fake-agent", t.TempDir()}, DenyApprovals: true}
	c, err := Start(t.Context(), cfg, t.TempDir(), r.sink)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.SignIn(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.NewSession(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := c.Prompt(ctx, "fake:permission"); err != nil {
		t.Fatalf("the turn waited for an answer: %v", err)
	}
	r.wait(t, Denied)
}
