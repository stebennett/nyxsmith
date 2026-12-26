package adapters

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"
)

// Capabilities is what an agent offers, in the terms of technical specification
// section 8.1.
type Capabilities struct {
	Protocol int    `json:"protocol"`
	Agent    string `json:"agent"`
	// Features maps each feature that this client uses to its support.
	Features     map[string]Support `json:"features"`
	Unrecognised []string           `json:"unrecognised,omitempty"` // advertised, but not known to this client
	Model        Setting            `json:"model"`
	Effort       Setting            `json:"effort"`
	Mode         Setting            `json:"mode"`
}

// Support says whether an agent has a feature.
type Support string

// The levels of support. Unknown means that the agent did not say, or that ACP
// has no way to say it.
const (
	Supported   Support = "supported"
	Unsupported Support = "unsupported"
	Unknown     Support = "unknown"
)

// Setting is a session setting with its choices. It is empty before a session
// opens, and if the agent does not expose it.
type Setting struct {
	ID      string   `json:"id,omitempty"`
	Current string   `json:"current,omitempty"`
	Choices []string `json:"choices,omitempty"`
}

type rawObject = map[string]json.RawMessage

// support reads one capability. ACP leaves out what an agent does not support.
func support(raw json.RawMessage) Support {
	switch raw = bytes.TrimSpace(raw); {
	case len(raw) == 0 || string(raw) == "null" || string(raw) == "false":
		return Unsupported
	case raw[0] == '{' || string(raw) == "true":
		return Supported
	}
	return Unknown
}

func nested(o rawObject, name string) rawObject {
	var inner rawObject
	_ = json.Unmarshal(o[name], &inner) // an unusable value has no members
	return inner
}

// otherCapabilities are defined by ACP or used by the pinned adapters, but this
// client has no use for them.
var otherCapabilities = []string{"_meta", "auth", "loadSession", "mcpCapabilities", "promptCapabilities", "providers", "quota", "sessionCapabilities"}

// readCapabilities normalises the agent's answer to initialize.
func (c *Client) readCapabilities(protocol int, agent string, o rawObject, signIn bool) {
	auth, session := nested(o, "auth"), nested(o, "sessionCapabilities")
	c.caps = Capabilities{Protocol: protocol, Agent: agent, Features: map[string]Support{
		"auth_status": support(auth["status"]), "sign_out": support(auth["logout"]), "limits": support(o["quota"]),
		"resume": support(session["resume"]), "instructions": support(session["systemPrompt"]),
		"http_tools": support(nested(o, "mcpCapabilities")["http"]), "sign_in": Unsupported,
		// ACP v1 does not say whether an agent asks, or stops when told to.
		"questions": Unknown, "approvals": Unknown, "cancel": Unknown,
	}}
	if signIn {
		c.caps.Features["sign_in"] = Supported
	}
	for _, name := range slices.Sorted(maps.Keys(o)) {
		if !slices.Contains(otherCapabilities, name) {
			c.caps.Unrecognised = append(c.caps.Unrecognised, name)
		}
	}
}

func (c *Client) has(feature string) bool { return c.caps.Features[feature] == Supported }

// configOption is a session setting as ACP sends it. Its choices can be in groups.
type configOption struct {
	ID, Category string
	CurrentValue any
	Options      []struct {
		Value   string
		Options []struct{ Value string }
	}
}

// readSettings updates the session's settings from a list that may be partial.
func (c *Client) readSettings(options []configOption) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, o := range options {
		into := map[string]*Setting{"model": &c.caps.Model, "thought_level": &c.caps.Effort, "mode": &c.caps.Mode}[o.Category]
		if into == nil {
			continue
		}
		s := Setting{ID: o.ID}
		s.Current, _ = o.CurrentValue.(string)
		for _, v := range o.Options {
			if v.Value != "" {
				s.Choices = append(s.Choices, v.Value)
			}
			for _, inner := range v.Options {
				s.Choices = append(s.Choices, inner.Value)
			}
		}
		*into = s
	}
}

// Capabilities returns what the agent said when it started and, once a session
// is open, the session's settings.
func (c *Client) Capabilities() Capabilities {
	c.mu.Lock()
	defer c.mu.Unlock()
	caps := c.caps
	caps.Features = maps.Clone(caps.Features)
	return caps
}

// Limit is one usage window of the plan. State is what the agent called it, or
// "unknown".
type Limit struct {
	Name        string   `json:"name"`
	State       string   `json:"state"`
	UsedPercent *float64 `json:"used_percent,omitempty"`
	ResetsAt    string   `json:"resets_at,omitempty"`
}

// Limits returns the agent's usage windows. Claude reports them only once a
// session is open.
func (c *Client) Limits(ctx context.Context) ([]Limit, error) {
	if !c.has("limits") {
		return nil, ErrUnsupported
	}
	var quota quotaReport
	if err := c.conn.call(ctx, "quota/status", object{}, &quota); err != nil {
		return nil, err
	}
	var all []Limit
	for _, p := range quota.Pools {
		pool := cmp.Or(p.Label, p.PoolID)
		if len(p.Meters) == 0 {
			all = append(all, Limit{Name: pool, State: cmp.Or(p.State, "unknown")})
		}
		for _, m := range p.Meters {
			all = append(all, Limit{Name: pool + " " + cmp.Or(m.Label, m.MeterID), State: cmp.Or(m.Status, p.State, "unknown"),
				UsedPercent: m.UsedPercent, ResetsAt: m.ResetsAt})
		}
	}
	return all, nil
}

// reasons are in order: an error can match more than one.
var reasons = []struct {
	err  error
	name string
}{
	{ErrAuthRequired, "auth_required"}, {ErrLimit, "limit"}, {ErrOverloaded, "overloaded"}, {ErrBilling, "billing"},
	{ErrProtocol, "protocol"}, {ErrExited, "exited"}, {ErrUnsupported, "unsupported"},
	{context.DeadlineExceeded, "timeout"}, {context.Canceled, "stopped"},
}

// Reason is the normalised cause of a failure. Only "limit" and "overloaded"
// mean that waiting can help, and only "auth_required" that signing in can.
func Reason(err error) string {
	if err == nil {
		return ""
	}
	for _, r := range reasons {
		if errors.Is(err, r.err) {
			return r.name
		}
	}
	var reported *Error
	if errors.As(err, &reported) {
		return "agent_error"
	}
	return "internal"
}

// cut bounds the text of one event.
func cut(text string) string {
	if len(text) <= maxText {
		return text
	}
	text = text[:maxText]
	for !utf8.ValidString(text[max(0, len(text)-utf8.UTFMax):]) && len(text) > maxText-utf8.UTFMax {
		text = text[:len(text)-1]
	}
	return strings.ToValidUTF8(text, "") + " [cut]"
}

// Process identifies a running process. Its start time is needed because
// process IDs are reused.
type Process struct {
	ID      int    `json:"id"`
	Started string `json:"started"`
}

// EndProcesses kills the listed processes that are still the same ones, and
// everything that they started.
func EndProcesses(list []Process) {
	t := &tree{known: map[int]string{}}
	all := processes()
	for _, p := range list {
		if now, ok := all[p.ID]; ok && p.Started != "" && now.started == p.Started {
			t.known[p.ID] = p.Started
		}
	}
	for pid := range t.known {
		_ = syscall.Kill(pid, syscall.SIGSTOP) // so that none starts another; fails only if it has gone
	}
	t.kill()
}
