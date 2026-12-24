// Package issues is a spike of the GitHub Issues backlog for P0-06. It imports
// issues and dependencies, writes edits through to GitHub and settles writes
// whose outcome is unknown. Nothing in it is safe for concurrent use: GitHub
// asks clients to send requests one at a time.
package issues

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	apiVersion   = "2026-03-10"
	maxReply     = 10 << 20
	maxPages     = 1000
	defaultPause = time.Minute // GitHub's minimum wait when it gives no time
)

// CallError is a request that did not succeed.
type CallError struct {
	Status int // 0 if there was no reply
	// Uncertain means that a write may have taken effect.
	Uncertain bool
	RetryAt   time.Time // zero unless rate limited
	Reason    string
}

func (e *CallError) Error() string {
	s := "GitHub: " + e.Reason
	if e.Status != 0 {
		s += fmt.Sprintf(" (status %d)", e.Status)
	}
	if e.Uncertain {
		s += "; the write may have taken effect"
	}
	return s
}

func uncertain(err error) bool {
	var ce *CallError
	return errors.As(err, &ce) && ce.Uncertain
}

type cached struct {
	etag, next string
	body       []byte
}

// Client calls GitHub's REST API on one host.
type Client struct {
	base    *url.URL
	token   string
	now     func() time.Time
	http    *http.Client
	retryAt time.Time
	cache   map[string]cached // by path and query
}

// NewClient returns a client for the API at base, which must use HTTPS unless
// it is on this machine.
func NewClient(base, token string, now func() time.Time) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("parse API address: %w", err)
	}
	if u.Scheme != "https" && u.Hostname() != "127.0.0.1" || strings.Trim(u.Path, "/") != "" {
		return nil, fmt.Errorf("unsupported API address %q", base)
	}
	return &Client{base: u, token: token, now: now, cache: map[string]cached{}, http: &http.Client{
		Timeout: 30 * time.Second,
		// Go resends a redirected POST as a GET, which would look like success.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// do sends one request, decodes the reply into into and returns the path of the
// next page, if any. path is relative to the host.
func (c *Client) do(ctx context.Context, method, path string, body, into any) (string, error) {
	if c.now().Before(c.retryAt) {
		return "", &CallError{RetryAt: c.retryAt, Reason: "rate limited until " + c.retryAt.UTC().Format(time.RFC3339)}
	}
	write := method != http.MethodGet
	var payload io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return "", fmt.Errorf("encode request: %w", err)
		}
		payload = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base.Scheme+"://"+c.base.Host+path, payload)
	if err != nil {
		return "", fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	old, known := c.cache[path]
	if known && !write {
		req.Header.Set("If-None-Match", old.etag)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return "", &CallError{Uncertain: write, Reason: err.Error()}
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxReply+1))
	if err != nil || len(b) > maxReply {
		return "", &CallError{Status: res.StatusCode, Uncertain: write, Reason: "incomplete or oversized reply"}
	}
	switch {
	case res.StatusCode == http.StatusNotModified && known && !write:
		return old.next, decode(old.body, into, false)
	case res.StatusCode >= 500:
		return "", &CallError{Status: res.StatusCode, Uncertain: write, Reason: "server error"}
	case res.StatusCode >= 400:
		c.retryAt = c.pause(res, b)
		reason := "request refused"
		if !c.retryAt.IsZero() {
			reason = "rate limited"
		}
		return "", &CallError{Status: res.StatusCode, RetryAt: c.retryAt, Reason: reason}
	case res.StatusCode >= 300:
		return "", &CallError{Status: res.StatusCode, Reason: "the repository or issue has moved"}
	}
	next, err := c.next(res.Header.Get("Link"))
	if err != nil {
		return "", err
	}
	if err := decode(b, into, write); err != nil {
		return "", err
	}
	if tag := res.Header.Get("ETag"); tag != "" && !write {
		c.cache[path] = cached{etag: tag, next: next, body: b}
	}
	return next, nil
}

func decode(b []byte, into any, write bool) error {
	if into == nil {
		return nil
	}
	if err := json.Unmarshal(b, into); err != nil {
		return &CallError{Uncertain: write, Reason: "unreadable reply"}
	}
	return nil
}

// pause returns when requests may start again, or zero if a refusal was not
// about a rate limit.
func (c *Client) pause(res *http.Response, body []byte) time.Time {
	if res.StatusCode != http.StatusForbidden && res.StatusCode != http.StatusTooManyRequests {
		return time.Time{}
	}
	if n, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil {
		return c.now().Add(time.Duration(n) * time.Second)
	}
	if res.Header.Get("X-RateLimit-Remaining") == "0" {
		if n, err := strconv.ParseInt(res.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			return time.Unix(n, 0)
		}
	}
	if res.StatusCode == http.StatusTooManyRequests || bytes.Contains(bytes.ToLower(body), []byte("rate limit")) {
		return c.now().Add(defaultPause)
	}
	return time.Time{}
}

var nextLink = regexp.MustCompile(`<([^>]*)>;\s*rel="next"`)

// next returns the path in a Link header. It refuses another host, which would
// receive the token.
func (c *Client) next(link string) (string, error) {
	m := nextLink.FindStringSubmatch(link)
	if m == nil {
		return "", nil
	}
	u, err := url.Parse(m[1])
	if err != nil || u.Scheme != c.base.Scheme || u.Host != c.base.Host {
		return "", &CallError{Reason: "the next page is on another host"}
	}
	return u.RequestURI(), nil
}

// Issue is an issue as GitHub reported it.
type Issue struct {
	ID        int64 // stable, unlike the repository name and number
	Number    int
	Repo      string
	Title     string
	Body      string
	State     string
	Reason    string
	Labels    []string // sorted
	UpdatedAt time.Time
	Blockers  int // how many issues block this one, or -1 if GitHub did not say
	Pull      bool
}

// UnmarshalJSON implements json.Unmarshaler.
func (i *Issue) UnmarshalJSON(b []byte) error {
	var in struct {
		ID          int64
		Number      int
		Title       string
		Body        *string
		State       string
		StateReason *string           `json:"state_reason"`
		RepoURL     string            `json:"repository_url"`
		Labels      []json.RawMessage `json:"labels"`
		UpdatedAt   time.Time         `json:"updated_at"`
		Pull        json.RawMessage   `json:"pull_request"`
		Summary     *struct {
			Total int `json:"total_blocked_by"`
		} `json:"issue_dependencies_summary"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}
	if in.ID == 0 || in.Number == 0 {
		return errors.New("issue has no identity")
	}
	*i = Issue{ID: in.ID, Number: in.Number, Title: in.Title, State: in.State, UpdatedAt: in.UpdatedAt,
		Blockers: -1, Pull: len(in.Pull) > 0 && string(in.Pull) != "null"}
	_, i.Repo, _ = strings.Cut(in.RepoURL, "/repos/")
	if in.Body != nil {
		i.Body = *in.Body
	}
	if in.StateReason != nil {
		i.Reason = *in.StateReason
	}
	if in.Summary != nil {
		i.Blockers = in.Summary.Total
	}
	for _, raw := range in.Labels { // GitHub documents both strings and objects
		var l struct{ Name string }
		if json.Unmarshal(raw, &l.Name) != nil {
			if err := json.Unmarshal(raw, &l); err != nil {
				return err
			}
		}
		i.Labels = append(i.Labels, l.Name)
	}
	slices.Sort(i.Labels)
	return nil
}

// list reads every page.
func (c *Client) list(ctx context.Context, path string) ([]Issue, error) {
	var all []Issue
	for range maxPages {
		var page []Issue
		next, err := c.do(ctx, http.MethodGet, path, nil, &page)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if next == "" {
			return all, nil
		}
		path = next
	}
	return nil, &CallError{Reason: "too many pages"}
}
