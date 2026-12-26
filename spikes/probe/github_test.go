package probe

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stebennett/nyxsmith/spikes/ghcli"
)

// githubStub signs in when finish is sent a result.
type githubStub struct {
	state  ghcli.State
	finish chan error
}

func (g *githubStub) Status(context.Context) (ghcli.Status, error) {
	if g.state == "" {
		return ghcli.Status{}, errors.New("broken")
	}
	return ghcli.Status{State: g.state, Login: "octo"}, nil
}

func (g *githubStub) SignIn(ctx context.Context, show func(ghcli.Prompt)) error {
	show(ghcli.Prompt{Code: "ABCD-1234", URL: "https://github.com/login/device"})
	select {
	case err := <-g.finish:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *harness) github() map[string]any {
	h.t.Helper()
	req, err := http.NewRequest("GET", h.base+"/api/v1/github", nil)
	if err != nil {
		h.t.Fatal(err)
	}
	_, out := h.do(req)
	return out
}

func (h *harness) githubUntil(what string, ok func(map[string]any) bool) map[string]any {
	h.t.Helper()
	for range 200 {
		if v := h.github(); ok(v) {
			return v
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatalf("never saw %s: %v", what, h.github())
	return nil
}

func TestGitHubSignInOnThePage(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0)
	stub := &githubStub{state: ghcli.SignedOut, finish: make(chan error)}
	h.probe.options.GitHub = stub
	h.open()
	if v := h.github(); v["state"] != "signed_out" || v["signing_in"] != false {
		t.Errorf("before: %v", v)
	}
	h.post("/api/v1/github/signin", map[string]any{}, http.StatusAccepted)
	v := h.githubUntil("the code", func(v map[string]any) bool { return v["prompt"] != nil })
	if p := v["prompt"].(map[string]any); p["code"] != "ABCD-1234" || p["url"] != "https://github.com/login/device" || v["signing_in"] != true {
		t.Errorf("waiting: %v", v)
	}
	h.post("/api/v1/github/signin", map[string]any{}, http.StatusConflict)
	stub.finish <- errors.New("the code expired")
	v = h.githubUntil("the failure", func(v map[string]any) bool { return v["signing_in"] == false })
	if !strings.Contains(v["error"].(string), "expired") || v["prompt"] != nil {
		t.Errorf("failed: %v", v)
	}
	h.post("/api/v1/github/signin", map[string]any{}, http.StatusAccepted)
	h.post("/api/v1/github/cancel", map[string]any{}, http.StatusAccepted)
	h.githubUntil("the cancel", func(v map[string]any) bool { return v["signing_in"] == false })
	h.post("/api/v1/github/signin", map[string]any{}, http.StatusAccepted)
	stub.finish <- nil
	if v = h.githubUntil("the end", func(v map[string]any) bool { return v["signing_in"] == false }); v["error"] != nil {
		t.Errorf("done: %v", v)
	}
	events, _ := h.probe.events.after(0)
	for _, e := range events {
		if strings.Contains(e.Payload.Text, "ABCD-1234") || strings.Contains(e.Payload.Text, "octo") {
			t.Errorf("the log shows %q", e.Payload.Text)
		}
	}
}

func TestGitHubIsBlockedWithoutProof(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0)
	h.open()
	if v := h.github(); v["state"] != "blocked" {
		t.Errorf("not set up: %v", v)
	}
	h.post("/api/v1/github/signin", map[string]any{}, http.StatusConflict)
	h.probe.options.GitHub = &githubStub{}
	if v := h.github(); v["state"] != "unreachable" {
		t.Errorf("no status: %v", v)
	}
	// A request that is not from the page starts nothing.
	req := h.request("/api/v1/github/signin", map[string]any{})
	req.Header.Set("X-CSRF-Token", "forged")
	if status, _ := h.do(req); status != http.StatusForbidden || h.github()["signing_in"] != false {
		t.Errorf("forged request: %d", status)
	}
}
