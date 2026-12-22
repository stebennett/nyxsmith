package adapters

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// These are the reports of codex-acp 2.16.1 and claude-agent-acp 0.119.2. The
// signed-in subscription reports follow the adapters' source.
const (
	codexPlan   = `{"state":"authenticated","accounts":[{"label":"ChatGPT Plus","active":true,"email":"driver@example.com"}]}`
	codexKey    = `{"state":"authenticated","accounts":[{"label":"OpenAI API key","active":true}]}`
	claudePlan  = `{"state":"authenticated","accounts":[{"label":"Claude Pro","active":true,"_meta":{"claudeCode":{"kind":"account","plan":"pro"}}}]}`
	claudeKey   = `{"state":"authenticated","accounts":[{"label":"Anthropic API key","active":true,"description":"API key helper","_meta":{"claudeCode":{"kind":"api_key","detail":"API key helper"}}}]}`
	claudeToken = `{"state":"authenticated","accounts":[{"label":"Claude subscription","active":true,"_meta":{"claudeCode":{"kind":"account","detail":"OAuth token"}}}]}`
	signedOut   = `{"state":"unauthenticated"}`
	noQuota     = `{"pools":[]}`
)

func codexQuota(used, credits string) string {
	return `{"pools":[{"poolId":"codex","state":"available","meters":[{"meterId":"primary","usedPercent":` + used +
		`,"label":"5-hour limit","resetsAt":"2026-01-01T05:00:00Z"}]}` + credits + `]}`
}

func claudeQuota(used, extra string) string {
	return `{"pools":[{"poolId":"plan","label":"Plan usage","state":"available","meters":[{"meterId":"five_hour","label":"5-hour limit","usedPercent":` +
		used + `}]}` + extra + `]}`
}

const (
	noCredits    = `,{"poolId":"credits","state":"exhausted","meters":[{"meterId":"balance","remaining":0}]}`
	someCredits  = `,{"poolId":"credits","state":"available","meters":[{"meterId":"balance","remaining":5}]}`
	vagueCredits = `,{"poolId":"credits","meters":[]}`
	extraOff     = `,{"poolId":"extra_usage","state":"unavailable","meters":[]}`
	extraOn      = `,{"poolId":"extra_usage","state":"available","meters":[]}`
	extraSpent   = `,{"poolId":"extra_usage","state":"exhausted","meters":[]}`
)

// billed starts a signed-in session with an agent that gives these reports.
func billed(t *testing.T, policy Policy, status, quota string) (*Client, *recorder, string) {
	t.Helper()
	state := t.TempDir()
	for name, text := range map[string]string{"signed-in": "", "status.json": status, "quota.json": quota} {
		if text == "" && name != "signed-in" {
			continue
		}
		if err := os.WriteFile(filepath.Join(state, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config(state)
	cfg.Policy = policy
	r := newRecorder()
	c, err := Start(t.Context(), cfg, t.TempDir(), r.sink)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	if _, err := c.NewSession(t.Context()); err != nil {
		t.Fatal(err)
	}
	return c, r, state
}

func TestPromptNeedsAProvenSubscription(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		policy        Policy
		status, quota string
		want          error
		reason        string
	}{
		"codex plan, no credits":      {CodexSubscription, codexPlan, codexQuota("12", noCredits), nil, ""},
		"codex at the allowance":      {CodexSubscription, codexPlan, codexQuota("50", noCredits), nil, ""},
		"codex over the allowance":    {CodexSubscription, codexPlan, codexQuota("50.1", noCredits), ErrBilling, "50.1%"},
		"codex has credits":           {CodexSubscription, codexPlan, codexQuota("12", someCredits), ErrBilling, "credits"},
		"codex credits not stated":    {CodexSubscription, codexPlan, codexQuota("12", vagueCredits), ErrBilling, "credits"},
		"codex credits missing":       {CodexSubscription, codexPlan, codexQuota("12", ""), ErrBilling, "credits"},
		"codex usage missing":         {CodexSubscription, codexPlan, codexQuota("null", noCredits), ErrBilling, "usage"},
		"codex no quota":              {CodexSubscription, codexPlan, noQuota, ErrBilling, ""},
		"codex API key":               {CodexSubscription, codexKey, codexQuota("12", noCredits), ErrBilling, "OpenAI API key"},
		"codex quota not supported":   {CodexSubscription, codexPlan, "", ErrBilling, ""},
		"claude plan, extra off":      {ClaudeSubscription, claudePlan, claudeQuota("12", extraOff), nil, ""},
		"claude over the allowance":   {ClaudeSubscription, claudePlan, claudeQuota("51", extraOff), ErrBilling, "51%"},
		"claude extra usage on":       {ClaudeSubscription, claudePlan, claudeQuota("12", extraOn), ErrBilling, "extra usage"},
		"claude extra usage used up":  {ClaudeSubscription, claudePlan, claudeQuota("12", extraSpent), ErrBilling, "extra usage"},
		"claude extra usage unknown":  {ClaudeSubscription, claudePlan, claudeQuota("12", ""), ErrBilling, "extra usage"},
		"claude key helper":           {ClaudeSubscription, claudeKey, claudeQuota("12", extraOff), ErrBilling, "Anthropic API key"},
		"claude token without a plan": {ClaudeSubscription, claudeToken, claudeQuota("12", extraOff), ErrBilling, "Claude subscription"},
		"codex account under claude":  {ClaudeSubscription, codexPlan, claudeQuota("12", extraOff), ErrBilling, "ChatGPT"},
		"unknown state":               {ClaudeSubscription, `{"state":"unknown"}`, claudeQuota("12", extraOff), ErrBilling, ""},
		"signed out":                  {ClaudeSubscription, signedOut, noQuota, ErrAuthRequired, ""},
		"unknown policy":              {"other", codexPlan, codexQuota("12", noCredits), ErrBilling, "policy"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, r, state := billed(t, tt.policy, tt.status, tt.quota)
			_, err := c.Prompt(t.Context(), "hello")
			if !errors.Is(err, tt.want) || tt.want == nil && err != nil || err != nil && !strings.Contains(err.Error(), tt.reason) {
				t.Errorf("Prompt error = %v, want %v with %q", err, tt.want, tt.reason)
			}
			b, readErr := os.ReadFile(filepath.Join(state, "sessions", "fake-session-1.json"))
			if readErr != nil {
				t.Fatal(readErr)
			}
			if sent := string(b) != "[]"; sent != (tt.want == nil) {
				t.Errorf("the agent received a prompt: %v", sent)
			}
			if tt.want == nil {
				if got := r.wait(t, BillingChecked).Text; !strings.Contains(got, "off") || !strings.Contains(got, "%") || strings.Contains(got, "@") {
					t.Errorf("billing record = %q", got)
				}
			}
		})
	}
}

func TestBillingIsCheckedBeforeEveryPrompt(t *testing.T) {
	t.Parallel()
	c, _, state := billed(t, CodexSubscription, codexPlan, codexQuota("12", noCredits))
	if _, err := c.Prompt(t.Context(), "one"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "quota.json"), []byte(codexQuota("12", someCredits)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Prompt(t.Context(), "two"); !errors.Is(err, ErrBilling) {
		t.Errorf("after credits appeared = %v, want ErrBilling", err)
	}
}

func TestRealAgentNeedsAPolicy(t *testing.T) {
	t.Parallel()
	cfg := config(t.TempDir())
	cfg.Kind = Real
	if c, err := Start(t.Context(), cfg, t.TempDir(), func(Event) {}); err == nil {
		c.Close()
		t.Error("a real agent started without a billing policy")
	}
}

func TestSessionOptionsAreConfirmed(t *testing.T) {
	t.Parallel()
	for value, ok := range map[string]bool{"default": true, "refused": false, "ignored": false} {
		cfg := config(t.TempDir())
		cfg.SessionOptions = map[string]string{"mode": value}
		c, err := Start(t.Context(), cfg, t.TempDir(), func(Event) {})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		if err := c.SignIn(t.Context()); err != nil {
			t.Fatal(err)
		}
		id, err := c.NewSession(t.Context())
		if (err == nil) != ok {
			t.Errorf("mode %q: NewSession error = %v", value, err)
		}
		if !ok {
			if _, err := c.Prompt(t.Context(), "x"); err == nil {
				t.Errorf("mode %q: a prompt was accepted", value)
			}
			continue
		}
		if err := c.ResumeSession(t.Context(), id); err != nil {
			t.Errorf("mode %q: resume = %v", value, err)
		}
	}
}

func TestSignInByCommandAndSignOut(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	cfg := config(state)
	cfg.SignInCommand = []string{"/usr/bin/touch", filepath.Join(state, "signed-in")}
	c, err := Start(t.Context(), cfg, t.TempDir(), func(Event) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	if err := c.SignIn(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.Status(t.Context()); got.State != "authenticated" {
		t.Errorf("after sign-in = %+v", got)
	}
	if err := c.SignOut(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.Status(t.Context()); got.State != "unauthenticated" {
		t.Errorf("after sign-out = %+v", got)
	}
	c.cfg.SignInCommand = []string{"/usr/bin/false"}
	if err := c.SignIn(t.Context()); err == nil {
		t.Error("a failed sign-in command was accepted")
	}
	c.cfg.SignInCommand = []string{"/bin/sleep", "30"}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	begin := time.Now()
	if err := c.SignIn(ctx); err == nil || time.Since(begin) > 5*time.Second {
		t.Errorf("an abandoned sign-in = %v after %v", err, time.Since(begin))
	}
}

// The adapters give choices as titled constants, and lists for multiple choice.
func TestQuestionFormsOfTheRealAdapters(t *testing.T) {
	t.Parallel()
	c, r := session(t)
	done := prompt(c, "fake:choices")
	q := r.wait(t, Question).Request
	got := map[string]Field{}
	for _, f := range q.Fields {
		got[f.Name] = f
	}
	if f := got["question_0"]; f.Title != "Approach" || strings.Join(f.Choices, "|") != "Small|Large" {
		t.Errorf("single choice = %+v", f)
	}
	if f := got["question_1"]; strings.Join(f.Choices, "|") != "Docs|Tests" {
		t.Errorf("multiple choice = %+v", f)
	}
	if err := c.Answer(q.ID, Answer{Action: "accept", Content: map[string]string{"question_0": "Other", "question_1": "Docs"}}); err == nil {
		t.Error("an answer that was not offered was accepted")
	}
	if err := c.Answer(q.ID, Answer{Action: "accept", Content: map[string]string{"question_0": "Small", "question_1": "Docs"}}); err != nil {
		t.Fatal(err)
	}
	result(t, done)
	if got := r.text(); got != `Answer: {"question_0":"Small","question_1":["Docs"]}` {
		t.Errorf("text = %q", got)
	}
}

func TestProviderConfigs(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	runtimes, profiles := filepath.Join(root, "runtimes"), filepath.Join(root, "profiles")
	if _, err := Codex("/node", runtimes, profiles); err == nil {
		t.Error("a missing Codex adapter was accepted")
	}
	for _, name := range []string{"codex/node_modules/@agentclientprotocol/codex-acp", "claude/node_modules/@agentclientprotocol/claude-agent-acp"} {
		dir := filepath.Join(runtimes, name, "dist")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "index.js"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	codex, err := Codex("/node", runtimes, profiles)
	if err != nil {
		t.Fatal(err)
	}
	claude, err := Claude("/node", runtimes, profiles)
	if err != nil {
		t.Fatal(err)
	}
	if codex.Kind != Real || codex.Policy != CodexSubscription || codex.SignInMethod != "chat-gpt" ||
		codex.SessionOptions["mode"] != "read-only" || codex.ExtraEnv["CODEX_HOME"] != filepath.Join(profiles, "codex") {
		t.Errorf("codex = %+v", codex)
	}
	if claude.SessionMeta == nil {
		t.Error("claude would load repository settings")
	}
	if claude.Kind != Real || claude.Policy != ClaudeSubscription || !strings.HasSuffix(strings.Join(claude.SignInCommand, " "), "--cli auth login --claudeai") ||
		claude.SessionOptions["mode"] != "default" || claude.ExtraEnv["CLAUDE_CONFIG_DIR"] != filepath.Join(profiles, "claude") {
		t.Errorf("claude = %+v", claude)
	}
	for file, want := range map[string]string{"codex/config.toml": `forced_login_method = "chatgpt"`, "claude/settings.json": `"forceLoginMethod": "claudeai"`} {
		b, err := os.ReadFile(filepath.Join(profiles, file))
		if err != nil || !strings.Contains(string(b), want) {
			t.Errorf("%s = %s, %v", file, b, err)
		}
		info, err := os.Stat(filepath.Dir(filepath.Join(profiles, file)))
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("profile folder for %s: %v, %v", file, info, err)
		}
	}
}

// codex-acp answers "unknown" until its account read ends.
func TestStatusWaitsForASlowAccountRead(t *testing.T) {
	t.Parallel()
	c, _, state := billed(t, CodexSubscription, codexPlan, codexQuota("12", noCredits))
	if err := os.WriteFile(filepath.Join(state, "slow-status"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Status(t.Context()); err != nil || got.State != "authenticated" {
		t.Errorf("Status = %+v, %v", got, err)
	}
	if _, err := c.Prompt(t.Context(), "x"); err != nil {
		t.Errorf("Prompt = %v", err)
	}
}

// Settings in a repository could redirect Claude or run commands, so every
// session, new or resumed, must say that only the profile's settings apply.
func TestSessionsLeaveOutRepositorySettings(t *testing.T) {
	t.Parallel()
	state := t.TempDir()
	cfg := config(state)
	cfg.SessionMeta = claudeSessionMeta
	c, err := Start(t.Context(), cfg, t.TempDir(), func(Event) {})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	if err := c.SignIn(t.Context()); err != nil {
		t.Fatal(err)
	}
	id, err := c.NewSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ResumeSession(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"new.json", "resume.json"} {
		b, err := os.ReadFile(filepath.Join(state, name))
		if err != nil || !strings.Contains(string(b), `"_meta":{"claudeCode":{"options":{"settingSources":["user"]}}}`) {
			t.Errorf("%s = %s, %v", name, b, err)
		}
	}
}

// Both adapters can miss one usage report, and notice a sign-out only after it.
func TestMissingReportsAreAskedForAgain(t *testing.T) {
	t.Parallel()
	for file, want := range map[string]error{"late-quota": nil, "stale-status": ErrAuthRequired} {
		quota := claudeQuota("12", extraOff)
		if want != nil {
			quota = noQuota
		}
		c, _, state := billed(t, ClaudeSubscription, claudePlan, quota)
		if err := os.WriteFile(filepath.Join(state, file), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Prompt(t.Context(), "x"); !errors.Is(err, want) {
			t.Errorf("%s: Prompt = %v, want %v", file, err, want)
		}
	}
}
