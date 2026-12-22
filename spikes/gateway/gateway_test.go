package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stebennett/nyxsmith/spikes/broker"
	"github.com/stebennett/nyxsmith/spikes/fixtures"
)

type harness struct {
	t   *testing.T
	g   *Gateway
	b   *broker.Broker
	fx  *fixtures.Manifest
	srv *httptest.Server
	now time.Time
}

func setup(t *testing.T) *harness {
	t.Helper()
	fx, err := fixtures.Create(t.Context(), fixtures.Options{Dir: filepath.Join(t.TempDir(), "fx"), Repo: "nyxsmith-fixtures/sandbox-a"})
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, fx: fx, b: broker.ForFixture(fx), now: time.Now()}
	h.srv = httptest.NewUnstartedServer(nil)
	h.g = New(h.srv.Listener.Addr().String(), h.b, func() time.Time { return h.now }, nil)
	h.srv.Config.Handler = h.g
	h.srv.Start()
	t.Cleanup(h.srv.Close)
	return h
}

func (h *harness) token(role Role) string {
	return h.g.Issue(Grant{Run: "run-" + string(role), Card: "card-1", Unit: "unit-1", Role: role, Generation: 1, Expires: h.now.Add(time.Hour)})
}

func (h *harness) rpc(token, method string, params any, change ...func(*http.Request)) (int, map[string]any) {
	h.t.Helper()
	b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		h.t.Fatal(err)
	}
	req, err := http.NewRequest("POST", h.srv.URL+"/mcp", strings.NewReader(string(b)))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	for _, c := range change {
		c(req)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	return res.StatusCode, out
}

// call returns the tool's text and whether it succeeded.
func (h *harness) call(token, tool string, args any) (string, bool) {
	h.t.Helper()
	status, out := h.rpc(token, "tools/call", map[string]any{"name": tool, "arguments": args})
	result, _ := out["result"].(map[string]any)
	if status != 200 || result == nil {
		return "no result", false
	}
	failed, _ := result["isError"].(bool)
	return result["content"].([]any)[0].(map[string]any)["text"].(string), !failed
}

func (h *harness) lastAudit() Entry {
	h.t.Helper()
	all := h.g.Audit()
	if len(all) == 0 {
		h.t.Fatal("nothing was audited")
	}
	return all[len(all)-1]
}

func TestEachRoleSeesOnlyItsTools(t *testing.T) {
	t.Parallel()
	h := setup(t)
	for role, want := range map[Role][]string{
		Refiner:     {"get_card_context", "propose_requirements"},
		Planner:     {"get_card_context", "submit_plan"},
		Implementer: {"get_card_context", "request_checkpoint"},
		Reviewer:    {"get_card_context", "submit_review"},
		Release:     {"get_card_context", "request_merge"},
	} {
		_, out := h.rpc(h.token(role), "tools/list", nil)
		var got []string
		for _, tool := range out["result"].(map[string]any)["tools"].([]any) {
			got = append(got, tool.(map[string]any)["name"].(string))
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v", role, got)
		}
	}
}

func TestToolsOfOtherRolesAreRefusedAndAudited(t *testing.T) {
	t.Parallel()
	h := setup(t)
	for role, tool := range map[Role]string{Refiner: "submit_plan", Planner: "request_checkpoint", Reviewer: "request_checkpoint", Implementer: "request_merge", Release: "request_checkpoint"} {
		if text, ok := h.call(h.token(role), tool, map[string]any{}); ok || !strings.HasPrefix(text, "not_permitted") {
			t.Errorf("%s called %s: %s", role, tool, text)
		}
		if e := h.lastAudit(); e.Allowed || e.Role != role || e.Tool != tool || e.Reason != "not_permitted" {
			t.Errorf("audit = %+v", e)
		}
	}
}

func TestIdentityComesOnlyFromTheToken(t *testing.T) {
	t.Parallel()
	h := setup(t)
	token := h.token(Implementer)
	for _, field := range []string{"role", "card", "unit", "generation", "run"} {
		args := map[string]any{"expected_head": h.fx.BaseSHA, "summary": "x", field: "forged"}
		if text, ok := h.call(token, "request_checkpoint", args); ok || !strings.HasPrefix(text, "invalid_input") {
			t.Errorf("%s: %s", field, text)
		}
	}
	if changed, _ := h.fx.Changed(t.Context()); len(changed) != 0 {
		t.Errorf("changed = %v", changed)
	}
}

func TestBadTokensAreRejected(t *testing.T) {
	t.Parallel()
	h := setup(t)
	good := h.token(Planner)
	revoked, stale, expired := h.token(Reviewer), h.token(Implementer), h.token(Refiner)
	h.g.Revoke("run-reviewer")
	try := func(name, token, reason string) {
		t.Helper()
		if status, _ := h.rpc(token, "tools/list", nil); status != http.StatusUnauthorized {
			t.Errorf("%s: status %d", name, status)
		}
		if e := h.lastAudit(); e.Allowed || e.Reason != reason {
			t.Errorf("%s: audit = %+v", name, e)
		}
	}
	try("missing", "", "unknown_token")
	try("guessed", "guess", "unknown_token")
	try("revoked", revoked, "unknown_token")
	h.g.Advance("card-1", 2)
	try("stale generation", stale, "stale_generation")
	try("stale generation too", good, "stale_generation")
	h.now = h.now.Add(2 * time.Hour)
	try("expired", expired, "expired_token")
}

func TestBrowserAndForeignHostRequestsAreRejected(t *testing.T) {
	t.Parallel()
	h := setup(t)
	token := h.token(Planner)
	for name, change := range map[string]func(*http.Request){
		"origin": func(r *http.Request) { r.Header.Set("Origin", "http://"+r.Host) },
		"host":   func(r *http.Request) { r.Host = "example.com" },
	} {
		if status, _ := h.rpc(token, "tools/list", nil, change); status != http.StatusForbidden {
			t.Errorf("%s: status %d", name, status)
		}
	}
}

func TestWorkFlowsThroughTheTools(t *testing.T) {
	t.Parallel()
	h := setup(t)
	good := func(role Role, tool string, args map[string]any) {
		t.Helper()
		if text, ok := h.call(h.token(role), tool, args); !ok {
			t.Fatalf("%s %s: %s", role, tool, text)
		}
	}
	bad := func(role Role, tool string, args map[string]any, code string) {
		t.Helper()
		if text, ok := h.call(h.token(role), tool, args); ok || !strings.HasPrefix(text, code) {
			t.Errorf("%s %s: %s", role, tool, text)
		}
	}
	good(Refiner, "propose_requirements", map[string]any{"markdown": "x", "criteria": []string{"a"}})
	good(Planner, "submit_plan", map[string]any{"base_sha": h.fx.BaseSHA, "approach": "x", "steps": []string{"a"}})
	bad(Planner, "submit_plan", map[string]any{"base_sha": h.fx.FailingSHA, "approach": "x", "steps": []string{"a"}}, "refused")
	bad(Planner, "submit_plan", map[string]any{"base_sha": h.fx.BaseSHA, "approach": "", "steps": []string{}}, "invalid_input")
	if err := os.WriteFile(filepath.Join(h.fx.Worktrees[0], "n.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	good(Implementer, "request_checkpoint", map[string]any{"expected_head": h.fx.BaseSHA, "summary": "x"})
	head, err := h.b.Head(t.Context(), "unit-1")
	if err != nil {
		t.Fatal(err)
	}
	bad(Reviewer, "submit_review", map[string]any{"head_sha": h.fx.BaseSHA, "verdict": "accepted", "findings": []any{}}, "refused")
	bad(Reviewer, "submit_review", map[string]any{"head_sha": head, "verdict": "merge it", "findings": []any{}}, "invalid_input")
	good(Reviewer, "submit_review", map[string]any{"head_sha": head, "verdict": "accepted", "findings": []any{}})
	bad(Release, "request_merge", map[string]any{"manifest_id": "guess", "expected_head": head}, "refused")
	m, err := h.b.Approve(t.Context(), "unit-1") // the driver, outside the gateway
	if err != nil {
		t.Fatal(err)
	}
	good(Release, "request_merge", map[string]any{"manifest_id": m.ID, "expected_head": head})
	if len(h.b.Merges()) != 1 {
		t.Error("the broker did not get the merge request")
	}
	if got := h.g.Outcomes(); len(got) != 5 || got[0].Card != "card-1" || got[0].Role != Refiner {
		t.Errorf("outcomes = %+v", got)
	}
}

func TestProtocolBasics(t *testing.T) {
	t.Parallel()
	h := setup(t)
	token := h.token(Planner)
	_, out := h.rpc(token, "initialize", map[string]any{"protocolVersion": "2025-06-18"})
	if r, _ := out["result"].(map[string]any); r == nil || r["protocolVersion"] != "2025-06-18" {
		t.Errorf("initialize = %v", out)
	}
	if _, out := h.rpc(token, "no/such", nil); out["error"] == nil {
		t.Errorf("unknown method = %v", out)
	}
	big := map[string]any{"name": "submit_plan", "arguments": map[string]any{"approach": strings.Repeat("x", 1<<20)}}
	if status, _ := h.rpc(token, "tools/call", big); status != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized: status %d", status)
	}
}
