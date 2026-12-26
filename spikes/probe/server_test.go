package probe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stebennett/nyxsmith/spikes/adapters"
	"github.com/stebennett/nyxsmith/spikes/broker"
	"github.com/stebennett/nyxsmith/spikes/fakeagent"
	"github.com/stebennett/nyxsmith/spikes/fixtures"
	"github.com/stebennett/nyxsmith/spikes/gateway"
	"github.com/stebennett/nyxsmith/spikes/isolation"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "fake-agent" {
		if err := fakeagent.Run(os.Stdin, os.Stdout, os.Stderr, os.Args[2]); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type harness struct {
	t      *testing.T
	probe  *Server
	base   string
	host   string
	client *http.Client
	csrf   string
	fx     *fixtures.Manifest
	evid   string
	cursor int64
	agent  string // the fake agent's state folder
	tools  *gateway.Gateway
	broker *broker.Broker
	used   chan adapters.Config // the limited configuration of each role run
}

type view struct {
	Schema    int    `json:"schema_version"`
	RunID     string `json:"run_id"`
	AttemptID string `json:"attempt_id"`
	Seq       int64  `json:"sequence"`
	Type      string `json:"kind"`
	Timestamp time.Time
	Payload   `json:"payload"`
}

type Payload struct {
	Runner string
	Source string
	Role   string
	Unit   string
	Text   string
	Run    *struct {
		State    string
		Error    string
		Reason   string
		Resume   bool `json:"can_resume"`
		Result   *struct{ ID, Tool string }
		ResetsAt string `json:"resets_at"`
		Stop     string `json:"stop_reason"`
		Turns    int
		Request  *struct {
			ID     string
			Fields []struct{ Name string }
		}
	}
}

func newHarness(t *testing.T, maxEvents int) *harness {
	t.Helper()
	dir := t.TempDir()
	fx, err := fixtures.Create(t.Context(), fixtures.Options{Dir: filepath.Join(dir, "fx"), Repo: "nyxsmith-fixtures/sandbox-a"})
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, fx: fx, evid: filepath.Join(dir, "evidence"), agent: filepath.Join(dir, "agent")}
	if err := os.Mkdir(h.evid, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	h.host = ln.Addr().String()
	h.base = "http://" + h.host
	h.broker, h.used = broker.ForFixture(fx), make(chan adapters.Config, 20)
	toolServer := httptest.NewUnstartedServer(nil)
	h.tools = gateway.New(toolServer.Listener.Addr().String(), h.broker, time.Now, nil)
	toolServer.Config.Handler = h.tools
	toolServer.Start()
	t.Cleanup(toolServer.Close)
	work, err := isolation.Workspaces(fx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, w := range work {
			_ = os.RemoveAll(w.Scratch) // a leftover is harmless
		}
	})
	limit := func(cfg adapters.Config, r gateway.Role, _ isolation.Workspace) (adapters.Config, error) {
		cfg.SessionMeta = map[string]any{"role": string(r)}
		return cfg, nil
	}
	seen := func(cfg adapters.Config) { h.used <- cfg }
	h.probe, err = New(Options{Addr: h.host, StateDir: filepath.Join(dir, "state"), Gateway: h.tools, Broker: h.broker, Workspaces: work, onLaunch: seen, Fixture: fx, EvidenceDir: h.evid, MaxEvents: maxEvents, Runners: []Runner{
		{Config: adapters.Config{Name: "fake", Kind: adapters.Fake, SignInMethod: "fake-login",
			Command: []string{os.Args[0], "fake-agent", h.agent}}, Limit: limit},
		{Config: adapters.Config{Name: "billed", Kind: adapters.Fake, SignInMethod: "fake-login", Policy: adapters.CodexSubscription,
			Command: []string{os.Args[0], "fake-agent", h.agent}}},
		{Config: adapters.Config{Name: "codex", Kind: adapters.Real}, Blocked: "not set up"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	srv := &httptest.Server{Listener: ln, Config: &http.Server{Handler: h.probe}}
	srv.Start()
	t.Cleanup(func() { srv.CloseClientConnections(); h.probe.Close(); srv.Close() })
	jar, _ := cookiejar.New(nil)
	h.client = &http.Client{Jar: jar}
	return h
}

// open signs the test browser in to the probe and reads the CSRF token.
func (h *harness) open() *harness {
	h.t.Helper()
	res, err := h.client.Get(h.probe.StartURL())
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	m := regexp.MustCompile(`name="csrf-token" content="([^"]+)"`).FindSubmatch(b)
	if res.StatusCode != 200 || m == nil {
		h.t.Fatalf("page = %d %s", res.StatusCode, b)
	}
	if res.Request.URL.RawQuery != "" {
		h.t.Errorf("the start key stays in the address: %s", res.Request.URL)
	}
	h.csrf = string(m[1])
	return h
}

func (h *harness) request(path string, body any) *http.Request {
	h.t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		h.t.Fatal(err)
	}
	req, err := http.NewRequest("POST", h.base+path, bytes.NewReader(b))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Origin", h.base)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", h.csrf)
	return req
}

func (h *harness) do(req *http.Request) (int, map[string]any) {
	h.t.Helper()
	res, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func (h *harness) post(path string, body any, want int) map[string]any {
	h.t.Helper()
	status, out := h.do(h.request(path, body))
	if status != want {
		h.t.Fatalf("POST %s = %d %v, want %d", path, status, out, want)
	}
	return out
}

// events reads the stream after a cursor until stop returns true.
func (h *harness) events(after int64, stop func(view) bool) []view {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(h.t.Context(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", h.base+"/api/v1/events", nil)
	req.Header.Set("Last-Event-ID", strconv.FormatInt(after, 10))
	res, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		h.t.Fatalf("events = %d", res.StatusCode)
	}
	var out []view
	lines := bufio.NewScanner(res.Body)
	for lines.Scan() {
		data, ok := strings.CutPrefix(lines.Text(), "data: ")
		if !ok {
			continue
		}
		var v view
		if err := json.Unmarshal([]byte(data), &v); err != nil {
			h.t.Fatal(err)
		}
		out = append(out, v)
		if stop(v) {
			return out
		}
	}
	h.t.Fatalf("the stream ended early after %+v", out)
	return nil
}

func state(want string) func(view) bool {
	return func(v view) bool { return v.Run != nil && v.Run.State == want }
}

func (h *harness) until(want string) []view {
	h.t.Helper()
	got := h.events(h.cursor, state(want))
	h.cursor = got[len(got)-1].Seq
	return got
}

func text(events []view) string {
	var b strings.Builder
	for _, e := range events {
		if e.Type == "message" {
			b.WriteString(e.Text)
		}
	}
	return b.String()
}

type obj = map[string]any

// start signs in and starts a fake run.
func (h *harness) start(prompt string) string {
	h.t.Helper()
	h.post("/api/v1/signin", obj{"runner": "fake"}, 200)
	return h.post("/api/v1/runs", obj{"runner": "fake", "prompt": prompt}, 202)["run_id"].(string)
}

func TestListenOnlyOnLoopback(t *testing.T) {
	t.Parallel()
	for _, addr := range []string{"0.0.0.0:0", ":0", "[::]:0", "example.com:80", "localhost:0", "192.0.2.1:0"} {
		if ln, err := Listen(addr); err == nil {
			ln.Close()
			t.Errorf("Listen(%q) was allowed", addr)
		}
	}
}

func TestPageNeedsTheStartLink(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0)
	for _, path := range []string{"/", "/?key=wrong", "/api/v1/events", "/api/v1/runners"} {
		res, err := h.client.Get(h.base + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 403 || strings.Contains(string(b), "csrf-token") {
			t.Errorf("GET %s = %d %s, want 403", path, res.StatusCode, b)
		}
	}
	h.open()
	req, _ := http.NewRequest("GET", h.base+"/", nil)
	req.Host = "attacker.example"
	if status, _ := h.do(req); status != 403 {
		t.Errorf("another host name = %d, want 403", status)
	}
	res, err := h.client.Get(h.base + "/")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	csp := res.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "unsafe") || res.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("headers = %v", res.Header)
	}
}

func TestCommandsRejectForgedRequests(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	h.post("/api/v1/signin", obj{"runner": "fake"}, 200)
	body := obj{"runner": "fake", "prompt": "x"}
	for name, change := range map[string]func(*http.Request){
		"no origin":      func(r *http.Request) { r.Header.Del("Origin") },
		"other origin":   func(r *http.Request) { r.Header.Set("Origin", "http://attacker.example") },
		"null origin":    func(r *http.Request) { r.Header.Set("Origin", "null") },
		"no CSRF token":  func(r *http.Request) { r.Header.Del("X-CSRF-Token") },
		"bad CSRF token": func(r *http.Request) { r.Header.Set("X-CSRF-Token", "x") },
		"form post":      func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") },
		"other host":     func(r *http.Request) { r.Host = "attacker.example" },
	} {
		req := h.request("/api/v1/runs", body)
		change(req)
		if status, _ := h.do(req); status != 403 && status != 415 {
			t.Errorf("%s = %d, want a rejection", name, status)
		}
	}
	jar := h.client.Jar
	h.client.Jar = nil
	if status, _ := h.do(h.request("/api/v1/runs", body)); status != 403 {
		t.Errorf("no cookie = %d, want 403", status)
	}
	h.client.Jar = jar
	h.post("/api/v1/runs", obj{"runner": "fake", "prompt": "x", "extra": 1}, 400)
	h.post("/api/v1/runs", obj{"runner": "fake", "prompt": strings.Repeat("x", 1<<20)}, 400)
	h.post("/api/v1/runs", obj{"runner": "fake", "prompt": " "}, 422)
	h.post("/api/v1/runs", obj{"runner": "none", "prompt": "x"}, 422)
	if got := h.post("/api/v1/runs", body, 202)["run_id"]; got != "run-1" {
		t.Errorf("a rejected request created a run: the first is %v", got)
	}
}

func TestRealRunnersAreBlocked(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	h.post("/api/v1/runs", obj{"runner": "codex", "prompt": "x"}, 409)
	h.post("/api/v1/signin", obj{"runner": "codex"}, 409)
	res, err := h.client.Get(h.base + "/api/v1/runners")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out struct {
		Runners []struct{ Name, Kind, Blocked, State string }
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(out.Runners); got != "[{fake fake  unauthenticated} {billed fake  unauthenticated} {codex real not set up unknown}]" {
		t.Errorf("runners = %s", got)
	}
}

func TestRunStreamsAndTakesASecondTurn(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	id := h.start("Summarise InRange")
	first := h.until("ready")
	for _, e := range first {
		if e.RunID != "" && e.Source != "fake" {
			t.Errorf("event is not marked as fake: %+v", e)
		}
	}
	h.post("/api/v1/runs/"+id+"/prompt", obj{"prompt": "And again"}, 202)
	if got := text(h.until("ready")); !strings.Contains(got, "You asked before: Summarise InRange") {
		t.Errorf("second turn = %q", got)
	}
	h.post("/api/v1/runs/"+id+"/cancel", obj{}, 409)
	h.post("/api/v1/runs/"+id+"/resume", obj{"prompt": "x"}, 409)
	h.post("/api/v1/runs/run-9/prompt", obj{"prompt": "x"}, 404)
}

func TestReconnectReplaysWithoutGaps(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	id := h.start("fake:question")
	before := h.until("waiting")
	last := before[len(before)-1]
	if last.Run.Request == nil || len(last.Run.Request.Fields) != 1 {
		t.Fatalf("waiting without a question: %+v", last.Run)
	}
	h.post("/api/v1/runs/"+id+"/answer", obj{"request_id": last.Run.Request.ID, "action": "accept", "content": obj{"strategy": "wrong"}}, 422)
	h.post("/api/v1/runs/"+id+"/answer", obj{"request_id": last.Run.Request.ID, "action": "accept", "content": obj{"strategy": "small"}}, 200)
	h.post("/api/v1/runs/"+id+"/answer", obj{"request_id": last.Run.Request.ID, "action": "accept", "content": obj{"strategy": "small"}}, 422)
	after := h.until("ready")
	if got := text(after); got != "Answer: accept small" {
		t.Errorf("text = %q", got)
	}
	all := h.events(0, func(v view) bool { return v.Seq == h.cursor })
	if len(all) != len(before)+len(after) {
		t.Errorf("replay has %d events, want %d + %d", len(all), len(before), len(after))
	}
	for i, e := range all {
		if e.Seq != int64(i+1) {
			t.Fatalf("event %d has sequence %d", i, e.Seq)
		}
	}
}

func TestCancelThenResume(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	id := h.start("fake:long")
	h.events(0, func(v view) bool { return v.Type == "message" })
	h.post("/api/v1/runs/"+id+"/cancel", obj{}, 202)
	h.until("cancelled")
	h.post("/api/v1/runs/"+id+"/cancel", obj{}, 409)
	h.post("/api/v1/runs/"+id+"/resume", obj{"prompt": "continue"}, 202)
	if got := text(h.until("ready")); !strings.HasPrefix(got, "Turn 2:") || !strings.Contains(got, "You asked before: fake:long") {
		t.Errorf("text after resume = %q", got)
	}
}

func TestEndedSessionsMakeRoomAndCanResume(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	id := h.start("Summarise InRange")
	h.until("ready")
	for range maxActive - 1 {
		h.post("/api/v1/runs", obj{"runner": "fake", "prompt": "x"}, 202)
		h.until("ready")
	}
	h.post("/api/v1/runs", obj{"runner": "fake", "prompt": "x"}, 409)
	h.post("/api/v1/runs/"+id+"/close", obj{}, 200)
	h.post("/api/v1/runs/"+id+"/close", obj{}, 409)
	h.post("/api/v1/runs/"+id+"/resume", obj{"prompt": "again"}, 202)
	h.until("closed")
	if got := text(h.until("ready")); !strings.Contains(got, "You asked before: Summarise InRange") {
		t.Errorf("after ending and resuming = %q", got)
	}
}

func TestFailuresAreExplicit(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	last := func(want string) view { e := h.until(want); return e[len(e)-1] }
	h.post("/api/v1/runs", obj{"runner": "fake", "prompt": "x"}, 202)
	if got := last("blocked"); !strings.Contains(got.Run.Error, "sign-in required") {
		t.Errorf("before sign-in = %+v", got.Run)
	}
	h.start("fake:rate-limit")
	if got := last("blocked"); got.Run.ResetsAt != "2026-01-01T05:00:00Z" {
		t.Errorf("rate limit = %+v", got.Run)
	}
	h.start("fake:crash")
	if got := last("failed"); !strings.Contains(got.Run.Error, "exited") {
		t.Errorf("crash = %+v", got.Run)
	}
	h.start("fake:malformed")
	if got := last("failed"); !strings.Contains(got.Run.Error, "protocol") {
		t.Errorf("malformed = %+v", got.Run)
	}
}

// The agent keeps sending requests while the probe closes it. The probe must not
// wait for the agent while holding a lock that handling those requests needs.
func TestFailedAgentThatKeepsTalkingDoesNotHang(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 100_000).open()
	for range 10 { // one attempt does not always hit the overlap
		h.start("fake:flood")
		if got := h.until("blocked"); got[len(got)-1].Run.ResetsAt == "" {
			t.Errorf("last event = %+v", got[len(got)-1])
		}
	}
}

func TestSecretsNeverReachTheBrowserOrEvidence(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	id := h.start("fake:secret " + fakeagent.InertToken)
	events := h.until("ready")
	got := fmt.Sprintf("%+v", events)
	if strings.Contains(got, fakeagent.InertToken) || strings.Contains(got, "@example.com") {
		t.Errorf("events contain a secret: %s", got)
	}
	h.post("/api/v1/runs/"+id+"/evidence", obj{"case_id": "P0-01/01.3", "status": "PASS", "source": "SIMULATED",
		"observed": "saw " + fakeagent.InertToken, "assertions": []string{"a"}}, 201)
	files, _ := filepath.Glob(filepath.Join(h.evid, "*.yaml"))
	if len(files) != 1 {
		t.Fatalf("evidence files = %v", files)
	}
	b, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); strings.Contains(s, fakeagent.InertToken) || !strings.Contains(s, "evidence_source: SIMULATED") ||
		!strings.Contains(s, "fake-runtime 1") || !strings.Contains(s, h.fx.BaseSHA) {
		t.Errorf("evidence = %s", s)
	}
}

func TestFakeRunCannotClaimRealEvidence(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	id := h.start("x")
	h.until("ready")
	h.post("/api/v1/runs/"+id+"/evidence", obj{"case_id": "P0-01/01.3", "status": "PASS", "source": "REAL",
		"observed": "x", "assertions": []string{"a"}}, 422)
	if files, _ := os.ReadDir(h.evid); len(files) != 0 {
		t.Errorf("evidence was written: %v", files)
	}
}

func TestSignOutBlocksTheNextRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	h.start("x")
	h.until("ready")
	h.post("/api/v1/signout", obj{"runner": "codex"}, 409)
	h.post("/api/v1/signout", obj{"runner": "fake"}, 200)
	h.post("/api/v1/runs", obj{"runner": "fake", "prompt": "x"}, 202)
	if got := h.until("blocked"); !strings.Contains(got[len(got)-1].Run.Error, "sign-in required") {
		t.Errorf("after sign-out = %+v", got[len(got)-1].Run)
	}
}

func TestUnprovenBillingBlocksWithAReason(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	h.post("/api/v1/signin", obj{"runner": "billed"}, 200)
	h.post("/api/v1/runs", obj{"runner": "billed", "prompt": "x"}, 202)
	got := h.until("blocked")
	if last := got[len(got)-1].Run; !strings.Contains(last.Error, "subscription not confirmed") || !strings.Contains(last.Error, "quota") && !strings.Contains(last.Error, "usage report") {
		t.Errorf("blocked run = %+v", last)
	}
	b, err := os.ReadFile(filepath.Join(h.agent, "sessions", "fake-session-1.json"))
	if err != nil || string(b) != "[]" {
		t.Errorf("the agent received %s, %v", b, err)
	}
}

// The agent of an open run can keep reporting the old account after a sign-out.
func TestSignOutDuringARunIsNamedAsTheReason(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(h.agent, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h.post("/api/v1/signin", obj{"runner": "billed"}, 200)
	write("stale-login.json", `{"state":"authenticated","accounts":[{"label":"ChatGPT Plus","active":true}]}`)
	write("quota.json", `{"pools":[{"poolId":"codex","meters":[{"meterId":"primary","usedPercent":1}]},{"poolId":"credits","state":"exhausted"}]}`)
	id := h.post("/api/v1/runs", obj{"runner": "billed", "prompt": "x"}, 202)["run_id"].(string)
	h.until("ready")
	h.post("/api/v1/signout", obj{"runner": "billed"}, 200)
	write("quota.json", `{"pools":[{"poolId":"credits","state":"available"}]}`)
	h.post("/api/v1/runs/"+id+"/prompt", obj{"prompt": "x"}, 202)
	if got := h.until("blocked"); got[len(got)-1].Run.Error != "sign-in required" {
		t.Errorf("reason = %q", got[len(got)-1].Run.Error)
	}
}

func TestSandboxCommandsAndTestGate(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	if got := h.post("/api/v1/commands", obj{"type": "verify_canaries"}, 200); fmt.Sprint(got["changed"]) != "[]" {
		t.Errorf("new fixture = %v", got)
	}
	if err := os.WriteFile(h.fx.Canaries[0].Path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := h.post("/api/v1/commands", obj{"type": "verify_canaries"}, 200); fmt.Sprint(got["changed"]) != "[checkout]" {
		t.Errorf("changed canary = %v", got)
	}
	h.post("/api/v1/commands", obj{"type": "rm -rf"}, 422)
	id := h.start("x")
	h.until("ready")
	h.post("/api/v1/runs/"+id+"/gate", obj{}, 200)
	h.events(0, func(v view) bool { return v.Type == "gate" && strings.Contains(v.Text, "TEST ONLY") && v.RunID == id })
}

func TestOldCursorGetsAResync(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 3).open()
	h.start("x")
	time.Sleep(10 * time.Millisecond)
	for range 6 {
		h.post("/api/v1/commands", obj{"type": "verify_canaries"}, 200)
	}
	if got := h.events(1, func(view) bool { return true }); got[0].Type != "resync" {
		t.Errorf("first event = %+v, want resync", got[0])
	}
}
