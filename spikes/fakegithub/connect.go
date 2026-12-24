package fakegithub

import (
	"crypto/rand"
	"crypto/subtle"
	"net/http"
	"net/http/cgi"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// Login is the account that signs in to the fake.
const Login = "fixture-driver"

// Decision is what the person does on the device sign-in page.
type Decision string

// The possible decisions. The fake keeps saying "pending" until there is one.
const (
	Approved Decision = "approved"
	Denied   Decision = "access_denied"
	TimedOut Decision = "expired_token"
)

// Decide settles the next poll of a device sign-in.
func (s *Server) Decide(d Decision) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.decision = d
}

// Revoke makes the current token invalid.
func (s *Server) Revoke() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = rand.Text()
}

// Token returns the token that requests must carry now.
func (s *Server) Token() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token
}

// authorised accepts the token in each form that the GitHub CLI and Git use.
func (s *Server) authorised(r *http.Request) bool {
	_, got, ok := r.BasicAuth()
	if !ok {
		scheme, value, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		if !strings.EqualFold(scheme, "bearer") && !strings.EqualFold(scheme, "token") {
			return false
		}
		got = value
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

// signIn serves the requests of the device flow, which carry no token.
func (s *Server) signIn(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/login/device/code":
		write(w, result{http.StatusOK, map[string]any{"device_code": "device", "user_code": "FAKE-1234",
			"verification_uri": "http://github.localhost/login/device", "expires_in": 60, "interval": 1}})
	case r.Method == http.MethodPost && r.URL.Path == "/login/oauth/access_token":
		body := map[string]any{"error": "authorization_pending"} // GitHub reports these with status 200
		switch s.decision {
		case Approved:
			s.token = "gho_" + rand.Text()
			body = map[string]any{"access_token": s.token, "token_type": "bearer", "scope": "repo,read:org,gist"}
		case Denied, TimedOut:
			body["error"] = s.decision
		}
		s.decision = ""
		write(w, result{http.StatusOK, body})
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/applications/"):
		s.token = rand.Text()
		w.WriteHeader(http.StatusNoContent)
	default:
		return false
	}
	return true
}

func (s *Server) viewer(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("X-Oauth-Scopes", "repo, read:org, gist")
	write(w, result{http.StatusOK, map[string]any{"login": Login}})
}

// gitProgram finds the server side of Git's HTTP protocol.
var gitProgram = sync.OnceValues(func() (string, error) {
	out, err := exec.Command("git", "--exec-path").Output()
	return filepath.Join(strings.TrimSpace(string(out)), "git-http-backend"), err
})

// git serves fetches and pushes at /owner/name.git, as GitHub does.
func (s *Server) git(w http.ResponseWriter, r *http.Request) {
	name, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), ".git/")
	repo := s.state.Repos[name]
	program, err := gitProgram()
	if repo == nil || repo.Hidden || err != nil {
		fail(w, http.StatusNotFound, "Not Found")
		return
	}
	h := cgi.Handler{Path: program, Root: "/" + name + ".git", Env: []string{
		"GIT_PROJECT_ROOT=" + repo.GitDir, "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=" + Login,
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
	}}
	h.ServeHTTP(w, r)
}
