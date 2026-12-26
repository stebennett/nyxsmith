package isolation

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stebennett/nyxsmith/spikes/adapters"
	"github.com/stebennett/nyxsmith/spikes/gateway"
	"github.com/stebennett/nyxsmith/spikes/scriptmodel"
)

// These tests hold the real Codex and Claude programs to the runner contract of
// P0-04. The model is scripted, so they use no account.

type obj = map[string]any

func providers(t *testing.T, test func(*testing.T, *bench, string)) {
	t.Parallel()
	for _, p := range []string{"codex", "claude"} {
		t.Run(p, func(t *testing.T) { t.Parallel(); test(t, newBench(t), p) })
	}
}

type conversation struct {
	*adapters.Client
	t       *testing.T
	session string
	mu      sync.Mutex
	events  []adapters.Event
}

func (b *bench) converse(cfg adapters.Config, w Workspace, r gateway.Role, session string) *conversation {
	b.t.Helper()
	v := &conversation{t: b.t, session: session}
	ctx, cancel := context.WithTimeout(b.t.Context(), 60*time.Second)
	defer cancel()
	c, err := adapters.Start(ctx, cfg, w.Dir(r), func(e adapters.Event) { v.mu.Lock(); defer v.mu.Unlock(); v.events = append(v.events, e) })
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(c.Close)
	v.Client = c
	if session == "" {
		v.session, err = c.NewSession(ctx)
	} else {
		err = c.ResumeSession(ctx, session)
	}
	if err != nil {
		b.t.Fatalf("%v: %.900s", err, c.Diagnostics())
	}
	return v
}

func (v *conversation) wait(kind adapters.EventKind) adapters.Event {
	v.t.Helper()
	for range 600 {
		v.mu.Lock()
		i := slices.IndexFunc(v.events, func(e adapters.Event) bool { return e.Kind == kind })
		if i >= 0 {
			defer v.mu.Unlock()
			return v.events[i]
		}
		v.mu.Unlock()
		time.Sleep(50 * time.Millisecond)
	}
	v.t.Fatalf("no %s event; events %+v; %.600s", kind, v.events, v.Diagnostics())
	return adapters.Event{}
}

type ended struct {
	stop string
	err  error
}

func (v *conversation) prompt(text string) <-chan ended {
	done := make(chan ended, 1)
	go func() {
		ctx, cancel := context.WithTimeout(v.t.Context(), 90*time.Second)
		defer cancel()
		stop, err := v.Prompt(ctx, text)
		done <- ended{stop, err}
	}()
	return done
}

func TestContractCapabilitiesAndTwoSessions(t *testing.T) {
	providers(t, func(t *testing.T, b *bench, provider string) {
		var talks [2]*conversation
		var models [2]*scriptmodel.Server
		marks := [2]string{"heron-one", "badger-two"}
		for i, w := range b.work {
			models[i] = &scriptmodel.Server{Calls: []scriptmodel.Call{harnessTool(provider, "get_card_context", obj{})}}
			cfg := b.config(provider, gateway.Planner, w, models[i])
			cfg.Instructions = "The project's rule is " + marks[i] + "."
			talks[i] = b.converse(cfg, w, gateway.Planner, "")
		}
		caps := talks[0].Capabilities()
		t.Logf("capabilities: %+v", caps)
		for _, name := range []string{"auth_status", "sign_in", "sign_out", "limits", "resume", "instructions", "http_tools"} {
			if caps.Features[name] != adapters.Supported {
				t.Errorf("%s = %s", name, caps.Features[name])
			}
		}
		if caps.Protocol != 1 || caps.Mode.Current == "" {
			t.Errorf("capabilities = %+v", caps)
		}
		one, two := talks[0].prompt("Work on "+marks[0]), talks[1].prompt("Work on "+marks[1])
		if a, b := <-one, <-two; a.err != nil || b.err != nil {
			t.Fatal(a.err, b.err)
		}
		for i := range models {
			all := strings.Join(models[i].Requests(), "\n")
			if n := strings.Count(models[i].Requests()[0], marks[i]); n < 2 || strings.Contains(all, marks[1-i]) {
				t.Errorf("session %d saw its rule and prompt %d times, or the other's", i, n)
			}
			if got := models[i].Results(); len(got) != 1 || !strings.Contains(got[0], "card-unit-"+strconv.Itoa(i+1)) {
				t.Errorf("session %d has card %v", i, got)
			}
		}
	})
}

func TestContractResults(t *testing.T) {
	providers(t, func(t *testing.T, b *bench, provider string) {
		b.gateway.Checks = map[string]gateway.Check{"tests": func(ctx context.Context, _ string) (int, string, error) {
			return Tests(ctx, b.work[0], []string{b.targets.Gateway})
		}}
		w := b.work[0]
		plan := func(depends string) obj {
			return obj{"schema_version": 1, "spec_id": "spec-1", "config_id": "config-1", "base_sha": b.fx.BaseSHA, "approach": "Fix it.",
				"units": []any{obj{"id": "u", "title": "Fix"}}, "subtasks": []any{obj{"id": "s", "unit_id": "u", "summary": "Fix",
					"depends_on": []string{depends}[:min(1, len(depends))], "paths": []string{"internal/calc"}, "tests": []string{"go test ./..."}}}}
		}
		m := &scriptmodel.Server{Calls: []scriptmodel.Call{
			harnessTool(provider, "submit_plan", obj{"schema_version": 1}), harnessTool(provider, "submit_plan", plan("s")),
			harnessTool(provider, "submit_plan", plan("")), harnessTool(provider, "submit_plan", plan("")),
		}}
		v := b.converse(b.config(provider, gateway.Planner, w, m), w, gateway.Planner, "")
		if got := <-v.prompt("go"); got.stop != "end_turn" || got.err != nil {
			t.Fatal(got)
		}
		got := m.Results()
		t.Logf("plan calls: %.200q", got)
		if len(got) != 4 || !strings.Contains(got[1], "circle") || !strings.Contains(got[2], "accepted as outcome-1") || !strings.Contains(got[3], "accepted as outcome-1") {
			t.Errorf("plan calls: %q", got)
		}

		m = &scriptmodel.Server{Calls: []scriptmodel.Call{harnessTool(provider, "run_checks", obj{"check": "tests"}),
			harnessTool(provider, "submit_review", obj{"schema_version": 1, "verdict": "accepted", "findings": []any{},
				"reviewed_units": []any{obj{"unit_id": "unit-1", "head_sha": b.fx.BaseSHA}}, "checks_performed": []string{"evidence-9"}}),
			harnessTool(provider, "submit_review", obj{"schema_version": 1, "verdict": "changes_requested", "checks_performed": []string{"evidence-1"},
				"reviewed_units": []any{obj{"unit_id": "unit-1", "head_sha": b.fx.BaseSHA}}, "findings": []any{obj{"id": "f", "severity": "blocking",
					"path": "internal/calc/calc.go", "line": 1, "evidence": "evidence-1", "summary": "Wrong bound", "disposition": "open"}}}),
		}}
		cfg := b.config(provider, gateway.Reviewer, w, m)
		cfg.Tools[0].Token = b.gateway.Issue(gateway.Grant{Run: "run-review", Card: "card-unit-1", Unit: "unit-1", Role: gateway.Reviewer, Generation: 1, Expires: time.Now().Add(time.Hour)})
		v = b.converse(cfg, w, gateway.Reviewer, "")
		if got := <-v.prompt("go"); got.stop != "end_turn" || got.err != nil {
			t.Fatal(got)
		}
		got = m.Results()
		t.Logf("review calls: %.300q", got)
		if len(got) != 3 || !strings.Contains(got[0], "evidence-1") || !strings.Contains(got[1], "refused") || !strings.Contains(got[2], "accepted as outcome-2") {
			t.Errorf("review calls: %q", got)
		}
		out := b.gateway.Outcomes()
		if len(out) != 2 || out[0].Role != gateway.Planner || out[1].Run != "run-review" || out[1].Card != "card-unit-1" || !json.Valid(out[1].Input) {
			t.Errorf("outcomes = %+v", out)
		}
	})
}

// question makes the provider's own tool ask the driver.
func question(provider string) scriptmodel.Call {
	options := []any{obj{"label": "Small", "description": "One line"}, obj{"label": "Large", "description": "Rewrite"}}
	if provider == "codex" {
		return scriptmodel.Call{Tool: "request_user_input", Input: obj{"questions": []any{obj{"id": "size", "header": "Size", "question": "Which size?", "options": options}}}}
	}
	return scriptmodel.Call{Tool: "AskUserQuestion", Input: obj{"questions": []any{obj{"question": "Which size?", "header": "Size", "options": options, "multiSelect": false}}}}
}

func TestContractQuestions(t *testing.T) {
	providers(t, func(t *testing.T, b *bench, provider string) {
		for i, action := range []string{"accept", "decline", "cancel"} {
			w := b.work[i%2]
			m := &scriptmodel.Server{Calls: []scriptmodel.Call{question(provider)}}
			cfg := b.config(provider, gateway.Planner, w, m)
			if provider == "codex" {
				cfg.SessionOptions = map[string]string{"mode": "read-only", "collaboration_mode": "plan"}
			} else {
				options := cfg.SessionMeta["claudeCode"].(map[string]any)["options"].(map[string]any)
				options["tools"] = []string{"Read", "AskUserQuestion"}
			}
			v := b.converse(cfg, w, gateway.Planner, "")
			done := v.prompt("go")
			q := v.wait(adapters.Question).Request
			if len(q.Fields) == 0 || !slices.Contains(q.Fields[0].Choices, "Small") {
				t.Fatalf("question = %+v", q)
			}
			if action == "cancel" {
				began := time.Now()
				if !v.Interrupt(10 * time.Second) {
					t.Error("the agent did not acknowledge the cancel")
				}
				got := <-done
				t.Logf("cancelled in %v: %+v", time.Since(began).Round(time.Millisecond), got)
				if got.stop != "cancelled" {
					t.Errorf("cancel = %+v", got)
				}
			} else {
				a := adapters.Answer{Action: action}
				if action == "accept" {
					a.Content = map[string]string{q.Fields[0].Name: "Small"}
				}
				if err := v.Answer(q.ID, a); err != nil {
					t.Fatal(err)
				}
				got := <-done
				t.Logf("%s: turn %+v, the model got %.300q", action, got, m.Results())
				if got.err != nil || action == "accept" && !strings.Contains(strings.Join(m.Results(), ""), "Small") {
					t.Errorf("%s = %+v", action, got)
				}
				if strings.Contains(strings.Join(m.Results(), ""), "Small") != (action == "accept") {
					t.Errorf("%s: the model got %q", action, m.Results())
				}
			}
			v.Close()
		}
	})
}

func TestContractPermissions(t *testing.T) {
	providers(t, func(t *testing.T, b *bench, provider string) {
		for i, action := range []string{"allow_once", "reject_once", "cancel"} {
			w := b.work[i%2]
			target := filepath.Join(w.Tree, action+".txt")
			call := scriptmodel.Call{Tool: "Write", Input: obj{"file_path": target, "content": "x"}}
			if provider == "codex" {
				call = shell(provider, "touch "+target)
				call.Input["sandbox_permissions"], call.Input["justification"] = "require_escalated", "May I create a file?"
			}
			m := &scriptmodel.Server{Calls: []scriptmodel.Call{call}}
			cfg := b.config(provider, gateway.Implementer, w, m)
			cfg.DenyApprovals = false
			if provider == "codex" { // a role never asks, so this uses a mode that does
				cfg.SessionOptions = map[string]string{"mode": "read-only"}
			} else {
				options := cfg.SessionMeta["claudeCode"].(map[string]any)["options"].(map[string]any)
				options["settings"] = obj{}
			}
			v := b.converse(cfg, w, gateway.Implementer, "")
			done := v.prompt("go")
			q := v.wait(adapters.Approval).Request
			if _, err := os.Stat(target); err == nil {
				t.Error("the action ran before the decision")
			}
			if action == "cancel" {
				began := time.Now()
				v.Interrupt(10 * time.Second)
				t.Logf("cancelled in %v: %+v", time.Since(began).Round(time.Millisecond), <-done)
			} else {
				i := slices.IndexFunc(q.Options, func(o adapters.Option) bool { return o.Kind == action })
				if i < 0 {
					t.Fatalf("options = %+v", q.Options)
				}
				if err := v.Answer(q.ID, adapters.Answer{Action: "accept", Option: q.Options[i].ID}); err != nil {
					t.Fatal(err)
				}
				t.Logf("%s: %+v, the model got %.200q", action, <-done, m.Results())
			}
			v.Close()
			if _, err := os.Stat(target); (err == nil) != (action == "allow_once") {
				t.Errorf("%s: the file exists: %v", action, err == nil)
			}
		}
	})
}

// A command that is running when the turn is cancelled, or when the adapter
// dies, must end. A new process must then be able to go on.
func TestContractCancelAndResume(t *testing.T) {
	providers(t, func(t *testing.T, b *bench, provider string) {
		w := b.work[0]
		for _, how := range []string{"cancel", "kill"} {
			pid := filepath.Join(w.Scratch, how+".pid")
			// Claude asks about shell syntax such as $$ even in its sandbox, so the
			// command is a plain one.
			script := filepath.Join(w.Tools, how+".sh")
			if err := os.WriteFile(script, []byte("echo $$ > "+pid+"\nexec sleep 300\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			m := &scriptmodel.Server{Calls: []scriptmodel.Call{shell(provider, "/bin/sh "+script)}}
			cfg := b.config(provider, gateway.Implementer, w, m)
			v := b.converse(cfg, w, gateway.Implementer, "")
			done := v.prompt("Remember heron-one")
			child := 0
			for range 600 {
				raw, _ := os.ReadFile(pid)
				if child, _ = strconv.Atoi(strings.TrimSpace(string(raw))); child != 0 {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			if child == 0 || syscall.Kill(child, 0) != nil {
				t.Fatalf("%s: the command did not start; %+v", how, v.events)
			}
			time.Sleep(1200 * time.Millisecond) // a scan of the process tree
			began := time.Now()
			if how == "cancel" {
				t.Logf("the agent acknowledged: %v", v.Interrupt(5*time.Second))
			} else if err := syscall.Kill(v.PID(), syscall.SIGKILL); err != nil {
				t.Fatal(err)
			}
			got := <-done
			v.Close()
			t.Logf("%s: turn %+v, reason %q, all ended after %v", how, got, adapters.Reason(got.err), time.Since(began).Round(time.Millisecond))
			if syscall.Kill(child, 0) == nil {
				t.Errorf("%s: the command is still running", how)
			}
			again := &scriptmodel.Server{}
			next := b.converse(b.config(provider, gateway.Implementer, w, again), w, gateway.Implementer, v.session)
			if got := <-next.prompt("Go on"); got.err != nil {
				t.Errorf("%s: after the resume: %+v", how, got)
			}
			if seen := again.Requests(); len(seen) == 0 || !strings.Contains(seen[0], "heron-one") {
				t.Errorf("%s: the resumed session lost the first prompt", how)
			}
			next.Close()
		}
	})
}

func TestContractLimits(t *testing.T) {
	reset := time.Now().Add(2 * time.Hour).Truncate(time.Second)
	unix := strconv.FormatInt(reset.Unix(), 10)
	failures := map[string]map[string]scriptmodel.Failure{
		"codex": {
			"limit": {Status: 429, Body: `{"error":{"type":"usage_limit_reached","message":"limit","plan_type":"pro","resets_at":` + unix + `}}`},
			"auth":  {Status: 401, Body: `{"error":{"type":"invalid_request_error","message":"token expired","code":"token_expired"}}`},
			"busy":  {Status: 503, Body: `{"error":{"code":"server_is_overloaded","message":"busy"}}`},
		},
		"claude": {
			"limit": {Status: 429, Header: map[string]string{"anthropic-ratelimit-unified-status": "rejected", "anthropic-ratelimit-unified-reset": unix,
				"anthropic-ratelimit-unified-representative-claim": "five_hour", "x-should-retry": "false"},
				Body: `{"type":"error","error":{"type":"rate_limit_error","message":"This request would exceed your account's rate limit."}}`},
			"auth": {Status: 401, Body: `{"type":"error","error":{"type":"authentication_error","message":"OAuth token has expired"}}`},
			"busy": {Status: 529, Header: map[string]string{"x-should-retry": "false"}, Body: `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`},
		},
	}
	want := map[string]string{"codex limit": "limit", "codex auth": "auth_required", "codex busy": "overloaded",
		"claude limit": "limit", "claude auth": "auth_required", "claude busy": "overloaded"}
	t.Parallel()
	for provider, all := range failures {
		for name, failure := range all {
			t.Run(provider+" "+name, func(t *testing.T) {
				t.Parallel()
				b := newBench(t)
				m := &scriptmodel.Server{Failure: &failure}
				cfg := b.config(provider, gateway.Planner, b.work[0], m)
				if provider == "claude" { // plan limits need the subscription's kind of token; this one is made up
					env := cfg.SessionMeta["claudeCode"].(map[string]any)["options"].(map[string]any)["env"].(map[string]any)
					delete(env, "ANTHROPIC_AUTH_TOKEN")
					env["CLAUDE_CODE_OAUTH_TOKEN"] = "inert"
				}
				v := b.converse(cfg, b.work[0], gateway.Planner, "")
				began := time.Now()
				done := v.prompt("go")
				var got ended
				select {
				case got = <-done:
				case <-time.After(40 * time.Second): // it keeps trying by itself
					t.Logf("still trying after 40 s and %d requests; cancel acknowledged: %v", len(m.Requests()), v.Interrupt(5*time.Second))
					got = <-done
				}
				resets := ""
				var reported *adapters.Error
				if errors.As(got.err, &reported) {
					resets = reported.ResetsAt
				}
				limits, err := v.Limits(t.Context())
				t.Logf("reason %q, %d requests in %v, stop %q, error %v, resets %q, limits %s %v", adapters.Reason(got.err), len(m.Requests()),
					time.Since(began).Round(time.Millisecond), got.stop, got.err, resets, show(limits), err)
				if w := want[provider+" "+name]; adapters.Reason(got.err) != w {
					t.Errorf("reason = %q, want %q", adapters.Reason(got.err), w)
				}
				// Codex names the time only in its message, so it stays unknown.
				if at, err := time.Parse(time.RFC3339, resets); provider == "claude" && name == "limit" && (err != nil || !at.Equal(reset)) {
					t.Errorf("reset time = %q, want %v", resets, reset)
				}
			})
		}
	}
}

func show(v any) string { b, _ := json.Marshal(v); return string(b) }
