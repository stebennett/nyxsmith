package probe

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/stebennett/nyxsmith/spikes/adapters"
)

const (
	turnTimeout  = 10 * time.Minute
	agentTimeout = 5 * time.Minute // for sign-in, which waits for the driver
	cancelGrace  = 3 * time.Second
	maxActive    = 4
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
)

// runView is the public state of a run.
type runView struct {
	State      string            `json:"state"`
	Turns      int               `json:"turns"`
	StopReason string            `json:"stop_reason,omitempty"`
	Error      string            `json:"error,omitempty"`
	ResetsAt   string            `json:"resets_at,omitempty"`
	CanResume  bool              `json:"can_resume"`
	Cancelled  string            `json:"cancelled,omitempty"` // how the last cancel ended
	Request    *adapters.Request `json:"request,omitempty"`
}

// run is one card-scoped conversation. Server.mu guards its fields.
type run struct {
	id      string
	runner  Runner
	agent   string
	session string
	client  *adapters.Client // nil when no process is running
	view    runView
}

// conflict is a command that the current state does not allow.
type conflict string

func (c conflict) Error() string { return string(c) }

func (s *Server) log(r *run, kind, text string) {
	e := event{Type: kind, Text: s.redact.String(text)}
	if r != nil {
		e.RunID, e.Runner, e.Kind = r.id, r.runner.Name, r.runner.Kind
	}
	s.events.add(e)
}

// setView changes a run and publishes the result. The caller holds s.mu.
func (s *Server) setView(r *run, change func(*runView)) {
	change(&r.view)
	r.view.CanResume = r.client == nil && r.session != "" && r.view.State != starting
	v := r.view
	s.events.add(event{Type: "run", RunID: r.id, Runner: r.runner.Name, Kind: r.runner.Kind, Run: &v})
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

func (s *Server) startRun(name, prompt string) (string, error) {
	runner, err := s.runner(name)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	active := 0
	for _, r := range s.runs {
		if r.client != nil || r.view.State == starting {
			active++
		}
	}
	if active >= maxActive || s.closed {
		return "", conflict("too many runs are open; end one first")
	}
	r := &run{id: "run-" + strconv.Itoa(len(s.runs)+1), runner: runner}
	s.runs[r.id] = r
	s.launch(r, prompt)
	return r.id, nil
}

// launch starts an agent process for r and gives it a prompt. It resumes the
// run's session if there is one. The caller holds s.mu.
func (s *Server) launch(r *run, prompt string) {
	s.setView(r, func(v *runView) { *v = runView{State: starting, Turns: v.Turns} })
	s.log(r, "prompt", prompt)
	s.work.Add(1)
	go func() {
		defer s.work.Done()
		ctx, cancel := context.WithTimeout(s.ctx, turnTimeout)
		defer cancel()
		client, err := adapters.Start(ctx, r.runner.Config, s.options.Fixture.Worktrees[0], func(e adapters.Event) { s.receive(r, e) })
		if err != nil {
			s.finish(r, "", err)
			return
		}
		s.mu.Lock()
		r.client, r.agent = client, client.Agent()
		session := r.session
		s.mu.Unlock()
		if session == "" {
			session, err = client.NewSession(ctx)
		} else {
			err = client.ResumeSession(ctx, session)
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

func (s *Server) prompt(r *run, prompt string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.view.State != ready {
		return conflict("the run is " + r.view.State + ", so it cannot take a prompt")
	}
	client := r.client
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
		r.client = nil
		s.setView(r, func(v *runView) { v.State, v.Cancelled = cancelled, how })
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
	r.client = nil
	s.setView(r, func(v *runView) { v.State = closed })
	s.mu.Unlock()
	client.Close() // may wait for updates, which need s.mu
	return nil
}

// finish records how a turn ended. An agent stays open only after a normal end.
func (s *Server) finish(r *run, stop string, err error) {
	view := runView{State: ready, StopReason: stop}
	if err != nil {
		// The run's own agent may still report an account that was signed out, so
		// ask a new one before blaming billing.
		if errors.Is(err, adapters.ErrBilling) && s.status(s.ctx, r.runner).State == "unauthenticated" {
			err = adapters.ErrAuthRequired
		}
		view = s.failure(err)
		s.mu.Lock()
		client := r.client
		s.mu.Unlock()
		if client != nil {
			// Closing waits for updates to be handled, which needs s.mu.
			client.Close()
			if d := strings.TrimSpace(client.Diagnostics()); d != "" && view.State == failed {
				s.log(r, "diagnostic", d)
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.view.State == stopping || r.view.State == cancelled {
		return // cancel reports the result
	}
	if err != nil {
		r.client = nil
	}
	s.setView(r, func(v *runView) {
		view.Turns = v.Turns
		*v = view
	})
}

// failure describes an error from an agent.
func (s *Server) failure(err error) runView {
	view := runView{State: failed, Error: s.redact.String(err.Error())}
	if errors.Is(err, adapters.ErrBilling) {
		view.State = blocked // the text says what was not proven
	}
	for _, known := range []error{adapters.ErrAuthRequired, adapters.ErrLimit} {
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
	s.mu.Unlock()
	if client == nil {
		return conflict("the run has no open agent")
	}
	return client.Answer(requestID, a)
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
	unknown := adapters.Status{State: "unknown"}
	if runner.Blocked != "" {
		return unknown
	}
	st := unknown
	err := s.withAgent(ctx, runner, func(ctx context.Context, c *adapters.Client) (err error) {
		st, err = c.Status(ctx)
		return err
	})
	if err != nil {
		return unknown
	}
	return adapters.Status{State: st.State, Label: s.redact.String(st.Label)}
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
