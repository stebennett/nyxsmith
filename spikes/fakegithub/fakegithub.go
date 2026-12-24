// Package fakegithub is a deterministic stand-in for the part of GitHub's REST
// API that the spikes use. It follows GitHub's documentation as read for F-02,
// so results from it are SIMULATED and never prove how GitHub behaves.
package fakegithub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stebennett/nyxsmith/spikes/gitcmd"
)

// firstID is far from the issue numbers so that code cannot confuse the two.
const firstID = 700_001

const maxBody = 1 << 20

// FaultKind says what goes wrong and when.
type FaultKind string

// The supported faults.
const (
	FailBefore   FaultKind = "fail_before"  // 502 and no effect
	DropBefore   FaultKind = "drop_before"  // the connection drops and there is no effect
	DropAfter    FaultKind = "drop_after"   // the effect happens, then the connection drops
	RateLimited  FaultKind = "rate_limited" // 403 with rate limit headers and no effect
	Unauthorized FaultKind = "unauthorized" // 401 and no effect
)

// Fault applies once, to the next request whose method matches and whose path
// ends with Suffix.
type Fault struct {
	Method string    `json:"method"`
	Suffix string    `json:"suffix"`
	Kind   FaultKind `json:"kind"`
}

// RepoConfig describes a repository. Git data lives in a local bare repository.
type RepoConfig struct {
	FullName      string `json:"full_name"`
	GitDir        string `json:"git_dir"`
	DefaultBranch string `json:"default_branch"`
	// RequiredCheck must succeed on the exact head before a merge into the
	// default branch, which must also be up to date (GitHub's strict mode).
	RequiredCheck string `json:"required_check"`
	// ReadOnly means that the account may not push.
	ReadOnly bool `json:"read_only"`
}

type repository struct {
	RepoConfig
	ID     int64             `json:"id"`
	Hidden bool              `json:"hidden"`
	Issues []*issue          `json:"issues"`
	Checks map[string]string `json:"checks"` // "sha name" to conclusion
}

type issue struct {
	ID          int64     `json:"id"`
	Title       string    `json:"title"`
	Body        string    `json:"body"`
	State       string    `json:"state"`
	StateReason string    `json:"state_reason"`
	Labels      []string  `json:"labels"`
	UpdatedAt   time.Time `json:"updated_at"`
	BlockedBy   []int64   `json:"blocked_by"`
	Pull        *pull     `json:"pull,omitempty"`
}

type pull struct {
	Head     string `json:"head"`
	Base     string `json:"base"`
	Draft    bool   `json:"draft"`
	Merged   bool   `json:"merged"`
	MergeSHA string `json:"merge_sha"`
}

type state struct {
	NextID int64                  `json:"next_id"`
	Repos  map[string]*repository `json:"repos"`
}

// Server is the fake. It handles one request at a time.
type Server struct {
	mu     sync.Mutex
	path   string
	token  string
	now    func() time.Time
	state  state
	faults []Fault
	// decision settles the next poll of a device sign-in.
	decision Decision
	mux      *http.ServeMux
}

// Open loads the state saved at path, or starts empty if there is none.
// Requests must carry token as a bearer token.
func Open(path, token string, now func() time.Time) (*Server, error) {
	s := &Server{path: path, token: token, now: now, mux: http.NewServeMux(),
		state: state{NextID: firstID, Repos: map[string]*repository{}}}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("read fake GitHub state: %w", err)
	default:
		if err := json.Unmarshal(b, &s.state); err != nil {
			return nil, fmt.Errorf("decode fake GitHub state: %w", err)
		}
	}
	s.routes()
	return s, nil
}

// AddRepo registers a repository.
func (s *Server) AddRepo(c RepoConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Repos[c.FullName] != nil {
		return fmt.Errorf("repository %s already exists", c.FullName)
	}
	s.state.Repos[c.FullName] = &repository{RepoConfig: c, ID: s.newID(), Checks: map[string]string{}}
	return s.save()
}

// Hide makes a repository unreadable, as if the account had lost access to it.
func (s *Server) Hide(repo string, hidden bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.state.Repos[repo]
	if r == nil {
		return fmt.Errorf("unknown repository %s", repo)
	}
	r.Hidden = hidden
	return s.save()
}

// SetCheck records the result of a CI check for one commit.
func (s *Server) SetCheck(repo, sha, name, conclusion string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.state.Repos[repo]
	if r == nil {
		return fmt.Errorf("unknown repository %s", repo)
	}
	r.Checks[sha+" "+name] = conclusion
	return s.save()
}

// Inject queues a fault.
func (s *Server) Inject(f Fault) error {
	if !slices.Contains([]FaultKind{FailBefore, DropBefore, DropAfter, RateLimited, Unauthorized}, f.Kind) {
		return fmt.Errorf("unknown fault %q", f.Kind)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults = append(s.faults, f)
	return nil
}

func (s *Server) newID() int64 {
	id := s.state.NextID
	s.state.NextID++
	return id
}

// save replaces the state file in one step, so a crash cannot truncate it.
func (s *Server) save() error {
	b, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("save fake GitHub state: %w", err)
	}
	return os.Rename(tmp, filepath.Clean(s.path))
}

func (s *Server) takeFault(r *http.Request) FaultKind {
	for i, f := range s.faults {
		if f.Method == r.Method && strings.HasSuffix(r.URL.Path, f.Suffix) {
			s.faults = slices.Delete(s.faults, i, i+1)
			return f.Kind
		}
	}
	return ""
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.signIn(w, r) {
		return
	}
	next := s.mux.ServeHTTP
	if strings.Contains(r.URL.Path, ".git/") {
		next = s.git
		w.Header().Set("WWW-Authenticate", `Basic realm="GitHub"`) // makes Git ask its credential helper
	}
	if !s.authorised(r) {
		fail(w, http.StatusUnauthorized, "Bad credentials")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	switch s.takeFault(r) {
	case FailBefore:
		fail(w, http.StatusBadGateway, "Injected failure")
	case Unauthorized:
		fail(w, http.StatusUnauthorized, "Bad credentials")
	case RateLimited:
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(s.now().Add(time.Minute).Unix(), 10))
		fail(w, http.StatusForbidden, "API rate limit exceeded")
	case DropBefore:
		panic(http.ErrAbortHandler)
	case DropAfter:
		next(&discard{header: http.Header{}}, r)
		panic(http.ErrAbortHandler) // makes net/http close the connection without a reply
	default:
		next(w, r)
	}
}

// discard is a ResponseWriter for a reply that the client never receives.
type discard struct{ header http.Header }

func (d *discard) Header() http.Header         { return d.header }
func (d *discard) Write(b []byte) (int, error) { return len(b), nil }
func (d *discard) WriteHeader(int)             {}

// result is a handler's reply: a status and a value to encode.
type result struct {
	status int
	body   any
}

func problem(status int, format string, args ...any) result {
	return result{status, map[string]any{"message": fmt.Sprintf(format, args...)}}
}

func fail(w http.ResponseWriter, status int, message string) {
	write(w, problem(status, "%s", message))
}

func write(w http.ResponseWriter, res result) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(res.body); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(res.status)
	_, _ = w.Write(buf.Bytes()) // the client may already have gone
}

// etag identifies a reply by its content.
func etag(body any, link string) (string, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`"%x"`, sha256.Sum256(append(b, link...))), nil
}

type repoHandler func(w http.ResponseWriter, r *http.Request, repo *repository) result

func (s *Server) routes() {
	handle := func(pattern string, h repoHandler) {
		method, path, _ := strings.Cut(pattern, " ")
		s.mux.HandleFunc(method+" /repos/{owner}/{name}"+path, func(w http.ResponseWriter, r *http.Request) {
			repo := s.state.Repos[r.PathValue("owner")+"/"+r.PathValue("name")]
			if repo == nil || repo.Hidden {
				fail(w, http.StatusNotFound, "Not Found")
				return
			}
			res := h(w, r, repo)
			if r.Method != http.MethodGet && res.status < 300 {
				if err := s.save(); err != nil {
					res = problem(http.StatusInternalServerError, "%v", err)
				}
			}
			if r.Method == http.MethodGet && res.status == http.StatusOK {
				tag, err := etag(res.body, w.Header().Get("Link"))
				if err != nil {
					fail(w, http.StatusInternalServerError, err.Error())
					return
				}
				w.Header().Set("ETag", tag)
				if r.Header.Get("If-None-Match") == tag {
					w.WriteHeader(http.StatusNotModified)
					return
				}
			}
			write(w, res)
		})
	}
	handle("GET ", s.getRepo)
	handle("GET /issues", s.listIssues)
	handle("POST /issues", s.createIssue)
	handle("GET /issues/{number}", withIssue(s.getIssue))
	handle("PATCH /issues/{number}", withIssue(s.updateIssue))
	handle("GET /issues/{number}/dependencies/blocked_by", s.listBlockedBy)
	handle("POST /issues/{number}/dependencies/blocked_by", withIssue(s.addBlockedBy))
	handle("DELETE /issues/{number}/dependencies/blocked_by/{id}", withIssue(s.removeBlockedBy))
	handle("GET /issues/{number}/dependencies/blocking", s.listBlocking)
	handle("POST /pulls", s.createPull)
	handle("GET /pulls/{number}", withPull(s.getPull))
	handle("PATCH /pulls/{number}", withPull(s.updatePull))
	handle("PUT /pulls/{number}/merge", withPull(s.merge))
	handle("GET /commits/{sha}/check-runs", s.listChecks)
	s.mux.HandleFunc("POST /graphql", s.graphql)
	s.mux.HandleFunc("GET /{$}", s.viewer) // the CLI reads its token's scopes here
}

type issueHandler func(r *http.Request, repo *repository, number int, it *issue) result

func withIssue(h issueHandler) repoHandler {
	return func(_ http.ResponseWriter, r *http.Request, repo *repository) result {
		n, err := strconv.Atoi(r.PathValue("number"))
		if err != nil || n < 1 || n > len(repo.Issues) {
			return problem(http.StatusNotFound, "Not Found")
		}
		return h(r, repo, n, repo.Issues[n-1])
	}
}

func withPull(h issueHandler) repoHandler {
	return withIssue(func(r *http.Request, repo *repository, number int, it *issue) result {
		if it.Pull == nil {
			return problem(http.StatusNotFound, "Not Found")
		}
		return h(r, repo, number, it)
	})
}

func decode(r *http.Request, into any) error {
	if err := json.NewDecoder(r.Body).Decode(into); err != nil {
		return fmt.Errorf("Problems parsing JSON: %w", err)
	}
	return nil
}

func (s *Server) getRepo(_ http.ResponseWriter, _ *http.Request, repo *repository) result {
	return result{http.StatusOK, map[string]any{
		"id": repo.ID, "full_name": repo.FullName, "default_branch": repo.DefaultBranch,
		"permissions": map[string]any{"push": !repo.ReadOnly},
	}}
}

// issueJSON counts every blocker in total_blocked_by and the open ones in
// blocked_by. GitHub documents the fields but not their meaning, nor whether
// they count blockers that the caller cannot read; this fake assumes they do.
func (s *Server) issueJSON(repo *repository, it *issue, number int) map[string]any {
	labels := make([]map[string]any, 0, len(it.Labels))
	for _, l := range it.Labels {
		labels = append(labels, map[string]any{"name": l})
	}
	out := map[string]any{
		"id": it.ID, "number": number, "title": it.Title, "body": it.Body, "state": it.State,
		"state_reason": nil, "labels": labels, "updated_at": it.UpdatedAt.UTC().Format(time.RFC3339),
	}
	open := 0
	s.eachIssue(func(_ *repository, _ int, other *issue) {
		if other.State == "open" && slices.Contains(it.BlockedBy, other.ID) {
			open++
		}
	})
	out["repository_url"] = "https://api.github.com/repos/" + repo.FullName
	out["issue_dependencies_summary"] = map[string]any{"blocked_by": open, "total_blocked_by": len(it.BlockedBy)}
	if it.StateReason != "" {
		out["state_reason"] = it.StateReason
	}
	if it.Pull != nil {
		out["pull_request"] = map[string]any{"merged": it.Pull.Merged}
	}
	return out
}

// listIssues includes pull requests, as GitHub does.
func (s *Server) listIssues(w http.ResponseWriter, r *http.Request, repo *repository) result {
	q := r.URL.Query()
	want := q.Get("state")
	if want == "" {
		want = "open"
	}
	all := []map[string]any{}
	var since time.Time
	if v := q.Get("since"); v != "" {
		var err error
		if since, err = time.Parse(time.RFC3339, v); err != nil {
			return problem(http.StatusUnprocessableEntity, "invalid since")
		}
	}
	for i := len(repo.Issues) - 1; i >= 0; i-- { // newest first
		if it := repo.Issues[i]; (want == "all" || it.State == want) && !it.UpdatedAt.Before(since) {
			all = append(all, s.issueJSON(repo, it, i+1))
		}
	}
	if q.Get("direction") == "asc" {
		slices.Reverse(all)
	}
	return paged(w, r, all)
}

// paged returns one page and links to the next one.
func paged(w http.ResponseWriter, r *http.Request, all []map[string]any) result {
	q := r.URL.Query()
	number := func(key string, fallback int) int {
		if n, err := strconv.Atoi(q.Get(key)); err == nil && n > 0 {
			return n
		}
		return fallback
	}
	page, size := number("page", 1), min(number("per_page", 30), 100)
	start := min((page-1)*size, len(all))
	end := min(start+size, len(all))
	if end < len(all) {
		q.Set("page", strconv.Itoa(page+1))
		w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?%s>; rel="next"`, r.Host, r.URL.Path, q.Encode()))
	}
	return result{http.StatusOK, all[start:end]}
}

type issueInput struct {
	Title       *string   `json:"title"`
	Body        *string   `json:"body"`
	State       *string   `json:"state"`
	StateReason *string   `json:"state_reason"`
	Labels      *[]string `json:"labels"`
}

// apply changes only the fields that are present.
func (in issueInput) apply(it *issue, now time.Time) error {
	if in.Title != nil && strings.TrimSpace(*in.Title) == "" {
		return errors.New("title is required")
	}
	if in.State != nil && *in.State != "open" && *in.State != "closed" {
		return errors.New("state must be open or closed")
	}
	set := func(to *string, from *string) {
		if from != nil {
			*to = *from
		}
	}
	set(&it.Title, in.Title)
	set(&it.Body, in.Body)
	if in.State != nil && *in.State != it.State {
		it.State = *in.State
		it.StateReason = map[string]string{"closed": "completed", "open": "reopened"}[it.State]
	}
	set(&it.StateReason, in.StateReason)
	if in.Labels != nil {
		it.Labels = *in.Labels
	}
	it.UpdatedAt = now
	return nil
}

func (s *Server) createIssue(_ http.ResponseWriter, r *http.Request, repo *repository) result {
	var in issueInput
	if err := decode(r, &in); err != nil {
		return problem(http.StatusBadRequest, "%v", err)
	}
	if in.Title == nil {
		return problem(http.StatusUnprocessableEntity, "title is required")
	}
	it := &issue{State: "open"}
	in.State, in.StateReason = nil, nil
	if err := in.apply(it, s.now()); err != nil {
		return problem(http.StatusUnprocessableEntity, "%v", err)
	}
	return result{http.StatusCreated, s.issueJSON(repo, it, s.add(repo, it))}
}

func (s *Server) add(repo *repository, it *issue) int {
	it.ID = s.newID()
	repo.Issues = append(repo.Issues, it)
	return len(repo.Issues)
}

func (s *Server) getIssue(_ *http.Request, repo *repository, number int, it *issue) result {
	return result{http.StatusOK, s.issueJSON(repo, it, number)}
}

func (s *Server) updateIssue(r *http.Request, repo *repository, number int, it *issue) result {
	var in issueInput
	if err := decode(r, &in); err != nil {
		return problem(http.StatusBadRequest, "%v", err)
	}
	if err := in.apply(it, s.now()); err != nil {
		return problem(http.StatusUnprocessableEntity, "%v", err)
	}
	return result{http.StatusOK, s.issueJSON(repo, it, number)}
}

// eachIssue visits every issue in a fixed order.
func (s *Server) eachIssue(visit func(repo *repository, number int, it *issue)) {
	for _, name := range slices.Sorted(maps.Keys(s.state.Repos)) {
		for i, it := range s.state.Repos[name].Issues {
			visit(s.state.Repos[name], i+1, it)
		}
	}
}

// listRelated lists the issues that keep accepts, leaving out hidden ones.
func (s *Server) listRelated(w http.ResponseWriter, r *http.Request, repo *repository, keep func(it, other *issue) bool) result {
	return withIssue(func(_ *http.Request, _ *repository, _ int, it *issue) result {
		out := []map[string]any{}
		s.eachIssue(func(in *repository, number int, other *issue) {
			if !in.Hidden && keep(it, other) {
				out = append(out, s.issueJSON(in, other, number))
			}
		})
		return paged(w, r, out)
	})(w, r, repo)
}

func (s *Server) listBlockedBy(w http.ResponseWriter, r *http.Request, repo *repository) result {
	return s.listRelated(w, r, repo, func(it, other *issue) bool { return slices.Contains(it.BlockedBy, other.ID) })
}

func (s *Server) listBlocking(w http.ResponseWriter, r *http.Request, repo *repository) result {
	return s.listRelated(w, r, repo, func(it, other *issue) bool { return slices.Contains(other.BlockedBy, it.ID) })
}

// addBlockedBy accepts cycles. GitHub's documentation does not say whether it
// rejects them, so callers must detect cycles themselves.
func (s *Server) addBlockedBy(r *http.Request, repo *repository, number int, it *issue) result {
	var in struct {
		IssueID int64 `json:"issue_id"`
	}
	if err := decode(r, &in); err != nil {
		return problem(http.StatusBadRequest, "%v", err)
	}
	found := false
	s.eachIssue(func(where *repository, _ int, other *issue) { found = found || !where.Hidden && other.ID == in.IssueID })
	if !found {
		return problem(http.StatusNotFound, "Not Found")
	}
	if in.IssueID == it.ID || slices.Contains(it.BlockedBy, in.IssueID) {
		return problem(http.StatusUnprocessableEntity, "Validation Failed")
	}
	it.BlockedBy = append(it.BlockedBy, in.IssueID)
	return result{http.StatusCreated, s.issueJSON(repo, it, number)}
}

func (s *Server) removeBlockedBy(r *http.Request, repo *repository, number int, it *issue) result {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	i := slices.Index(it.BlockedBy, id)
	if err != nil || i < 0 {
		return problem(http.StatusNotFound, "Not Found")
	}
	it.BlockedBy = slices.Delete(it.BlockedBy, i, i+1)
	return result{http.StatusOK, s.issueJSON(repo, it, number)}
}

func (repo *repository) revision(ctx context.Context, branch string) (string, error) {
	return gitcmd.Run(ctx, repo.GitDir, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
}

func nodeID(it *issue) string { return "PR_" + strconv.FormatInt(it.ID, 10) }

func (s *Server) pullJSON(ctx context.Context, repo *repository, it *issue, number int) map[string]any {
	ref := func(branch string) map[string]any {
		sha, _ := repo.revision(ctx, branch) // empty once the branch is deleted
		return map[string]any{"ref": branch, "sha": sha}
	}
	out := s.issueJSON(repo, it, number)
	delete(out, "pull_request")
	out["node_id"], out["draft"], out["merged"] = nodeID(it), it.Pull.Draft, it.Pull.Merged
	out["head"], out["base"], out["merge_commit_sha"] = ref(it.Pull.Head), ref(it.Pull.Base), it.Pull.MergeSHA
	return out
}

func (s *Server) createPull(_ http.ResponseWriter, r *http.Request, repo *repository) result {
	var in struct {
		Title, Body, Head, Base string
		Draft                   bool
	}
	if err := decode(r, &in); err != nil {
		return problem(http.StatusBadRequest, "%v", err)
	}
	head, errHead := repo.revision(r.Context(), in.Head)
	base, errBase := repo.revision(r.Context(), in.Base)
	if in.Title == "" || errHead != nil || errBase != nil || head == base {
		return problem(http.StatusUnprocessableEntity, "Validation Failed")
	}
	for _, it := range repo.Issues {
		if p := it.Pull; p != nil && it.State == "open" && p.Head == in.Head && p.Base == in.Base {
			return problem(http.StatusUnprocessableEntity, "A pull request already exists for %s", in.Head)
		}
	}
	it := &issue{Title: in.Title, Body: in.Body, State: "open", UpdatedAt: s.now(),
		Pull: &pull{Head: in.Head, Base: in.Base, Draft: in.Draft}}
	return result{http.StatusCreated, s.pullJSON(r.Context(), repo, it, s.add(repo, it))}
}

func (s *Server) getPull(r *http.Request, repo *repository, number int, it *issue) result {
	return result{http.StatusOK, s.pullJSON(r.Context(), repo, it, number)}
}

func (s *Server) updatePull(r *http.Request, repo *repository, number int, it *issue) result {
	var in struct {
		Base *string `json:"base"`
	}
	if err := decode(r, &in); err != nil {
		return problem(http.StatusBadRequest, "%v", err)
	}
	if in.Base != nil {
		if _, err := repo.revision(r.Context(), *in.Base); err != nil || it.State != "open" {
			return problem(http.StatusUnprocessableEntity, "Validation Failed")
		}
		it.Pull.Base = *in.Base
		it.UpdatedAt = s.now()
	}
	return result{http.StatusOK, s.pullJSON(r.Context(), repo, it, number)}
}

// graphql supports only markPullRequestReadyForReview, which has no REST form,
// and the query that the CLI sends after a sign-in.
func (s *Server) graphql(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Query     string            `json:"query"`
		Variables map[string]string `json:"variables"`
	}
	err := decode(r, &in)
	if err == nil && strings.Contains(in.Query, "viewer{login}") {
		write(w, result{http.StatusOK, map[string]any{"data": map[string]any{"viewer": map[string]any{"login": Login}}}})
		return
	}
	if err != nil || !strings.Contains(in.Query, "markPullRequestReadyForReview") {
		fail(w, http.StatusBadRequest, "Unsupported query")
		return
	}
	for _, repo := range s.state.Repos {
		for _, it := range repo.Issues {
			if it.Pull != nil && nodeID(it) == in.Variables["id"] {
				it.Pull.Draft = false
				if err := s.save(); err != nil {
					fail(w, http.StatusInternalServerError, err.Error())
					return
				}
				write(w, result{http.StatusOK, map[string]any{"data": map[string]any{}}})
				return
			}
		}
	}
	// GraphQL reports errors with status 200.
	write(w, result{http.StatusOK, map[string]any{"errors": []map[string]any{{"message": "Could not resolve to a node"}}}})
}

func (s *Server) listChecks(_ http.ResponseWriter, r *http.Request, repo *repository) result {
	runs := []map[string]any{}
	for key, conclusion := range repo.Checks {
		if sha, name, _ := strings.Cut(key, " "); sha == r.PathValue("sha") {
			runs = append(runs, map[string]any{"name": name, "head_sha": sha, "status": "completed", "conclusion": conclusion})
		}
	}
	slices.SortFunc(runs, func(a, b map[string]any) int { return strings.Compare(a["name"].(string), b["name"].(string)) })
	return result{http.StatusOK, map[string]any{"total_count": len(runs), "check_runs": runs}}
}

// merge squashes the pull request. Only squash is allowed, the product default.
func (s *Server) merge(r *http.Request, repo *repository, _ int, it *issue) result {
	var in struct {
		SHA    string `json:"sha"`
		Method string `json:"merge_method"`
	}
	if err := decode(r, &in); err != nil {
		return problem(http.StatusBadRequest, "%v", err)
	}
	ctx, p := r.Context(), it.Pull
	head, errHead := repo.revision(ctx, p.Head)
	base, errBase := repo.revision(ctx, p.Base)
	switch {
	case it.State != "open" || errHead != nil || errBase != nil:
		return problem(http.StatusMethodNotAllowed, "Pull Request is not mergeable")
	case p.Draft:
		return problem(http.StatusMethodNotAllowed, "Pull Request is still a draft")
	case in.SHA != "" && in.SHA != head:
		return problem(http.StatusConflict, "Head branch was modified. Review and try the merge again.")
	case in.Method != "squash":
		return problem(http.StatusMethodNotAllowed, "Only squash merges are allowed on this repository")
	}
	if p.Base == repo.DefaultBranch && repo.RequiredCheck != "" {
		if repo.Checks[head+" "+repo.RequiredCheck] != "success" {
			return problem(http.StatusMethodNotAllowed, "Required status check %q is not successful", repo.RequiredCheck)
		}
		if _, err := gitcmd.Run(ctx, repo.GitDir, "merge-base", "--is-ancestor", base, head); err != nil {
			return problem(http.StatusMethodNotAllowed, "Head branch is not up to date with the base branch")
		}
	}
	tree, err := gitcmd.Run(ctx, repo.GitDir, "merge-tree", "--write-tree", base, head)
	if err != nil {
		return problem(http.StatusMethodNotAllowed, "Pull Request is not mergeable")
	}
	sha, err := gitcmd.Run(ctx, repo.GitDir, "commit-tree", tree, "-p", base, "-m", it.Title)
	if err != nil {
		return problem(http.StatusInternalServerError, "%v", err)
	}
	if _, err := gitcmd.Run(ctx, repo.GitDir, "update-ref", "refs/heads/"+p.Base, sha, base); err != nil {
		return problem(http.StatusMethodNotAllowed, "Base branch was modified. Review and try the merge again.")
	}
	p.Merged, p.MergeSHA, it.State, it.UpdatedAt = true, sha, "closed", s.now()
	return result{http.StatusOK, map[string]any{"sha": sha, "merged": true, "message": "Pull Request successfully merged"}}
}
