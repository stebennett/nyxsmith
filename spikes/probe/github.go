package probe

import (
	"context"
	"net/http"

	"github.com/stebennett/nyxsmith/spikes/ghcli"
)

// GitHub is the connection that the page shows. It has no sign-out, because that
// would revoke the token that the driver's own terminal uses.
type GitHub interface {
	Status(ctx context.Context) (ghcli.Status, error)
	SignIn(ctx context.Context, show func(ghcli.Prompt)) error
}

// githubSignIn is the sign-in in progress, or the result of the last one.
type githubSignIn struct {
	stop   context.CancelFunc // nil when none is in progress
	prompt *ghcli.Prompt
	err    string
}

func (s *Server) getGitHub(w http.ResponseWriter, r *http.Request) {
	view := struct {
		ghcli.Status
		SigningIn bool          `json:"signing_in"`
		Prompt    *ghcli.Prompt `json:"prompt,omitempty"`
		Error     string        `json:"error,omitempty"`
	}{Status: ghcli.Status{State: "blocked"}}
	if s.options.GitHub != nil {
		var err error
		if view.Status, err = s.options.GitHub.Status(r.Context()); err != nil {
			view.Status = ghcli.Status{State: ghcli.Unreachable}
		}
	}
	s.mu.Lock()
	view.SigningIn, view.Prompt, view.Error = s.github.stop != nil, s.github.prompt, s.github.err
	s.mu.Unlock()
	reply(w, http.StatusOK, view)
}

// postGitHubSignIn starts a sign-in. The page reads the code from getGitHub, so
// the code never enters the event log.
func (s *Server) postGitHubSignIn(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.options.GitHub == nil:
		s.result(w, 0, nil, conflict("GitHub is not set up"))
		return
	case s.github.stop != nil || s.closed:
		s.result(w, 0, nil, conflict("a GitHub sign-in is already in progress"))
		return
	}
	ctx, stop := context.WithCancel(s.ctx)
	s.github = githubSignIn{stop: stop}
	s.work.Go(func() {
		defer stop()
		err := s.options.GitHub.SignIn(ctx, func(p ghcli.Prompt) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.github.prompt = &p
		})
		text := "GitHub sign-in finished"
		s.mu.Lock()
		s.github = githubSignIn{}
		if err != nil {
			s.github.err = s.redact.String(err.Error())
			text = "GitHub sign-in failed: " + s.github.err
		}
		s.mu.Unlock()
		s.log(nil, "command", text)
	})
	s.result(w, http.StatusAccepted, map[string]string{"status": "accepted"}, nil)
}

func (s *Server) postGitHubCancel(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.github.stop == nil {
		s.result(w, 0, nil, conflict("no GitHub sign-in is in progress"))
		return
	}
	s.github.stop()
	s.result(w, http.StatusAccepted, map[string]string{"status": "accepted"}, nil)
}
