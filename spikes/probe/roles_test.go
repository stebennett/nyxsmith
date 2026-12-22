package probe

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stebennett/nyxsmith/spikes/adapters"
)

// startRole starts a fake run for a role and returns its limited configuration.
func (h *harness) startRole(role, unit string) (string, adapters.Config) {
	h.t.Helper()
	h.post("/api/v1/signin", obj{"runner": "fake"}, 200)
	id := h.post("/api/v1/runs", obj{"runner": "fake", "role": role, "unit": unit, "prompt": "x"}, 202)["run_id"].(string)
	h.until("ready")
	return id, <-h.used
}

func callTool(t *testing.T, server adapters.ToolServer, tool string, args obj) string {
	t.Helper()
	b, _ := json.Marshal(obj{"id": 1, "method": "tools/call", "params": obj{"name": tool, "arguments": args}})
	req, err := http.NewRequest("POST", server.URL, strings.NewReader(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+server.Token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res.Status + " " + string(out)
}

func TestRoleRunsAreLimitedAndGetTheirOwnToken(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	id, cfg := h.startRole("planner", "unit-2")
	if cfg.SessionMeta["role"] != "planner" || len(cfg.Tools) != 1 || cfg.Tools[0].URL != h.tools.URL() {
		t.Fatalf("configuration = %+v", cfg)
	}
	if got := callTool(t, cfg.Tools[0], "get_card_context", obj{}); !strings.Contains(got, "unit-2") || !strings.Contains(got, "planner") {
		t.Errorf("context = %s", got)
	}
	h.post("/api/v1/runs/"+id+"/close", obj{}, 200)
	if got := callTool(t, cfg.Tools[0], "get_card_context", obj{}); !strings.HasPrefix(got, "401") {
		t.Errorf("the token works after the run ended: %s", got)
	}
	h.cursor = h.events(h.cursor, state("closed"))[0].Seq
	h.post("/api/v1/runs/"+id+"/resume", obj{"prompt": "x"}, 202)
	if again := <-h.used; again.SessionMeta["role"] != "planner" || again.Tools[0].Token == cfg.Tools[0].Token {
		t.Errorf("the resumed run is not limited afresh: %+v", again)
	}
}

func TestRoleRunsAreRefusedWithoutLimits(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	h.post("/api/v1/runs", obj{"runner": "billed", "role": "planner", "unit": "unit-1", "prompt": "x"}, 409)
	h.post("/api/v1/runs", obj{"runner": "fake", "role": "admin", "unit": "unit-1", "prompt": "x"}, 422)
	h.post("/api/v1/runs", obj{"runner": "fake", "role": "planner", "unit": "unit-9", "prompt": "x"}, 422)
	if len(h.used) != 0 {
		t.Error("a refused run started")
	}
}

func TestOneWriterForEachUnit(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	h.startRole("implementer", "unit-1")
	h.post("/api/v1/runs", obj{"runner": "fake", "role": "implementer", "unit": "unit-1", "prompt": "x"}, 409)
	h.startRole("implementer", "unit-2")
	h.startRole("reviewer", "unit-1")
}

// An agent's token is worth nothing at the driver's page, and only the driver's
// approval there lets the release role ask for a merge.
func TestOnlyTheDriverApproves(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	id, cfg := h.startRole("release", "unit-1")
	tool := cfg.Tools[0]
	if err := os.WriteFile(filepath.Join(h.fx.Worktrees[0], "n.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	head, err := h.broker.Checkpoint(t.Context(), "unit-1", h.fx.BaseSHA, "x")
	if err != nil {
		t.Fatal(err)
	}
	gate := "/api/v1/runs/" + id + "/gate"
	for name, change := range map[string]func(*http.Request){
		"agent token": func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+tool.Token)
			r.Header.Set("X-CSRF-Token", tool.Token)
			r.Header.Del("Origin")
		},
		"wrong origin": func(r *http.Request) { r.Header.Set("Origin", "http://attacker.example") },
		"no origin":    func(r *http.Request) { r.Header.Del("Origin") },
		"wrong CSRF":   func(r *http.Request) { r.Header.Set("X-CSRF-Token", "guess") },
		"no CSRF":      func(r *http.Request) { r.Header.Del("X-CSRF-Token") },
	} {
		req := h.request(gate, obj{})
		change(req)
		if status, _ := h.do(req); status != 403 {
			t.Errorf("%s: status %d", name, status)
		}
	}
	bare := h.request(gate, obj{})
	bare.Header.Set("Authorization", "Bearer "+tool.Token)
	if res, err := (&http.Client{}).Do(bare); err != nil || res.StatusCode != 403 { // no driver cookie
		t.Errorf("without the cookie: %v %v", res, err)
	}
	merge := obj{"manifest_id": "manifest-guess", "expected_head": head}
	if got := callTool(t, tool, "request_merge", merge); !strings.Contains(got, "refused") || len(h.broker.Merges()) != 0 {
		t.Errorf("merge without approval: %s", got)
	}
	merge["manifest_id"] = h.post(gate, obj{}, 200)["manifest_id"]
	if got := callTool(t, tool, "request_merge", merge); !strings.Contains(got, "accepted") || len(h.broker.Merges()) != 1 {
		t.Errorf("merge after approval: %s", got)
	}
}
