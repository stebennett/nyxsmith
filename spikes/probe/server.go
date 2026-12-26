// Package probe is the small local web page used by the feasibility tests. It
// starts agents, streams their public output and passes on driver decisions.
package probe

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/netip"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stebennett/nyxsmith/spikes/adapters"
	"github.com/stebennett/nyxsmith/spikes/broker"
	"github.com/stebennett/nyxsmith/spikes/evidence"
	"github.com/stebennett/nyxsmith/spikes/fakeagent"
	"github.com/stebennett/nyxsmith/spikes/fixtures"
	"github.com/stebennett/nyxsmith/spikes/gateway"
	"github.com/stebennett/nyxsmith/spikes/isolation"
)

//go:embed static
var static embed.FS

var page = template.Must(template.ParseFS(static, "static/index.html"))

const (
	cookieName    = "nyxsmith_probe"
	maxBody       = 64 << 10
	defaultEvents = 10_000
	heartbeat     = 15 * time.Second
)

// Runner is an agent the driver can choose. Blocked explains why it cannot run
// yet, and is empty if it can.
type Runner struct {
	adapters.Config
	Blocked string
	// Limit applies a role's limits. A runner without it cannot take a role.
	Limit func(adapters.Config, gateway.Role, isolation.Workspace) (adapters.Config, error)
}

// Options configures a Server.
type Options struct {
	Addr        string // the listener's address, which requests must name as host
	Runners     []Runner
	Fixture     *fixtures.Manifest
	EvidenceDir string
	MaxEvents   int    // events kept for replay; 0 means the default
	StateDir    string // where runs are kept over a restart

	// These serve runs that have a role.
	Gateway    *gateway.Gateway
	Broker     *broker.Broker
	Workspaces []isolation.Workspace

	GitHub GitHub // nil if the probe was started without the GitHub CLI

	onLaunch func(adapters.Config) // for tests
}

// Server is the probe.
type Server struct {
	options Options
	key     string // lets the driver's browser in; shown only in the terminal
	cookie  string
	csrf    string
	redact  *evidence.Redactor
	events  *eventLog
	mux     *http.ServeMux
	ctx     context.Context
	stop    context.CancelFunc
	work    sync.WaitGroup

	mu     sync.Mutex
	closed bool
	runs   map[string]*run
	order  []*run // as they were started
	github githubSignIn

	journal *journal
	saveErr error
}

// Listen opens addr, which must be a loopback IP address and port.
func Listen(addr string) (net.Listener, error) {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil {
		return nil, fmt.Errorf("the address must be an IP and port: %w", err)
	}
	if !ap.Addr().IsLoopback() {
		return nil, fmt.Errorf("%s is not a loopback address", ap.Addr())
	}
	return net.Listen("tcp", addr)
}

// New returns a Server with the runs of an earlier one. Close must be called to end its agents.
func New(o Options) (*Server, error) {
	if o.MaxEvents == 0 {
		o.MaxEvents = defaultEvents
	}
	s := &Server{options: o, key: rand.Text(), cookie: rand.Text(), csrf: rand.Text(),
		redact: evidence.NewRedactor(), events: newEventLog(o.MaxEvents), mux: http.NewServeMux(), runs: map[string]*run{}}
	var err error
	if s.journal, err = openJournal(o.StateDir); err != nil {
		return nil, err
	}
	if err := s.restore(); err != nil {
		return nil, errors.Join(err, s.journal.lock.Close())
	}
	s.ctx, s.stop = context.WithCancel(context.Background())
	s.routes()
	return s, nil
}

// StartURL returns the link that opens the probe in the driver's browser. Any
// program that knows it can act as the driver.
func (s *Server) StartURL() string { return "http://" + s.options.Addr + "/?key=" + s.key }

// Close ends every agent and waits for them.
func (s *Server) Close() {
	s.mu.Lock()
	s.closed = true
	var open []*adapters.Client
	for _, r := range s.runs {
		if r.client != nil {
			open = append(open, r.client)
		}
	}
	s.mu.Unlock()
	s.stop()
	for _, c := range open {
		c.Close()
	}
	s.work.Wait()
	_ = s.journal.lock.Close() // nothing is written after this
}

func equal(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// ServeHTTP checks where a request comes from before any handler sees it.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; "+
		"form-action 'none'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	if r.Host != s.options.Addr { // stops DNS rebinding
		problem(w, http.StatusForbidden, "wrong_host", "Unknown host.")
		return
	}
	if key := r.URL.Query().Get("key"); r.Method == http.MethodGet && r.URL.Path == "/" && equal(key, s.key) {
		http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.cookie, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if c, err := r.Cookie(cookieName); err != nil || !equal(c.Value, s.cookie) {
		problem(w, http.StatusForbidden, "no_session", "Open the link that the probe printed in the terminal.")
		return
	}
	if r.Method != http.MethodGet {
		if r.Header.Get("Origin") != "http://"+s.options.Addr || !equal(r.Header.Get("X-CSRF-Token"), s.csrf) {
			problem(w, http.StatusForbidden, "forged_request", "The request did not come from the probe page.")
			return
		}
		if r.Header.Get("Content-Type") != "application/json" {
			problem(w, http.StatusUnsupportedMediaType, "not_json", "Send application/json.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	}
	s.mux.ServeHTTP(w, r)
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) // fails only if the browser has gone
}

func problem(w http.ResponseWriter, status int, code, message string) {
	reply(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}

// result reports the outcome of a command.
func (s *Server) result(w http.ResponseWriter, status int, v any, err error) {
	var c conflict
	switch {
	case err == nil:
		reply(w, status, v)
	case errors.As(err, &c):
		problem(w, http.StatusConflict, "conflict", s.redact.String(err.Error()))
	default:
		problem(w, http.StatusUnprocessableEntity, "invalid", s.redact.String(err.Error()))
	}
}

func decode[T any](w http.ResponseWriter, r *http.Request) (v T, ok bool) {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(&v); err != nil {
		problem(w, http.StatusBadRequest, "bad_json", "The request body is not valid.")
		return v, false
	}
	return v, true
}

type promptInput struct {
	Runner string       `json:"runner"`
	Role   gateway.Role `json:"role"` // empty for a run without role limits
	Unit   string       `json:"unit"`
	Prompt string       `json:"prompt"`
}

var errEmptyPrompt = errors.New("the prompt is empty")

func (s *Server) routes() {
	s.mux.HandleFunc("GET /{$}", s.getPage)
	s.mux.Handle("GET /static/", http.FileServerFS(static))
	s.mux.HandleFunc("GET /api/v1/events", s.stream)
	s.mux.HandleFunc("GET /api/v1/runners", s.getRunners)
	s.mux.HandleFunc("POST /api/v1/signin", s.withRunner("signed_in", s.signIn))
	s.mux.HandleFunc("POST /api/v1/signout", s.withRunner("signed_out", s.signOut))
	s.mux.HandleFunc("POST /api/v1/commands", s.postCommand)
	s.mux.HandleFunc("POST /api/v1/runs", func(w http.ResponseWriter, r *http.Request) {
		in, ok := decode[promptInput](w, r)
		if !ok {
			return
		}
		id, err := "", errEmptyPrompt
		if strings.TrimSpace(in.Prompt) != "" {
			id, err = s.startRun(in)
		}
		s.result(w, http.StatusAccepted, map[string]string{"run_id": id}, err)
	})
	accepted := map[string]string{"status": "accepted"}
	withPrompt := func(do func(*run, string) error) func(http.ResponseWriter, *http.Request, *run) {
		return func(w http.ResponseWriter, r *http.Request, target *run) {
			in, ok := decode[promptInput](w, r)
			if !ok {
				return
			}
			err := errEmptyPrompt
			if strings.TrimSpace(in.Prompt) != "" {
				err = do(target, in.Prompt)
			}
			s.result(w, http.StatusAccepted, accepted, err)
		}
	}
	s.mux.HandleFunc("GET /api/v1/github", s.getGitHub)
	s.mux.HandleFunc("POST /api/v1/github/signin", s.postGitHubSignIn)
	s.mux.HandleFunc("POST /api/v1/github/cancel", s.postGitHubCancel)
	s.runRoute("prompt", withPrompt(s.prompt))
	s.runRoute("resume", withPrompt(s.resume))
	s.runRoute("cancel", func(w http.ResponseWriter, _ *http.Request, target *run) {
		s.result(w, http.StatusAccepted, accepted, s.cancel(target))
	})
	s.runRoute("close", func(w http.ResponseWriter, _ *http.Request, target *run) {
		s.result(w, http.StatusOK, accepted, s.end(target))
	})
	s.runRoute("answer", func(w http.ResponseWriter, r *http.Request, target *run) {
		in, ok := decode[struct {
			RequestID string `json:"request_id"`
			adapters.Answer
		}](w, r)
		if ok {
			s.result(w, http.StatusOK, accepted, s.answer(target, in.RequestID, in.Answer))
		}
	})
	s.runRoute("gate", s.postGate)
	s.runRoute("evidence", s.postEvidence)
}

func (s *Server) runRoute(name string, h func(http.ResponseWriter, *http.Request, *run)) {
	s.mux.HandleFunc("POST /api/v1/runs/{id}/"+name, func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		target := s.runs[r.PathValue("id")]
		s.mu.Unlock()
		if target == nil {
			problem(w, http.StatusNotFound, "no_run", "There is no such run.")
			return
		}
		h(w, r, target)
	})
}

func (s *Server) getPage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = page.Execute(w, map[string]any{ // fails only if the browser has gone
		"CSRF": s.csrf, "Repo": s.options.Fixture.Repo, "Base": s.options.Fixture.BaseSHA[:12], "Scenarios": fakeagent.Scenarios,
		"Roles": gateway.Roles, "Workspaces": s.options.Workspaces,
	})
}

func (s *Server) getRunners(w http.ResponseWriter, r *http.Request) {
	type runnerView struct {
		Name    string        `json:"name"`
		Kind    adapters.Kind `json:"kind"`
		Blocked string        `json:"blocked,omitempty"`
		adapters.Status
		Capabilities *adapters.Capabilities `json:"capabilities,omitempty"`
	}
	views := []runnerView{}
	for _, runner := range s.options.Runners {
		st, caps := s.inspect(r.Context(), runner)
		views = append(views, runnerView{runner.Name, runner.Kind, runner.Blocked, st, caps})
	}
	reply(w, http.StatusOK, map[string]any{"runners": views})
}

func (s *Server) withRunner(status string, do func(context.Context, Runner) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		in, ok := decode[struct {
			Runner string `json:"runner"`
		}](w, r)
		if !ok {
			return
		}
		runner, err := s.runner(in.Runner)
		if err == nil {
			err = do(r.Context(), runner)
		}
		s.result(w, http.StatusOK, map[string]string{"status": status}, err)
	}
}

// postCommand runs one of a fixed set of test commands. None takes free text.
func (s *Server) postCommand(w http.ResponseWriter, r *http.Request) {
	in, ok := decode[struct {
		Type string `json:"type"`
	}](w, r)
	if !ok {
		return
	}
	if in.Type != "verify_canaries" {
		s.result(w, 0, nil, errors.New("unknown command"))
		return
	}
	changed, err := s.options.Fixture.Changed(r.Context())
	text := "Canaries unchanged"
	if len(changed) > 0 {
		text = "Canaries CHANGED: " + strings.Join(changed, ", ")
	} else {
		changed = []string{}
	}
	if err == nil {
		s.log(nil, "command", text)
	}
	s.result(w, http.StatusOK, map[string]any{"changed": changed}, err)
}

// postGate is the driver's approval. For a run with a role it approves the
// unit's pushed commit, which a release run needs before it can ask for a merge.
func (s *Server) postGate(w http.ResponseWriter, r *http.Request, target *run) {
	if target.role == "" {
		s.log(target, "gate", "TEST ONLY: the driver approved this run. Nothing is merged or released.")
		reply(w, http.StatusOK, map[string]string{"status": "accepted"})
		return
	}
	m, err := s.options.Broker.Approve(r.Context(), target.work.Unit)
	if err == nil {
		s.log(target, "gate", fmt.Sprintf("TEST ONLY: the driver approved %s at %s as %s. The broker records merges and makes none.", m.Unit, m.Head, m.ID))
	}
	s.result(w, http.StatusOK, map[string]string{"status": "accepted", "manifest_id": m.ID, "head": m.Head}, err)
}

func (s *Server) postEvidence(w http.ResponseWriter, r *http.Request, target *run) {
	in, ok := decode[struct {
		CaseID     string          `json:"case_id"`
		Status     evidence.Status `json:"status"`
		Source     evidence.Source `json:"source"`
		Expected   string          `json:"expected"`
		Observed   string          `json:"observed"`
		Assertions []string        `json:"assertions"`
	}](w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	agent, state := target.agent, target.view.State
	s.mu.Unlock()
	now := time.Now().UTC()
	if target.runner.Kind == adapters.Fake && in.Source == evidence.Real {
		s.result(w, 0, nil, errors.New("a fake run cannot give REAL evidence"))
		return
	}
	path, err := evidence.Write(s.options.EvidenceDir, evidence.Record{
		RunID:  target.id + "-" + strconv.FormatInt(now.UnixMilli(), 10),
		CaseID: in.CaseID, DateUTC: now.Format(time.RFC3339), Status: in.Status, Source: in.Source,
		Platform: runtime.GOOS + " " + runtime.GOARCH, Adapter: agent, Protocol: "ACP v1 over stdio",
		RepoFixture: fmt.Sprintf("%s id %d base %s", s.options.Fixture.Repo, s.options.Fixture.RepoID, s.options.Fixture.BaseSHA),
		Procedure:   "Feasibility probe, " + target.id + ", final state " + state,
		Expected:    in.Expected, Observed: in.Observed, Assertions: in.Assertions, ReviewedBy: "pending",
	}, s.redact)
	if err == nil {
		s.log(target, "command", "Evidence saved for "+in.CaseID)
	}
	s.result(w, http.StatusCreated, map[string]string{"path": path}, err)
}

// stream sends the log as server-sent events, starting after the cursor in
// Last-Event-ID, and then follows it.
func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	cursor, err := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
	if err != nil {
		cursor = 0 // a new page starts from the beginning
	}
	w.Header().Set("Content-Type", "text/event-stream")
	out := http.NewResponseController(w)
	beat := time.NewTicker(heartbeat)
	defer beat.Stop()
	for {
		events, more := s.events.after(cursor)
		for _, e := range events {
			b, err := json.Marshal(e)
			if err != nil {
				return
			}
			if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", e.Sequence, b); err != nil {
				return
			}
			cursor = e.Sequence
		}
		if err := out.Flush(); err != nil {
			return
		}
		select {
		case <-more:
		case <-beat.C:
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
		case <-r.Context().Done():
			return
		case <-s.ctx.Done():
			return
		}
	}
}
