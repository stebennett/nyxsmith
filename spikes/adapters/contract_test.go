package adapters

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
)

func put(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func open(t *testing.T, cfg Config) (*Client, *recorder) {
	t.Helper()
	r := newRecorder()
	c, err := Start(t.Context(), cfg, t.TempDir(), r.sink)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	if err := c.SignIn(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.NewSession(t.Context()); err != nil {
		t.Fatal(err)
	}
	return c, r
}

func TestCapabilitiesAreNormalised(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	put(t, state, "quota.json", `{"pools":[]}`)
	cfg := config(state)
	cfg.SessionOptions = map[string]string{"model": "large"}
	c, _ := open(t, cfg)
	got := c.Capabilities()
	if got.Protocol != 1 || got.Agent != "fake-runtime 1" || len(got.Unrecognised) != 0 {
		t.Errorf("capabilities = %+v", got)
	}
	for _, name := range []string{"sign_in", "sign_out", "auth_status", "limits", "resume", "http_tools", "instructions"} {
		if got.Features[name] != Supported {
			t.Errorf("%s = %q, want supported", name, got.Features[name])
		}
	}
	// ACP has no way to say these, so they must be shown to work.
	for _, name := range []string{"questions", "approvals", "cancel"} {
		if got.Features[name] != Unknown {
			t.Errorf("%s = %q, want unknown", name, got.Features[name])
		}
	}
	if got.Model.Current != "large" || got.Effort.ID != "effort" || !slices.Equal(got.Effort.Choices, []string{"low", "high"}) ||
		!slices.Equal(got.Mode.Choices, []string{"ask", "auto"}) {
		t.Errorf("settings = %+v %+v %+v", got.Model, got.Effort, got.Mode)
	}
}

func TestMissingAndNewCapabilitiesAreVisible(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	put(t, state, "bare", "")
	cfg := config(state)
	c, _ := open(t, cfg)
	got := c.Capabilities()
	want := map[string]Support{"sign_in": Supported, "auth_status": Unsupported, "resume": Unsupported, "http_tools": Unsupported,
		"instructions": Unsupported, "limits": Unknown}
	for name, support := range want {
		if got.Features[name] != support {
			t.Errorf("%s = %q, want %q", name, got.Features[name], support)
		}
	}
	if !slices.Equal(got.Unrecognised, []string{"telepathy"}) || got.Model.ID != "" {
		t.Errorf("capabilities = %+v", got)
	}
	// A session must not open without something that the run depends on.
	for name, change := range map[string]func(*Config){
		"instructions": func(c *Config) { c.Instructions = "Use British English." },
		"tools":        func(c *Config) { c.Tools = []ToolServer{{Name: "harness", URL: "http://127.0.0.1:1"}} },
	} {
		cfg := cfg
		change(&cfg)
		c, err := Start(t.Context(), cfg, t.TempDir(), func(Event) {})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.NewSession(t.Context()); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: session = %v, want ErrUnsupported", name, err)
		}
		c.Close()
	}
	if err := c.ResumeSession(t.Context(), "x"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("resume = %v, want ErrUnsupported", err)
	}
}

func TestInstructionsReachTheSession(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	cfg := config(state)
	cfg.Instructions = "Use British English."
	open(t, cfg)
	b, err := os.ReadFile(filepath.Join(state, "new.json"))
	if err != nil || !strings.Contains(string(b), `"systemPrompt":{"content":[{"text":"Use British English.","type":"text"}],"mode":"append"}`) {
		t.Errorf("session request = %s, %v", b, err)
	}
}

func TestLimitsAreNormalised(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	put(t, state, "quota.json", `{"pools":[{"poolId":"plan","label":"Plan","state":"available","meters":[
		{"meterId":"w","label":"weekly","usedPercent":12.5,"resetsAt":"2026-01-01T05:00:00Z"},{"meterId":"h","label":"hourly","status":"exceeded"}]},
		{"poolId":"credits"}]}`)
	c, _ := open(t, config(state))
	got, err := c.Limits(t.Context())
	if err != nil || len(got) != 3 {
		t.Fatalf("limits = %+v, %v", got, err)
	}
	if got[0].Name != "Plan weekly" || got[0].State != "available" || *got[0].UsedPercent != 12.5 || got[0].ResetsAt == "" {
		t.Errorf("weekly = %+v", got[0])
	}
	if got[1].State != "exceeded" || got[1].UsedPercent != nil || got[1].ResetsAt != "" {
		t.Errorf("hourly = %+v", got[1])
	}
	if got[2].Name != "credits" || got[2].State != "unknown" {
		t.Errorf("credits = %+v", got[2])
	}
	none, _ := session(t)
	if got, err := none.Limits(t.Context()); !errors.Is(err, ErrUnsupported) || got != nil {
		t.Errorf("limits of an agent without them = %v, %v", got, err)
	}
}

func TestReasons(t *testing.T) {
	t.Parallel()
	if got := Reason(nil); got != "" {
		t.Errorf("no error = %q", got)
	}
	for scenario, want := range map[string]string{"rate-limit": "limit", "auth-lost": "auth_required", "overloaded": "overloaded",
		"malformed": "protocol", "crash": "exited", "no-such-scenario": "agent_error"} {
		c, _ := session(t)
		if got := Reason(result(t, prompt(c, "fake:"+scenario)).err); got != want {
			t.Errorf("%s = %q, want %q", scenario, got, want)
		}
	}
	for err, want := range map[error]string{ErrBilling: "billing", ErrUnsupported: "unsupported", context.DeadlineExceeded: "timeout", errors.New("x"): "internal"} {
		if got := Reason(fmt.Errorf("wrapped: %w", err)); got != want {
			t.Errorf("%v = %q, want %q", err, got, want)
		}
	}
}

func TestAnAgentCannotFillMemory(t *testing.T) {
	t.Parallel()
	c, r := session(t)
	done := prompt(c, "fake:ask-flood")
	r.wait(t, Approval)
	time.Sleep(200 * time.Millisecond)
	c.mu.Lock()
	open := len(c.requests)
	c.mu.Unlock()
	if open != maxRequests {
		t.Errorf("%d requests are open, want %d", open, maxRequests)
	}
	c.Interrupt(5 * time.Second)
	result(t, done)
	c, r = session(t)
	result(t, prompt(c, "fake:huge-text"))
	if got := r.wait(t, Message).Text; len(got) > maxText+10 || !utf8.ValidString(got) || !strings.HasSuffix(got, "[cut]") {
		t.Errorf("text has %d bytes", len(got))
	}
}

// A harness that was killed cannot end its agents, so the next one must.
func TestLeftoverProcessesCanBeEnded(t *testing.T) {
	t.Parallel()
	seen := make(chan []Process, 100)
	cfg := config(t.TempDir())
	cfg.OnProcesses = func(p []Process) { seen <- p }
	c, r := open(t, cfg)
	prompt(c, "fake:detach")
	child, err := strconv.Atoi(strings.TrimPrefix(r.wait(t, Message).Text, "child "))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-child, syscall.SIGKILL) })
	var all []Process
	for timeout := time.After(5 * time.Second); !slices.ContainsFunc(all, func(p Process) bool { return p.ID == child }); {
		select {
		case all = <-seen:
		case <-timeout:
			t.Fatalf("the command was not reported: %v", all)
		}
	}
	other := slices.Clone(all)
	for i := range other {
		other[i].Started = "another time"
	}
	EndProcesses(other)
	if !alive(child) || !alive(c.PID()) {
		t.Fatal("a process with a reused ID was killed")
	}
	state, err := exec.Command("/bin/ps", "-o", "state=", "-p", strconv.Itoa(child)).Output()
	if err != nil || strings.HasPrefix(string(state), "T") {
		t.Errorf("a process with a reused ID was stopped: %s, %v", state, err)
	}
	EndProcesses(all)
	waitDead(t, child)
	waitDead(t, c.PID())
}

// The data is what the pinned adapters sent for a scripted provider failure.
func TestProviderTroubleIsNamedInTheData(t *testing.T) {
	t.Parallel()
	for data, want := range map[string]string{
		`{"errorKind":"server_error"}`: "overloaded", `{"errorKind":"overloaded"}`: "overloaded",
		`{"errorKind":"rate_limit"}`: "overloaded", // a burst of requests, not a used-up plan
		`{"message":"Codex turn failed.","codexErrorInfo":"serverOverloaded"}`: "overloaded",
		`{"errorKind":"invalid_request"}`:                                      "agent_error",
		`{"codexErrorInfo":{"httpConnectionFailed":{"httpStatusCode":500}}}`:   "agent_error", `"text"`: "agent_error", ``: "agent_error",
	} {
		if got := Reason(classify(&rpcError{Code: -32603, Message: "Internal error", Data: []byte(data)})); got != want {
			t.Errorf("%s = %q, want %q", data, got, want)
		}
	}
	limit := classify(&rpcError{Code: codeLimit, Data: []byte(`{"errorKind":"rate_limit","resetsAt":"2026-01-01T05:00:00Z"}`)})
	if Reason(limit) != "limit" || limit.(*Error).ResetsAt == "" {
		t.Errorf("a plan limit = %+v", limit)
	}
}
