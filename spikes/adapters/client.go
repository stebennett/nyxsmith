// Package adapters connects the probe to coding agents over the Agent Client
// Protocol (ACP) v1. It covers only what the feasibility tests need.
package adapters

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/stebennett/nyxsmith/spikes/childenv"
)

const protocolVersion = 1

const startTimeout = 20 * time.Second

// Error codes that ACP agents use.
const (
	codeAuthRequired  = -32000
	codeLimit         = -32003
	codeOverloaded    = -32004
	codeInvalidParams = -32602
	codeNoMethod      = -32601
)

// Kind says whether an agent calls a model.
type Kind string

// The kinds of agent.
const (
	Fake Kind = "fake" // deterministic, calls no model
	Real Kind = "real" // uses the driver's subscription
)

// Config describes how to run an agent.
type Config struct {
	Name         string
	Kind         Kind
	Command      []string          // absolute path and arguments
	ExtraEnv     map[string]string // checked by childenv.Build
	SignInMethod string            // the ACP authentication method to use

	// SignInCommand runs instead of SignInMethod if the agent has no method for
	// its subscription sign-in. It must finish without terminal input.
	SignInCommand []string
	// Policy is required for a real agent. Each prompt is sent only after the
	// agent's own reports satisfy it.
	Policy Policy
	// SessionOptions are set, and must be confirmed, before the first prompt.
	SessionOptions map[string]string
	// SessionMeta is the agent's own extension data for each session.
	SessionMeta map[string]any
	// DenyApprovals refuses every permission request. Nobody watches an
	// unattended role, and its limits must not depend on an answer.
	DenyApprovals bool
	// Tools are the harness's own tool servers for each session.
	Tools []ToolServer
	// Instructions are added to the agent's own system prompt. Repository
	// settings are not loaded, so the harness passes project instructions here.
	Instructions string
	// OnProcesses is told whenever the agent has started another process.
	OnProcesses func([]Process)
}

// ToolServer is an MCP server that an agent reaches over HTTP.
type ToolServer struct{ Name, URL, Token string }

// EventKind classifies an Event.
type EventKind string

// The kinds of event.
const (
	Message  EventKind = "message"  // public text from the agent
	Tool     EventKind = "tool"     // a tool call
	Question EventKind = "question" // needs an Answer with Content
	Approval EventKind = "approval" // needs an Answer with an Option
	Resolved EventKind = "resolved" // the request with this ID was answered
	Denied   EventKind = "denied"   // a permission request was refused by policy
	// BillingChecked records the reports that allowed a prompt.
	BillingChecked EventKind = "billing"
	Other          EventKind = "other" // an update type this client does not handle
)

// Event is one public update from an agent.
type Event struct {
	Kind    EventKind `json:"kind"`
	Text    string    `json:"text,omitempty"`
	Request *Request  `json:"request,omitempty"`
}

// Request is something the driver must decide.
type Request struct {
	ID      string   `json:"id"`
	Text    string   `json:"text,omitempty"`
	Fields  []Field  `json:"fields,omitempty"`
	Options []Option `json:"options,omitempty"`
}

// Field is one value a question asks for.
type Field struct {
	Name     string   `json:"name"`
	Title    string   `json:"title,omitempty"`
	Choices  []string `json:"choices,omitempty"` // empty means free text
	Required bool     `json:"required"`
}

// Option is one way to decide a permission request.
type Option struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"-"` // such as allow_once or reject_once
}

// Answer is the driver's decision. Action is accept, decline or cancel.
type Answer struct {
	Action  string            `json:"action"`
	Option  string            `json:"option,omitempty"`
	Content map[string]string `json:"content,omitempty"`
}

// Status is the agent's sign-in state. State is "unknown" if it cannot tell.
type Status struct {
	State string `json:"state"`
	Label string `json:"label,omitempty"`
}

// Errors that callers act on.
var (
	ErrAuthRequired = errors.New("sign-in required")
	ErrLimit        = errors.New("usage limit reached")
	ErrOverloaded   = errors.New("the provider is too busy")
	ErrProtocol     = errors.New("agent broke the protocol")
	ErrExited       = errors.New("agent process exited")
	ErrUnsupported  = errors.New("the agent does not support this")
)

const (
	maxRequests = 16       // open questions and permission requests
	maxText     = 64 << 10 // bytes of one event
)

// Error is a failure that the agent reported.
type Error struct {
	Code     int
	Message  string
	ResetsAt string // when a usage limit resets, if the agent said so
	busy     bool   // the data blames the provider; neither pinned adapter uses codeOverloaded for that
}

func (e *Error) Error() string { return fmt.Sprintf("agent error %d: %s", e.Code, e.Message) }

// Is matches the error to ErrAuthRequired, ErrLimit or ErrOverloaded by its code.
func (e *Error) Is(target error) bool {
	return target == ErrAuthRequired && e.Code == codeAuthRequired || target == ErrLimit && e.Code == codeLimit ||
		target == ErrOverloaded && (e.Code == codeOverloaded || e.busy)
}

func classify(e *rpcError) error {
	var data struct {
		ResetsAt       string
		ErrorKind      string          // Claude
		CodexErrorInfo json.RawMessage // a name, or an object
	}
	_ = json.Unmarshal(e.Data, &data) // the data is optional and has no fixed form
	busy := slices.Contains([]string{"overloaded", "server_error", "rate_limit"}, data.ErrorKind) || string(data.CodexErrorInfo) == `"serverOverloaded"`
	return &Error{Code: e.Code, Message: e.Message, ResetsAt: data.ResetsAt, busy: busy}
}

type pendingRequest struct {
	id       json.RawMessage
	approval bool
	lists    map[string]bool // fields that take a list of choices
	Request
}

// Client is a connection to one agent process with at most one session.
type Client struct {
	cfg  Config
	dir  string
	sink func(Event)
	conn *conn

	mu       sync.Mutex
	caps     Capabilities // only the settings change once the agent has started
	session  string
	requests map[string]pendingRequest
	nextReq  int
	turnDone chan struct{} // closed when the running turn ends; nil between turns
	stopping bool          // the running turn was interrupted
}

// Start runs the agent in dir and agrees the protocol version. It calls sink in
// order for each event; sink must not block.
func Start(ctx context.Context, cfg Config, dir string, sink func(Event)) (*Client, error) {
	if len(cfg.Command) == 0 {
		return nil, fmt.Errorf("agent %s has no command", cfg.Name)
	}
	if cfg.Kind == Real && cfg.Policy == "" {
		return nil, fmt.Errorf("%w: agent %s has no billing policy", ErrBilling, cfg.Name)
	}
	env, err := childenv.Build(os.Environ(), cfg.ExtraEnv)
	if err != nil {
		return nil, err
	}
	c := &Client{cfg: cfg, dir: dir, sink: sink, requests: map[string]pendingRequest{}}
	if c.conn, err = dial(cfg.Command, env, dir, c.receive, cfg.OnProcesses); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	if err := c.initialize(ctx); err != nil {
		c.Close()
		return nil, fmt.Errorf("start %s: %w: %s", cfg.Name, err, strings.TrimSpace(c.Diagnostics()))
	}
	return c, nil
}

type object = map[string]any

func (c *Client) initialize(ctx context.Context) error {
	var res struct {
		ProtocolVersion int
		AgentInfo       struct{ Name, Version string }
		Capabilities    rawObject `json:"agentCapabilities"`
		AuthMethods     []struct{ ID string }
	}
	err := c.conn.call(ctx, "initialize", object{
		"protocolVersion":    protocolVersion,
		"clientCapabilities": object{"elicitation": object{"form": object{}}},
		"clientInfo":         object{"name": "nyxsmith-probe", "title": "nyxsmith feasibility probe", "version": "0"},
	}, &res)
	if err != nil {
		return err
	}
	if res.ProtocolVersion != protocolVersion {
		return fmt.Errorf("%w: it chose version %d, not %d", ErrProtocol, res.ProtocolVersion, protocolVersion)
	}
	signIn := len(c.cfg.SignInCommand) > 0
	for _, m := range res.AuthMethods {
		signIn = signIn || m.ID == c.cfg.SignInMethod
	}
	c.readCapabilities(res.ProtocolVersion, res.AgentInfo.Name+" "+res.AgentInfo.Version, res.Capabilities, signIn)
	return nil
}

// Agent returns the name and version that the agent reported.
func (c *Client) Agent() string { return c.caps.Agent }

// PID returns the agent's process ID.
func (c *Client) PID() int { return c.conn.cmd.Process.Pid }

// Diagnostics returns the end of the agent's standard error. It is not redacted.
func (c *Client) Diagnostics() string { return c.conn.stderr.String() }

// Close ends the agent and every process it started.
func (c *Client) Close() { c.conn.close() }

// Status reports whether the agent is signed in.
func (c *Client) Status(ctx context.Context) (Status, error) {
	if !c.has("auth_status") {
		return Status{State: "unknown"}, nil
	}
	res, err := c.authReport(ctx)
	if err != nil {
		return Status{State: "unknown"}, err
	}
	s := Status{State: res.State}
	if !slices.Contains([]string{"authenticated", "unauthenticated", "not_required"}, s.State) {
		s.State = "unknown"
	}
	for _, a := range res.Accounts {
		if a.Active {
			s.Label = a.Label
		}
	}
	return s, nil
}

// sessionParams fails if the agent cannot give the session what the run needs.
func (c *Client) sessionParams() (object, error) {
	if len(c.cfg.Tools) > 0 && !c.has("http_tools") {
		return nil, fmt.Errorf("%w: harness tools", ErrUnsupported)
	}
	if c.cfg.Instructions != "" && !c.has("instructions") {
		return nil, fmt.Errorf("%w: project instructions", ErrUnsupported)
	}
	servers := []any{}
	for _, t := range c.cfg.Tools {
		servers = append(servers, object{"type": "http", "name": t.Name, "url": t.URL,
			"headers": []any{object{"name": "Authorization", "value": "Bearer " + t.Token}}})
	}
	params := object{"cwd": c.dir, "mcpServers": servers}
	if c.cfg.SessionMeta != nil {
		params["_meta"] = c.cfg.SessionMeta
	}
	if c.cfg.Instructions != "" {
		params["systemPrompt"] = object{"mode": "append", "content": []any{object{"type": "text", "text": c.cfg.Instructions}}}
	}
	return params, nil
}

// NewSession opens a session and returns its ID.
func (c *Client) NewSession(ctx context.Context) (string, error) {
	var res struct {
		SessionID     string `json:"sessionId"`
		ConfigOptions []configOption
	}
	params, err := c.sessionParams()
	if err != nil {
		return "", err
	}
	if err := c.conn.call(ctx, "session/new", params, &res); err != nil {
		return "", err
	}
	if res.SessionID == "" {
		return "", fmt.Errorf("%w: the new session has no ID", ErrProtocol)
	}
	c.readSettings(res.ConfigOptions)
	return res.SessionID, c.openSession(ctx, res.SessionID)
}

// ResumeSession reopens a session that an earlier process created.
func (c *Client) ResumeSession(ctx context.Context, id string) error {
	if !c.has("resume") {
		return fmt.Errorf("%w: resuming a session", ErrUnsupported)
	}
	params, err := c.sessionParams()
	if err != nil {
		return err
	}
	params["sessionId"] = id
	var res struct{ ConfigOptions []configOption }
	if err := c.conn.call(ctx, "session/resume", params, &res); err != nil {
		return err
	}
	c.readSettings(res.ConfigOptions)
	return c.openSession(ctx, id)
}

// openSession applies the session options and then allows prompts.
func (c *Client) openSession(ctx context.Context, id string) error {
	for _, name := range slices.Sorted(maps.Keys(c.cfg.SessionOptions)) {
		want := c.cfg.SessionOptions[name]
		var res struct{ ConfigOptions []configOption }
		params := object{"sessionId": id, "configId": name, "value": want}
		if err := c.conn.call(ctx, "session/set_config_option", params, &res); err != nil {
			return fmt.Errorf("set session option %s: %w", name, err)
		}
		confirmed := false
		for _, o := range res.ConfigOptions {
			confirmed = confirmed || o.ID == name && o.CurrentValue == want
		}
		if !confirmed {
			return fmt.Errorf("the agent did not confirm session option %s = %s", name, want)
		}
		c.readSettings(res.ConfigOptions)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.session = id
	return nil
}

// Prompt runs one turn and returns the agent's stop reason.
func (c *Client) Prompt(ctx context.Context, text string) (string, error) {
	c.mu.Lock()
	if c.session == "" || c.turnDone != nil {
		c.mu.Unlock()
		return "", errors.New("no session is ready for a prompt")
	}
	session, done := c.session, make(chan struct{})
	c.turnDone, c.stopping = done, false
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.turnDone = nil
		clear(c.requests) // an answer after the turn has no meaning
		c.mu.Unlock()
		close(done)
	}()
	if c.cfg.Policy != "" {
		summary, err := c.CheckBilling(ctx)
		if err != nil {
			return "", err
		}
		c.sink(Event{Kind: BillingChecked, Text: summary})
	}
	c.mu.Lock()
	stopping := c.stopping
	c.mu.Unlock()
	if stopping {
		return "cancelled", nil
	}
	var res struct {
		StopReason string `json:"stopReason"`
	}
	params := object{"sessionId": session, "prompt": []object{{"type": "text", "text": text}}}
	if err := c.conn.call(ctx, "session/prompt", params, &res); err != nil {
		return "", err
	}
	if res.StopReason == "" {
		return "", fmt.Errorf("%w: the turn has no stop reason", ErrProtocol)
	}
	return res.StopReason, nil
}

// Interrupt asks the agent to stop the running turn. If the turn has not ended
// after grace, it kills the agent. It reports whether the agent complied.
func (c *Client) Interrupt(grace time.Duration) bool {
	c.mu.Lock()
	session, done := c.session, c.turnDone
	c.stopping = true
	open := make([]string, 0, len(c.requests))
	for id := range c.requests {
		open = append(open, id)
	}
	c.mu.Unlock()
	if done == nil {
		return true
	}
	// If a write fails the agent has gone, and the wait below ends at once.
	_ = c.conn.notify("session/cancel", object{"sessionId": session})
	for _, id := range open {
		_ = c.Answer(id, Answer{Action: "cancel"})
	}
	select {
	case <-done:
		return true
	case <-time.After(grace):
		c.conn.kill()
		<-done
		return false
	}
}

// Answer sends the driver's decision. Each request takes one valid answer.
func (c *Client) Answer(requestID string, a Answer) error {
	c.mu.Lock()
	r, ok := c.requests[requestID]
	var result any
	err := fmt.Errorf("no open request %q", requestID)
	if ok {
		result, err = r.result(a)
	}
	if err != nil {
		c.mu.Unlock()
		return err
	}
	delete(c.requests, requestID)
	c.mu.Unlock()
	b, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if err := c.conn.send(message{ID: r.id, Result: b}); err != nil {
		return err
	}
	c.sink(Event{Kind: Resolved, Text: r.describe(a), Request: &Request{ID: requestID}})
	return nil
}

func (r pendingRequest) result(a Answer) (any, error) {
	if !slices.Contains([]string{"accept", "decline", "cancel"}, a.Action) {
		return nil, fmt.Errorf("unknown action %q", a.Action)
	}
	if r.approval {
		if a.Action != "accept" {
			return object{"outcome": object{"outcome": "cancelled"}}, nil
		}
		if !slices.ContainsFunc(r.Options, func(o Option) bool { return o.ID == a.Option }) {
			return nil, fmt.Errorf("option %q was not offered", a.Option)
		}
		return object{"outcome": object{"outcome": "selected", "optionId": a.Option}}, nil
	}
	if a.Action != "accept" {
		return object{"action": a.Action}, nil
	}
	known, content := 0, object{}
	for _, f := range r.Fields {
		value, ok := a.Content[f.Name]
		if ok {
			known++
		}
		if f.Required && value == "" {
			return nil, fmt.Errorf("%s is required", f.Name)
		}
		if ok && len(f.Choices) > 0 && !slices.Contains(f.Choices, value) {
			return nil, fmt.Errorf("%q is not a choice for %s", value, f.Name)
		}
		if ok && r.lists[f.Name] {
			content[f.Name] = []string{value}
		} else if ok {
			content[f.Name] = value
		}
	}
	if known != len(a.Content) {
		return nil, errors.New("the answer has a field that was not asked for")
	}
	return object{"action": "accept", "content": content}, nil
}

// describe records what the driver chose, in the words they saw.
func (r pendingRequest) describe(a Answer) string {
	if a.Action != "accept" {
		return a.Action
	}
	for _, o := range r.Options {
		if o.ID == a.Option {
			return o.Name
		}
	}
	var chosen []string
	for _, f := range r.Fields {
		if value, ok := a.Content[f.Name]; ok {
			chosen = append(chosen, cmp.Or(f.Title, f.Name)+": "+value)
		}
	}
	return strings.Join(chosen, ", ")
}

func (c *Client) receive(m message) {
	switch m.Method {
	case "session/update":
		c.update(m.Params)
	case "session/request_permission", "elicitation/create":
		c.request(m)
	default:
		if m.ID != nil { // a method we did not offer, such as file access
			c.reject(m.ID, codeNoMethod, "method not supported")
		}
	}
}

func (c *Client) reject(id json.RawMessage, code int, text string) {
	// If this fails the agent has gone, which the running call reports.
	_ = c.conn.send(message{ID: id, Error: &rpcError{Code: code, Message: text}})
}

func (c *Client) isCurrent(session string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return session != "" && session == c.session
}

func (c *Client) update(params json.RawMessage) {
	var p struct {
		SessionID string `json:"sessionId"`
		Update    struct {
			Kind    string          `json:"sessionUpdate"`
			Title   string          `json:"title"`
			Content json.RawMessage `json:"content"`
		}
	}
	if err := json.Unmarshal(params, &p); err != nil || !c.isCurrent(p.SessionID) {
		return
	}
	switch p.Update.Kind {
	case "agent_message_chunk":
		var content struct{ Text string }
		_ = json.Unmarshal(p.Update.Content, &content) // non-text content has no text
		c.sink(Event{Kind: Message, Text: cut(content.Text)})
	case "tool_call":
		c.sink(Event{Kind: Tool, Text: cut(p.Update.Title)})
	case "agent_thought_chunk":
		// Hidden reasoning is never recorded.
	case "tool_call_update", "usage_update", "available_commands_update", "session_info_update", "config_option_update", "current_mode_update":
		// Bookkeeping that the probe does not show.
	default:
		c.sink(Event{Kind: Other, Text: cut(p.Update.Kind)})
	}
}

// property is one field of a question's form. Choices are plain values or
// titled constants, and a list field keeps them under items.
type property struct {
	Type  string
	Title string
	Enum  []string
	OneOf []struct{ Const string }
	Items struct {
		Enum  []string
		AnyOf []struct{ Const string }
	}
}

func (p property) choices() []string {
	choices := slices.Concat(p.Enum, p.Items.Enum)
	for _, c := range slices.Concat(p.OneOf, p.Items.AnyOf) {
		choices = append(choices, c.Const)
	}
	return choices
}

// request records a question or permission request until the driver answers.
func (c *Client) request(m message) {
	var p struct {
		SessionID string `json:"sessionId"`
		Mode      string
		Message   string
		ToolCall  struct{ Title string }
		Options   []struct{ OptionID, Name, Kind string }
		Schema    struct {
			Properties map[string]property
			Required   []string
		} `json:"requestedSchema"`
	}
	r := pendingRequest{id: m.ID, approval: m.Method == "session/request_permission", lists: map[string]bool{}}
	err := json.Unmarshal(m.Params, &p)
	if err != nil || m.ID == nil || !c.isCurrent(p.SessionID) || !r.approval && p.Mode != "form" {
		c.reject(m.ID, codeInvalidParams, "request not supported")
		return
	}
	kind := Question
	r.Text = p.Message
	if r.approval {
		kind, r.Text = Approval, p.ToolCall.Title
	}
	for _, o := range p.Options {
		r.Options = append(r.Options, Option{ID: o.OptionID, Name: o.Name, Kind: o.Kind})
	}
	for name, property := range p.Schema.Properties {
		r.Fields = append(r.Fields, Field{Name: name, Title: property.Title, Choices: property.choices(),
			Required: slices.Contains(p.Schema.Required, name)})
		r.lists[name] = property.Type == "array"
	}
	slices.SortFunc(r.Fields, func(a, b Field) int { return strings.Compare(a.Name, b.Name) })
	r.Text = cut(r.Text)
	c.mu.Lock()
	if len(c.requests) >= maxRequests {
		c.mu.Unlock()
		c.reject(m.ID, codeOverloaded, "too many open requests")
		return
	}
	c.nextReq++
	r.ID = "request-" + strconv.Itoa(c.nextReq)
	c.requests[r.ID] = r
	c.mu.Unlock()
	if r.approval && c.cfg.DenyApprovals {
		a := Answer{Action: "cancel"}
		for _, o := range r.Options {
			if o.Kind == "reject_once" {
				a = Answer{Action: "accept", Option: o.ID}
			}
		}
		c.sink(Event{Kind: Denied, Text: r.Text})
		_ = c.Answer(r.ID, a) // fails only if the agent has gone
		return
	}
	c.sink(Event{Kind: kind, Text: r.Text, Request: &r.Request})
}
