// Package gateway gives an agent the few harness tools that its role allows. It
// is a Model Context Protocol (MCP) server on its own loopback address, apart
// from the driver's page.
package gateway

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/stebennett/nyxsmith/spikes/broker"
)

const (
	maxBody         = 256 << 10
	protocolVersion = "2025-06-18"
)

// Role is what an agent is for. It decides the agent's tools.
type Role string

// The roles in the product.
const (
	Refiner     Role = "refiner"
	Planner     Role = "planner"
	Implementer Role = "implementer"
	Reviewer    Role = "reviewer"
	Release     Role = "release"
)

// Roles lists every role.
var Roles = []Role{Refiner, Planner, Implementer, Reviewer, Release}

// Grant is the identity behind a token. Agents cannot state or change it.
type Grant struct {
	Run, Card, Unit string
	Spec, Config    string // the approved versions that the run works from
	Role            Role
	Generation      int
	Expires         time.Time
}

// Entry is one audited request. Reason is empty if it was allowed.
type Entry struct {
	Run     string
	Role    Role
	Tool    string
	Allowed bool
	Reason  string
}

// Outcome is a validated result from an agent.
type Outcome struct {
	ID         string          `json:"id"`
	Run        string          `json:"run"`
	Card       string          `json:"card"`
	Unit       string          `json:"unit"`
	Role       Role            `json:"role"`
	Generation int             `json:"generation"`
	Tool       string          `json:"tool"`
	Input      json.RawMessage `json:"input"`
}

// Gateway serves the tools.
type Gateway struct {
	addr    string
	broker  *broker.Broker
	now     func() time.Time
	onAudit func(Entry)

	// Checks are the project's checks by name. Save must keep the state before a
	// tool call that changed it succeeds. Both are set before the first request.
	Checks map[string]Check
	Save   func(State) error

	results sync.Mutex // one result at a time, so that a repeat finds the first

	mu      sync.Mutex
	grants  map[string]Grant
	audit   []Entry
	state   State
	repairs map[string]int // rejected calls by attempt
	used    map[string]int // checks run by attempt
}

// New returns a gateway for a listener at addr. It calls onAudit, if set, for
// each audited request.
func New(addr string, b *broker.Broker, now func() time.Time, onAudit func(Entry)) *Gateway {
	g := &Gateway{addr: addr, broker: b, now: now, onAudit: onAudit, grants: map[string]Grant{}, repairs: map[string]int{}, used: map[string]int{}}
	g.Restore(State{})
	return g
}

// URL is the address that agents use.
func (g *Gateway) URL() string { return "http://" + g.addr + "/mcp" }

// Issue returns a new token for a grant. The token exists only in memory.
func (g *Gateway) Issue(grant Grant) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	token := rand.Text()
	g.grants[token] = grant
	key := generationKey(grant.Card, grant.Role)
	g.state.Generations[key] = max(g.state.Generations[key], grant.Generation)
	return token
}

// Revoke ends every token of a run.
func (g *Gateway) Revoke(run string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for token, grant := range g.grants {
		if grant.Run == run {
			delete(g.grants, token)
		}
	}
}

// Advance makes tokens of earlier generations of a card's role stale.
func (g *Gateway) Advance(card string, role Role, generation int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	key := generationKey(card, role)
	g.state.Generations[key] = max(g.state.Generations[key], generation)
}

// Audit returns the audited requests in order.
func (g *Gateway) Audit() []Entry {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.audit)
}

// Outcomes returns the accepted results in order.
func (g *Gateway) Outcomes() []Outcome {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.state.Outcomes)
}

func (g *Gateway) record(grant Grant, tool, reason string) {
	e := Entry{Run: grant.Run, Role: grant.Role, Tool: tool, Allowed: reason == "", Reason: reason}
	g.mu.Lock()
	if g.audit = append(g.audit, e); len(g.audit) > maxAudit {
		g.audit = slices.Clone(g.audit[1:])
	}
	g.mu.Unlock()
	if g.onAudit != nil {
		g.onAudit(e)
	}
}

// identify returns the grant behind a token, or why there is none.
func (g *Gateway) identify(token string) (Grant, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	grant, ok := g.grants[token]
	switch {
	case !ok:
		return Grant{}, "unknown_token"
	case !g.now().Before(grant.Expires):
		return grant, "expired_token"
	case grant.Generation != g.state.Generations[generationKey(grant.Card, grant.Role)]:
		return grant, "stale_generation"
	}
	return grant, ""
}

type request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// ServeHTTP handles one MCP message per request.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != g.addr || r.Header.Get("Origin") != "" || r.URL.Path != "/mcp" {
		g.record(Grant{}, "", "not_an_agent") // a browser, or a rebound name
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	grant, reason := g.identify(token)
	if reason != "" {
		g.record(grant, "", reason)
		http.Error(w, reason, http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodPost { // no server-initiated stream
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req request
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&req); err != nil {
		status := http.StatusBadRequest
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		g.record(grant, "", "bad_message")
		http.Error(w, "bad message", status)
		return
	}
	if len(req.ID) == 0 { // a notification
		w.WriteHeader(http.StatusAccepted)
		return
	}
	reply := map[string]any{"jsonrpc": "2.0", "id": req.ID}
	switch req.Method {
	case "initialize":
		reply["result"] = map[string]any{"protocolVersion": protocolVersion, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{"name": "nyxsmith-harness", "version": "0"}}
	case "ping":
		reply["result"] = map[string]any{}
	case "tools/list":
		reply["result"] = map[string]any{"tools": list(grant.Role)}
	case "tools/call":
		reply["result"] = g.call(r.Context(), grant, req.Params)
	default:
		reply["error"] = map[string]any{"code": -32601, "message": "method not found"}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(reply) // fails only if the agent has gone
}

func (g *Gateway) call(ctx context.Context, grant Grant, params json.RawMessage) map[string]any {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	text, err := "", error(nil)
	if json.Unmarshal(params, &p) != nil {
		err = toolError{"invalid_input", "unreadable call"}
	} else {
		text, err = g.run(ctx, grant, p.Name, p.Arguments)
	}
	reason := ""
	if err != nil {
		var te toolError
		if !errors.As(err, &te) {
			te = toolError{"failed", "the harness could not do this"} // no internal detail for agents
			if errors.Is(err, broker.ErrRefused) {
				te = toolError{"refused", strings.TrimPrefix(err.Error(), "refused: ")}
			}
		}
		reason, text = te.code, te.Error()
	}
	g.record(grant, p.Name, reason)
	return map[string]any{"isError": err != nil, "content": []any{map[string]any{"type": "text", "text": text}}}
}

func (g *Gateway) run(ctx context.Context, grant Grant, name string, args json.RawMessage) (string, error) {
	i := slices.IndexFunc(tools, func(t tool) bool { return t.name == name && t.allows(grant.Role) })
	if i < 0 {
		return "", toolError{"not_permitted", "this role does not have that tool"}
	}
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	t := tools[i]
	if !t.changes {
		return t.run(ctx, g, grant, args)
	}
	if t.outcome {
		g.results.Lock()
		defer g.results.Unlock()
	}
	g.mu.Lock()
	_, waiting := g.state.Questions[grant.Run]
	repairs, earlier := g.repairs[attempt(grant)], g.result(grant.Run)
	g.mu.Unlock()
	switch {
	case waiting:
		return "", toolError{"waiting_for_driver", "end your turn; the driver has not answered your question"}
	case earlier != nil && earlier.Tool == name && same(earlier.Input, args):
		return "accepted as " + earlier.ID, nil // the agent did not see the first answer
	case earlier != nil:
		return "", toolError{"already_submitted", "this run's result is " + earlier.ID + " and cannot change"}
	case repairs >= maxRepairs:
		return "", toolError{"repair_limit", "too many rejected calls; end your turn, and the driver will look at this run"}
	}
	text, err := t.run(ctx, g, grant, args)
	if err == nil && t.outcome {
		var kept string
		kept, err = g.keep(grant, name, args)
		text = cmp.Or(text, kept)
	}
	var rejected toolError
	if errors.As(err, &rejected) || errors.Is(err, broker.ErrRefused) {
		g.mu.Lock()
		g.repairs[attempt(grant)]++
		g.mu.Unlock()
	}
	return text, err
}
