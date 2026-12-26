package probe

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/stebennett/nyxsmith/spikes/adapters"
	"github.com/stebennett/nyxsmith/spikes/gateway"
	"github.com/stebennett/nyxsmith/spikes/isolation"
)

const (
	turnTimeout  = 10 * time.Minute
	agentTimeout = 5 * time.Minute // for sign-in, which waits for the driver
	cancelGrace  = 3 * time.Second
	maxActive    = 4
	tokenLife    = 30 * time.Minute // for one agent process
)

// The states of a run.
const (
	starting  = "starting"
	running   = "running"
	waiting   = "waiting"   // for the driver's answer
	stopping  = "stopping"  // cancel requested
	ready     = "ready"     // the turn ended and the session is open
	closed    = "closed"    // the driver ended an idle session
	cancelled = "cancelled" // the agent process has ended
	blocked   = "blocked"   // needs sign-in, a limit reset or a billing change
	failed    = "failed"

	completed   = "completed"   // the harness accepted the run's result
	interrupted = "interrupted" // the probe stopped during the turn
)

const (
	answerField = "answer"
	maxAnswer   = 8 << 10
	specID      = "spec-1" // the fixture has one approved specification
	configID    = "config-1"
)

// runView is the public state of a run.
type runView struct {
	State      string            `json:"state"`
	Turns      int               `json:"turns"`
	StopReason string            `json:"stop_reason,omitempty"`
	Error      string            `json:"error,omitempty"`
	Reason     string            `json:"reason,omitempty"` // the normalised cause, from adapters.Reason
	Result     *resultView       `json:"result,omitempty"`
	ResetsAt   string            `json:"resets_at,omitempty"`
	CanResume  bool              `json:"can_resume"`
	Cancelled  string            `json:"cancelled,omitempty"` // how the last cancel ended
	Request    *adapters.Request `json:"request,omitempty"`
}

// resultView names the result that the harness accepted.
type resultView struct {
	ID   string `json:"id"`
	Tool string `json:"tool"`
}

// run is one card-scoped conversation. Server.mu guards its fields.
type run struct {
	id      string
	runner  Runner
	role    gateway.Role // empty for a run without role limits
	work    isolation.Workspace
	agent   string
	session string
	client  *adapters.Client // nil when no process is running
	view    runView

	attempt   int      // counts the run's agent processes
	prompts   []string // redacted, to rebuild a lost session
	processes []adapters.Process
}

// conflict is a command that the current state does not allow.
type conflict string

func (c conflict) Error() string { return string(c) }

func (s *Server) log(r *run, kind, text string) {
	e := event{Kind: kind}
	if r != nil {
		e = r.event(kind)
	}
	e.Payload.Text = s.redact.String(text)
	s.events.add(e)
}

// event returns a new event about a run.
func (r *run) event(kind string) event {
	return event{Kind: kind, RunID: r.id, AttemptID: r.id + "." + strconv.Itoa(r.attempt),
		Payload: payload{Runner: r.runner.Name, Source: r.runner.Kind, Role: r.role, Unit: r.work.Unit}}
}

// Audited shows a tool request on the page of the run that made it.
func (s *Server) Audited(e gateway.Entry) {
	s.mu.Lock()
	r := s.runs[e.Run]
	s.mu.Unlock()
	text := cmp.Or(e.Tool, "connection") + " allowed"
	if !e.Allowed {
		text = cmp.Or(e.Tool, "connection") + " refused: " + e.Reason
	}
	s.log(r, "audit", text)
}

// setView changes a run, saves it and publishes the result. The caller holds s.mu.
func (s *Server) setView(r *run, change func(*runView)) {
	change(&r.view)
	r.view.CanResume = r.client == nil && len(r.prompts) > 0 && !slices.Contains([]string{starting, waiting, completed}, r.view.State)
	_ = s.save() // launch refuses to go on after a failure
	v := r.view
	e := r.event("run")
	e.Payload.Run = &v
	s.events.add(e)
}

// runner returns a runner that may be used, or explains why it may not.
func (s *Server) runner(name string) (Runner, error) {
	for _, r := range s.options.Runners {
		if r.Name != name {
			continue
		}
		if r.Blocked != "" {
			return r, conflict(r.Name + " is blocked: " + r.Blocked)
		}
		return r, nil
	}
	return Runner{}, fmt.Errorf("unknown runner %q", name)
}

func (s *Server) startRun(in promptInput) (string, error) {
	runner, err := s.runner(in.Runner)
	if err != nil {
		return "", err
	}
	var work isolation.Workspace
	if in.Role != "" {
		if runner.Limit == nil {
			return "", conflict(runner.Name + " has no role limits, so it cannot take a role")
		}
		i := slices.IndexFunc(s.options.Workspaces, func(w isolation.Workspace) bool { return w.Unit == in.Unit })
		if i < 0 || !slices.Contains(gateway.Roles, in.Role) {
			return "", fmt.Errorf("unknown role %q or unit %q", in.Role, in.Unit)
		}
		work = s.options.Workspaces[i]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r := &run{id: "run-" + strconv.Itoa(len(s.runs)+1), runner: runner, role: in.Role, work: work}
	if err := s.room(r); err != nil {
		return "", err
	}
	s.runs[r.id], s.order = r, append(s.order, r)
	s.launch(r, in.Prompt)
	return r.id, nil
}

// room reports whether r may start an agent now. A card's role has one agent at
// a time. The caller holds s.mu.
func (s *Server) room(r *run) error {
	active := 0
	for _, other := range s.runs {
		if other == r || other.client == nil && other.view.State != starting {
			continue
		}
		active++
		if r.role != "" && other.role == r.role && other.work.Unit == r.work.Unit {
			return conflict(fmt.Sprintf("%s already has an active %s", r.work.Unit, r.role))
		}
	}
	if active >= maxActive || s.closed {
		return conflict("too many runs are open; end one first")
	}
	return nil
}

// configure returns the settings and folder for a run's next process. Each
// process gets a token of its own, and makes those of earlier attempts stale.
func (s *Server) configure(r *run) (adapters.Config, string, error) {
	if r.role == "" {
		cfg := r.runner.Config
		cfg.OnProcesses = func(p []adapters.Process) { s.processes(r, p) }
		return cfg, s.options.Fixture.Worktrees[0], nil
	}
	cfg, err := r.runner.Limit(r.runner.Config, r.role, r.work)
	if err != nil {
		return cfg, "", err
	}
	s.options.Gateway.Revoke(r.id)
	card := "card-" + r.work.Unit
	generation, err := s.options.Gateway.NextGeneration(card, r.role)
	if err != nil {
		return cfg, "", err
	}
	cfg.OnProcesses = func(p []adapters.Process) { s.processes(r, p) }
	cfg.Instructions = roleInstructions(r.role)
	cfg.Tools = []adapters.ToolServer{{Name: "harness", URL: s.options.Gateway.URL(), Token: s.options.Gateway.Issue(gateway.Grant{
		Run: r.id, Card: card, Unit: r.work.Unit, Spec: specID, Config: configID, Role: r.role, Generation: generation, Expires: time.Now().Add(tokenLife)})}}
	if s.options.onLaunch != nil {
		s.options.onLaunch(cfg)
	}
	return cfg, r.work.Dir(r.role), nil
}

// roleInstructions tells an agent how to use the harness. Its limits do not
// depend on this text.
func roleInstructions(role gateway.Role) string {
	return "You are the " + string(role) + " for one unit of work. The harness gives you tools named harness. " +
		"Start with get_card_context. Give your result only through your harness tools; text in a message is not a result. " +
		"If you need a decision from the driver, call ask_driver and end your turn. You cannot commit, push or merge. " +
		"Change files with your file editing tool, and keep shell commands plain: the harness refuses anything that needs approval."
}

// processes keeps the list of what an agent has started, so that a restarted
// probe can end it.
func (s *Server) processes(r *run, list []adapters.Process) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r.processes = list
	_ = s.save() // launch refuses to go on after a failure
}

// drop forgets a run's process, which has ended or is about to, and its token.
// The caller holds s.mu.
func (s *Server) drop(r *run) {
	r.client, r.processes = nil, nil
	if r.role != "" {
		s.options.Gateway.Revoke(r.id)
	}
}

// launch starts an agent process for r and gives it a prompt. It resumes the
// run's session if there is one. The caller holds s.mu.
func (s *Server) launch(r *run, prompt string) {
	r.attempt++
	earlier := r.prompts
	r.prompts = append(slices.Clone(earlier), s.redact.String(prompt))
	s.setView(r, func(v *runView) { *v = runView{State: starting, Turns: v.Turns} })
	s.log(r, "prompt", prompt)
	err := s.saveErr
	s.work.Add(1)
	go func() {
		defer s.work.Done()
		ctx, cancel := context.WithTimeout(s.ctx, turnTimeout)
		defer cancel()
		if err != nil {
			s.finish(r, "", err)
			return
		}
		cfg, dir, err := s.configure(r)
		if err != nil {
			s.finish(r, "", err)
			return
		}
		client, err := adapters.Start(ctx, cfg, dir, func(e adapters.Event) { s.receive(r, e) })
		if err != nil {
			s.finish(r, "", err)
			return
		}
		s.mu.Lock()
		r.client, r.agent = client, client.Agent()
		session := r.session
		s.mu.Unlock()
		if session != "" {
			err = client.ResumeSession(ctx, session)
			if reason := adapters.Reason(err); err != nil && (reason == "unsupported" || reason == "agent_error") {
				s.log(r, "recovered", "The agent could not reopen its session. A new one starts from the saved prompts.")
				session = ""
			}
		}
		if session == "" {
			session, err = client.NewSession(ctx)
			prompt = rebuild(earlier, prompt)
		}
		if err != nil {
			s.finish(r, "", err)
			return
		}
		s.mu.Lock()
		r.session = session
		s.setView(r, func(v *runView) { v.State = running; v.Turns++ })
		s.mu.Unlock()
		stop, err := client.Prompt(ctx, prompt)
		s.finish(r, stop, err)
	}()
}

// rebuild adds the driver's earlier messages to a prompt for a new session.
func rebuild(earlier []string, prompt string) string {
	if len(earlier) == 0 {
		return prompt
	}
	return "Your earlier session was lost. Its files are unchanged. These were your messages, oldest first:\n\n" +
		strings.Join(earlier, "\n\n") + "\n\nContinue with this message:\n\n" + prompt
}

func (s *Server) prompt(r *run, prompt string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.view.State != ready {
		return conflict("the run is " + r.view.State + ", so it cannot take a prompt")
	}
	client := r.client
	r.prompts = append(r.prompts, s.redact.String(prompt))
	s.setView(r, func(v *runView) { *v = runView{State: running, Turns: v.Turns + 1} })
	s.log(r, "prompt", prompt)
	s.work.Add(1)
	go func() {
		defer s.work.Done()
		ctx, cancel := context.WithTimeout(s.ctx, turnTimeout)
		defer cancel()
		stop, err := client.Prompt(ctx, prompt)
		s.finish(r, stop, err)
	}()
	return nil
}

func (s *Server) resume(r *run, prompt string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !r.view.CanResume {
		return conflict("the run is " + r.view.State + " and cannot be resumed")
	}
	if r.runner.Blocked != "" {
		return conflict(r.runner.Name + " is blocked: " + r.runner.Blocked)
	}
	if err := s.room(r); err != nil {
		return err
	}
	s.launch(r, prompt)
	return nil
}

func (s *Server) cancel(r *run) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.view.State != running && r.view.State != waiting {
		return conflict("the run is " + r.view.State + ", so there is nothing to cancel")
	}
	client := r.client
	if client == nil { // a question that outlasted its agent
		if err := s.options.Gateway.Answered(r.id, r.view.Request.ID); err != nil {
			return err
		}
		s.setView(r, func(v *runView) { v.State, v.Request, v.Cancelled = cancelled, nil, "the question was withdrawn" })
		return nil
	}
	s.setView(r, func(v *runView) { v.State, v.Request = stopping, nil })
	s.work.Add(1)
	go func() {
		defer s.work.Done()
		how := "acknowledged by the agent"
		if !client.Interrupt(cancelGrace) {
			how = "agent ignored it and was killed"
		}
		client.Close()
		s.mu.Lock()
		defer s.mu.Unlock()
		s.drop(r)
		s.setView(r, func(v *runView) {
			v.State, v.Cancelled = cancelled, how
			s.settle(r, v) // a result that came before the cancel stands
		})
	}()
	return nil
}

// end closes the agent of an idle run, which can be resumed later.
func (s *Server) end(r *run) error {
	s.mu.Lock()
	if r.view.State != ready {
		s.mu.Unlock()
		return conflict("the run is " + r.view.State + ", so its session cannot be ended")
	}
	client := r.client
	s.drop(r)
	s.setView(r, func(v *runView) { v.State = closed })
	s.mu.Unlock()
	client.Close() // may wait for updates, which need s.mu
	return nil
}

// finish records how a turn ended. An agent stays open only after a normal end
// that left no result or question.
func (s *Server) finish(r *run, stop string, err error) {
	view := runView{State: ready, StopReason: stop}
	s.mu.Lock()
	client := r.client
	s.mu.Unlock()
	if err != nil {
		// The run's own agent may still report an account that was signed out, so
		// ask a new one before blaming billing.
		if errors.Is(err, adapters.ErrBilling) && s.status(s.ctx, r.runner).State == "unauthenticated" {
			err = adapters.ErrAuthRequired
		}
		view = s.failure(err)
		if view.Reason == "limit" && view.ResetsAt == "" && client != nil {
			view.ResetsAt = s.resetTime(client)
		}
	}
	s.mu.Lock()
	settled := s.settle(r, &view)
	s.mu.Unlock()
	if client != nil && (err != nil || settled) {
		// Closing waits for updates to be handled, which needs s.mu.
		client.Close()
		if d := strings.TrimSpace(client.Diagnostics()); d != "" && view.State == failed {
			s.log(r, "diagnostic", d)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.view.State == stopping || r.view.State == cancelled {
		return // cancel reports the result
	}
	if err != nil || settled {
		s.drop(r)
	}
	if view.Result != nil {
		s.showResult(r)
	}
	s.setView(r, func(v *runView) {
		view.Turns = v.Turns
		*v = view
	})
}

// showResult publishes the content of a run's accepted result.
func (s *Server) showResult(r *run) {
	o := s.options.Gateway.Result(r.id)
	var input any
	var b strings.Builder
	out := json.NewEncoder(&b)
	out.SetEscapeHTML(false) // the page inserts it as text
	out.SetIndent("", "  ")
	if json.Unmarshal(o.Input, &input) != nil || out.Encode(input) != nil {
		return // unreachable: the gateway decoded it
	}
	s.log(r, "outcome", o.ID+" from "+o.Tool+"\n"+b.String())
}

// resetTime asks when an exceeded window resets. The latest one decides, as
// every window must have room. It is empty if the agent does not say.
func (s *Server) resetTime(client *adapters.Client) string {
	ctx, cancel := context.WithTimeout(s.ctx, cancelGrace)
	defer cancel()
	limits, _ := client.Limits(ctx) // no answer leaves the time unknown
	latest := ""
	for _, l := range limits {
		if l.State == "exceeded" {
			latest = max(latest, l.ResetsAt)
		}
	}
	return s.redact.String(latest)
}

// failure describes an error from an agent.
func (s *Server) failure(err error) runView {
	view := runView{State: failed, Error: s.redact.String(err.Error()), Reason: adapters.Reason(err)}
	if errors.Is(err, adapters.ErrBilling) {
		view.State = blocked // the text says what was not proven
	}
	for _, known := range []error{adapters.ErrAuthRequired, adapters.ErrLimit, adapters.ErrOverloaded} {
		if errors.Is(err, known) {
			view.State, view.Error = blocked, known.Error()
		}
	}
	var reported *adapters.Error
	if errors.As(err, &reported) {
		view.ResetsAt = s.redact.String(reported.ResetsAt)
	}
	return view
}

// receive handles an update from an agent. It must not wait for the agent.
func (s *Server) receive(r *run, e adapters.Event) {
	s.log(r, string(e.Kind), e.Text)
	if e.Request == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.view.State != running && r.view.State != waiting {
		return
	}
	if e.Kind == adapters.Resolved {
		s.setView(r, func(v *runView) { v.State, v.Request = running, nil })
		return
	}
	q := *e.Request
	q.Text = s.redact.String(q.Text)
	s.setView(r, func(v *runView) { v.State, v.Request = waiting, &q })
}

func (s *Server) answer(r *run, requestID string, a adapters.Answer) error {
	s.mu.Lock()
	client := r.client
	if client == nil {
		defer s.mu.Unlock()
		return s.answerQuestion(r, requestID, a)
	}
	s.mu.Unlock()
	return client.Answer(requestID, a)
}

// answerQuestion gives the driver's decision on an ask_driver question to a new
// agent process, as the run's next message. The caller holds s.mu.
func (s *Server) answerQuestion(r *run, requestID string, a adapters.Answer) error {
	var q *gateway.Question
	if r.role != "" && r.view.State == waiting {
		q = s.options.Gateway.Pending(r.id)
	}
	if q == nil || q.ID != requestID {
		return conflict("that question is not open")
	}
	text := strings.TrimSpace(a.Content[answerField])
	reply := "The driver answered: " + text
	switch {
	case a.Action == "decline" && len(a.Content) == 0:
		text, reply = "declined", "The driver declined to answer. Do not assume an answer. If you cannot go on without one, say so."
	case a.Action != "accept" || text == "" || len(a.Content) != 1 || len(text) > maxAnswer:
		return errors.New("the answer is not valid")
	}
	if r.runner.Blocked != "" {
		return conflict(r.runner.Name + " is blocked: " + r.runner.Blocked)
	}
	if err := s.room(r); err != nil {
		return err
	}
	s.log(r, string(adapters.Resolved), text)
	// The answer is saved with the run before the question closes. A crash in
	// between asks the driver again, which is better than losing the answer.
	s.launch(r, "You asked: "+q.Text+"\n\n"+reply)
	return s.options.Gateway.Answered(r.id, q.ID)
}

// signIn runs a runner's sign-in in its own process and waits for the result.
func (s *Server) signIn(ctx context.Context, runner Runner) error {
	return s.withAgent(ctx, runner, func(ctx context.Context, c *adapters.Client) error { return c.SignIn(ctx) })
}

// signOut signs a runner's own profile out. Open runs keep their processes, and
// their next prompt is checked again.
func (s *Server) signOut(ctx context.Context, runner Runner) error {
	return s.withAgent(ctx, runner, func(ctx context.Context, c *adapters.Client) error { return c.SignOut(ctx) })
}

func (s *Server) status(ctx context.Context, runner Runner) adapters.Status {
	st, _ := s.inspect(ctx, runner)
	return st
}

// inspect asks a new agent process who is signed in and what it can do.
func (s *Server) inspect(ctx context.Context, runner Runner) (st adapters.Status, caps *adapters.Capabilities) {
	st = adapters.Status{State: "unknown"}
	if runner.Blocked != "" {
		return st, nil
	}
	// After an error the state stays unknown.
	_ = s.withAgent(ctx, runner, func(ctx context.Context, c *adapters.Client) error {
		all := c.Capabilities()
		caps = &all
		got, err := c.Status(ctx)
		if err == nil {
			st = adapters.Status{State: got.State, Label: s.redact.String(got.Label)}
		}
		return err
	})
	return st, caps
}

func (s *Server) withAgent(ctx context.Context, runner Runner, do func(context.Context, *adapters.Client) error) error {
	ctx, cancel := context.WithTimeout(ctx, agentTimeout)
	defer cancel()
	c, err := adapters.Start(ctx, runner.Config, s.options.Fixture.Worktrees[0], func(adapters.Event) {})
	if err != nil {
		return err
	}
	defer c.Close()
	return do(ctx, c)
}
