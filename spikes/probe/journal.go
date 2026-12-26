package probe

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/stebennett/nyxsmith/spikes/adapters"
	"github.com/stebennett/nyxsmith/spikes/gateway"
	"github.com/stebennett/nyxsmith/spikes/isolation"
)

// journal keeps the runs in files, so that a restarted probe can tell the truth
// about them. P0-09 tests the real design, which uses SQLite.
type journal struct {
	dir  string
	lock *os.File
}

func openJournal(dir string) (*journal, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.Join(fmt.Errorf("this fixture is in use by another probe: %w", err), lock.Close())
	}
	return &journal{dir, lock}, nil
}

// read fills v from a file. A missing file leaves v as it is.
func (j *journal) read(name string, v any) error {
	b, err := os.ReadFile(filepath.Join(j.dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = json.Unmarshal(b, v)
	}
	if err != nil {
		return fmt.Errorf("saved runs: %w", err)
	}
	return nil
}

// write replaces a file in one step, so that a crash leaves the old or the new one.
func (j *journal) write(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	path := filepath.Join(j.dir, name)
	f, err := os.OpenFile(path+".new", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

const (
	runsFile    = "runs.json"
	gatewayFile = "gateway.json"
)

// savedRun is what a restarted probe needs. Prompts are redacted.
type savedRun struct {
	ID        string             `json:"id"`
	Runner    string             `json:"runner"`
	Role      gateway.Role       `json:"role,omitempty"`
	Unit      string             `json:"unit,omitempty"`
	Agent     string             `json:"agent,omitempty"` // name and version
	Session   string             `json:"session,omitempty"`
	Attempt   int                `json:"attempt"`
	Prompts   []string           `json:"prompts"`
	Processes []adapters.Process `json:"processes,omitempty"`
	View      runView            `json:"view"`
}

// save writes every run. The caller holds s.mu. After a failure no new agent
// starts, because a crash could then lose it.
func (s *Server) save() error {
	var all []savedRun
	for _, r := range s.order {
		all = append(all, savedRun{r.id, r.runner.Name, r.role, r.work.Unit, r.agent, r.session, r.attempt, r.prompts, r.processes, r.view})
	}
	s.saveErr = s.journal.write(runsFile, all)
	return s.saveErr
}

// restore loads the runs of an earlier probe, ends what it left running and
// says how each run stands.
func (s *Server) restore() error {
	var state gateway.State
	var saved []savedRun
	if err := errors.Join(s.journal.read(gatewayFile, &state), s.journal.read(runsFile, &saved)); err != nil {
		return err
	}
	s.options.Gateway.Restore(state)
	s.options.Gateway.Save = func(state gateway.State) error { return s.journal.write(gatewayFile, state) }
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range saved {
		adapters.EndProcesses(v.Processes)
		r := &run{id: v.ID, runner: Runner{Config: adapters.Config{Name: v.Runner}, Blocked: "not set up"}, role: v.Role,
			work: isolation.Workspace{Unit: v.Unit}, agent: v.Agent, session: v.Session, attempt: v.Attempt, prompts: v.Prompts, view: v.View}
		for _, known := range s.options.Runners {
			if known.Name == v.Runner {
				r.runner = known
			}
		}
		for _, w := range s.options.Workspaces {
			if w.Unit == v.Unit {
				r.work = w
			}
		}
		s.runs[r.id], s.order = r, append(s.order, r)
		s.setView(r, func(view *runView) {
			switch view.State {
			case starting, running, stopping:
				view.State, view.Error = interrupted, "the probe stopped during this turn"
			case ready:
				view.State = closed
			case waiting: // the agent has gone, so only a question kept by the gateway is still open
				view.State, view.Request = interrupted, nil
			}
			s.settle(r, view)
		})
		if r.view.State == completed {
			s.showResult(r)
		}
	}
	return s.saveErr
}

// settle shows a run's accepted result or open question, which outlast its
// agent. It reports whether there was one. The caller holds s.mu.
func (s *Server) settle(r *run, view *runView) bool {
	if r.role == "" {
		return false
	}
	if o := s.options.Gateway.Result(r.id); o != nil {
		view.State, view.Result, view.Request, view.Error, view.Reason = completed, &resultView{o.ID, o.Tool}, nil, "", ""
		return true
	}
	if q := s.options.Gateway.Pending(r.id); q != nil {
		view.State, view.Error, view.Reason = waiting, "", ""
		view.Request = &adapters.Request{ID: q.ID, Text: s.redact.String(cmp.Or(q.Topic, "Question") + ": " + q.Text),
			Fields: []adapters.Field{{Name: answerField, Title: "Answer", Required: true}}}
		return true
	}
	return false
}
