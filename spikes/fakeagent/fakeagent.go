// Package fakeagent is a deterministic agent that speaks ACP v1 over stdio. It
// calls no model. A prompt containing "fake:NAME" selects a scenario, so tests
// and the probe can reproduce normal turns and faults on demand.
package fakeagent

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Name and Version identify the fake in results.
const (
	Name    = "fake-runtime"
	Version = "1"
)

// InertToken is token-shaped text for redaction tests. It grants nothing.
const InertToken = "nyx-inert-" + "00112233445566778899aabbccddeeff"

// Scenarios lists the names a prompt may select, in display order.
var Scenarios = []string{
	"summary", "call", "call-hang", "question", "choices", "permission", "long", "secret", "thought", "duplicate", "stray",
	"rate-limit", "limit-without-reset", "overloaded", "auth-lost", "flood", "ask-flood", "huge-text", "malformed", "oversized", "crash", "hang", "detach", "detach-hang", "detach-crash",
}

const (
	codeAuthRequired = -32000
	codeLimit        = -32003
	codeOverloaded   = -32004
	codeParams       = -32602
	codeMethod       = -32601
)

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type object = map[string]any

type agent struct {
	stateDir string
	stderr   io.Writer

	// Used only while reading input.
	statusCalls, quotaCalls int
	opened                  bool // this process has opened a session

	writeMu sync.Mutex
	out     io.Writer

	mu      sync.Mutex
	nextID  int
	waiting map[string]chan json.RawMessage // replies to our requests, by ID
	cancels map[string]chan struct{}        // running turns, by session
	tools   toolServer
}

// toolServer is the MCP server that the client gave the session.
type toolServer struct {
	URL     string
	Headers []struct{ Name, Value string }
}

// Run serves one client until in closes. Sign-in state and sessions are kept in
// stateDir, so a later process can resume a session.
func Run(in io.Reader, out, stderr io.Writer, stateDir string) error {
	if err := os.MkdirAll(filepath.Join(stateDir, "sessions"), 0o700); err != nil {
		return err
	}
	a := &agent{stateDir: stateDir, stderr: stderr, out: out,
		waiting: map[string]chan json.RawMessage{}, cancels: map[string]chan struct{}{}}
	lines := bufio.NewScanner(in)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var m struct {
			ID     json.RawMessage
			Method string
			Params json.RawMessage
			Result json.RawMessage
		}
		if err := json.Unmarshal(lines.Bytes(), &m); err != nil {
			return fmt.Errorf("client sent invalid JSON: %w", err)
		}
		if m.Method == "" {
			a.mu.Lock()
			if ch := a.waiting[string(m.ID)]; ch != nil {
				ch <- m.Result // buffered
				delete(a.waiting, string(m.ID))
			}
			a.mu.Unlock()
			continue
		}
		a.handle(m.ID, m.Method, m.Params)
	}
	return lines.Err()
}

func (a *agent) send(m message) {
	m.JSONRPC = "2.0"
	b, err := json.Marshal(m)
	if err != nil {
		panic(err) // unreachable: every payload is built here
	}
	a.raw(append(b, '\n'))
}

func (a *agent) raw(b []byte) {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	_, _ = a.out.Write(b) // the client may have gone; Run then ends on its input
}

func (a *agent) reply(id json.RawMessage, result any) { a.send(message{ID: id, Result: result}) }

func (a *agent) fail(id json.RawMessage, code int, text string, data any) {
	a.send(message{ID: id, Error: &rpcError{code, text, data}})
}

func (a *agent) signInFile() string { return filepath.Join(a.stateDir, "signed-in") }

func (a *agent) signedIn() bool {
	_, err := os.Stat(a.signInFile())
	return err == nil
}

// report returns a report that a test placed in the state folder.
func (a *agent) report(name string) (json.RawMessage, bool) {
	b, err := os.ReadFile(filepath.Join(a.stateDir, name))
	return b, err == nil
}

func (a *agent) handle(id json.RawMessage, method string, params json.RawMessage) {
	var p struct {
		SessionID string `json:"sessionId"`
		MethodID  string `json:"methodId"`
		ConfigID  string `json:"configId"`
		Value     string `json:"value"`
		Prompt    []struct{ Text string }
		Servers   []toolServer `json:"mcpServers"`
	}
	_ = json.Unmarshal(params, &p) // absent fields are checked below
	switch method {
	case "initialize":
		capabilities := object{
			"loadSession": false, "auth": object{"status": object{}, "logout": object{}}, "mcpCapabilities": object{"http": true},
			"sessionCapabilities": object{"resume": object{}, "systemPrompt": object{}},
		}
		if _, ok := a.report("quota.json"); ok {
			capabilities["quota"] = object{}
		}
		if _, bare := a.report("bare"); bare { // supports nothing optional, and says something new
			capabilities = object{"quota": "sometimes", "telepathy": object{}}
		}
		a.reply(id, object{
			"protocolVersion":   1,
			"agentInfo":         object{"name": Name, "title": "Fake runtime", "version": Version},
			"agentCapabilities": capabilities,
			"authMethods":       []object{{"id": "fake-login", "name": "Fake sign-in"}},
		})
	case "auth/status":
		if _, slow := a.report("slow-status"); slow && a.statusCalls < 2 {
			a.statusCalls++ // the Codex adapter does this until its account read ends
			a.reply(id, object{"state": "unknown"})
			return
		}
		if _, stale := a.report("stale-status"); stale && a.quotaCalls > 0 {
			a.reply(id, object{"state": "unauthenticated"}) // noticed late, as the real adapters do
			return
		}
		if report, ok := a.report("stale-login.json"); ok && a.opened {
			a.reply(id, report) // a running adapter can miss a sign-out
			return
		}
		if report, ok := a.report("status.json"); ok {
			a.reply(id, report)
		} else if a.signedIn() {
			a.reply(id, object{"state": "authenticated", "accounts": []object{{"label": "Fake account", "active": true}}})
		} else {
			a.reply(id, object{"state": "unauthenticated"})
		}
	case "authenticate":
		if p.MethodID != "fake-login" {
			a.fail(id, codeParams, "unknown sign-in method", nil)
		} else if err := os.WriteFile(a.signInFile(), nil, 0o600); err != nil {
			a.fail(id, codeAuthRequired, err.Error(), nil)
		} else {
			a.reply(id, object{})
		}
	case "quota/status":
		a.quotaCalls++
		if _, late := a.report("late-quota"); late && a.quotaCalls == 1 {
			a.reply(id, object{"pools": []object{}})
			return
		}
		if report, ok := a.report("quota.json"); ok {
			a.reply(id, report)
		} else {
			a.fail(id, codeMethod, "method not found", nil)
		}
	case "logout":
		if err := os.Remove(a.signInFile()); err != nil {
			a.fail(id, codeAuthRequired, "Authentication required", nil)
		} else {
			a.reply(id, object{})
		}
	case "session/set_config_option":
		switch p.Value {
		case "refused":
			a.fail(id, codeParams, "unknown value", nil)
		case "ignored":
			a.reply(id, object{"configOptions": []object{{"id": p.ConfigID, "currentValue": "auto"}}})
		default:
			options := settings()
			known := false
			for _, o := range options {
				if o["id"] == p.ConfigID {
					o["currentValue"], known = p.Value, true
				}
			}
			if !known {
				options = append(options, object{"id": p.ConfigID, "currentValue": p.Value})
			}
			a.reply(id, object{"configOptions": options})
		}
	case "session/new", "session/resume":
		a.opened = true
		if len(p.Servers) > 0 {
			a.mu.Lock()
			a.tools = p.Servers[0]
			a.mu.Unlock()
		}
		if err := os.WriteFile(filepath.Join(a.stateDir, filepath.Base(method)+".json"), params, 0o600); err != nil {
			a.fail(id, codeParams, err.Error(), nil)
			return
		}
		a.openSession(id, method, p.SessionID)
	case "session/prompt":
		cancel := make(chan struct{})
		a.mu.Lock()
		busy := a.cancels[p.SessionID] != nil
		if !busy {
			a.cancels[p.SessionID] = cancel
		}
		a.mu.Unlock()
		if busy || len(p.Prompt) == 0 {
			a.fail(id, codeParams, "the session is busy or the prompt is empty", nil)
			return
		}
		go a.turn(id, p.SessionID, p.Prompt[0].Text, cancel)
	case "session/cancel":
		a.mu.Lock()
		if ch := a.cancels[p.SessionID]; ch != nil {
			close(ch)
			delete(a.cancels, p.SessionID)
		}
		a.mu.Unlock()
	default:
		if id != nil {
			a.fail(id, codeMethod, "method not found", nil)
		}
	}
}

func (a *agent) sessionFile(id string) string {
	return filepath.Join(a.stateDir, "sessions", filepath.Base(id)+".json")
}

func (a *agent) history(session string) ([]string, error) {
	b, err := os.ReadFile(a.sessionFile(session))
	if err != nil {
		return nil, err
	}
	var prompts []string
	return prompts, json.Unmarshal(b, &prompts)
}

func (a *agent) saveHistory(session string, prompts []string) error {
	b, err := json.Marshal(prompts)
	if err != nil {
		return err
	}
	return os.WriteFile(a.sessionFile(session), b, 0o600)
}

func (a *agent) openSession(id json.RawMessage, method, session string) {
	if !a.signedIn() {
		a.fail(id, codeAuthRequired, "Authentication required", nil)
		return
	}
	if method == "session/resume" {
		if _, err := a.history(session); err != nil {
			a.fail(id, codeParams, "unknown session", nil)
			return
		}
		a.reply(id, object{})
		return
	}
	files, err := os.ReadDir(filepath.Join(a.stateDir, "sessions"))
	if err == nil {
		session = "fake-session-" + strconv.Itoa(len(files)+1)
		err = a.saveHistory(session, []string{})
	}
	if err != nil {
		a.fail(id, codeParams, err.Error(), nil)
		return
	}
	reply := object{"sessionId": session, "configOptions": settings()}
	if _, bare := a.report("bare"); bare {
		delete(reply, "configOptions")
	}
	a.reply(id, reply)
}

// settings lists the session settings and their first values.
func settings() []object {
	choice := func(id, category string, values ...string) object {
		options := []object{}
		for _, v := range values {
			options = append(options, object{"value": v, "name": strings.ToUpper(v)})
		}
		return object{"id": id, "category": category, "type": "select", "currentValue": values[0], "options": options}
	}
	mode := choice("mode", "mode", "ask", "auto")
	// The Codex adapter lists its modes in groups, like this.
	mode["options"] = []object{{"group": "standard", "name": "Standard", "options": mode["options"]}}
	return []object{choice("model", "model", "tiny", "large"), choice("effort", "thought_level", "low", "high"), mode}
}

// ask sends a request to the client and waits for its result or a cancel.
func (a *agent) ask(method string, params any, cancel <-chan struct{}) (json.RawMessage, bool) {
	a.mu.Lock()
	a.nextID++
	id := json.RawMessage(strconv.Quote("agent-" + strconv.Itoa(a.nextID)))
	ch := make(chan json.RawMessage, 1)
	a.waiting[string(id)] = ch
	a.mu.Unlock()
	b, err := json.Marshal(params)
	if err != nil {
		panic(err) // unreachable: every payload is built here
	}
	a.send(message{ID: id, Method: method, Params: b})
	select {
	case res := <-ch:
		return res, true
	case <-cancel:
		return nil, false
	}
}

func (a *agent) update(session string, update object) {
	b, err := json.Marshal(object{"sessionId": session, "update": update})
	if err != nil {
		panic(err) // unreachable: every payload is built here
	}
	a.send(message{Method: "session/update", Params: b})
}

func (a *agent) say(session, text string) {
	a.update(session, object{"sessionUpdate": "agent_message_chunk", "content": object{"type": "text", "text": text}})
}

// notifyQuestion asks a question without waiting for the answer.
func (a *agent) notifyQuestion(session string) {
	b, err := json.Marshal(object{"sessionId": session, "mode": "form", "message": "Late question"})
	if err != nil {
		panic(err) // unreachable: every payload is built here
	}
	a.send(message{ID: json.RawMessage(`"late"`), Method: "elicitation/create", Params: b})
}

var scenarioPattern = regexp.MustCompile(`fake:([a-z-]+)`)

func (a *agent) turn(id json.RawMessage, session, prompt string, cancel <-chan struct{}) {
	stop, failure := a.play(session, prompt, cancel)
	a.mu.Lock()
	delete(a.cancels, session)
	a.mu.Unlock()
	if failure != nil {
		a.send(message{ID: id, Error: failure})
		if strings.Contains(prompt, "fake:flood") {
			for range 1000 { // more than a pipe holds, so the client is still reading
				a.say(session, "late text")
				a.notifyQuestion(session)
			}
		}
		return
	}
	a.reply(id, object{"stopReason": stop})
	if strings.Contains(prompt, "fake:duplicate") {
		a.reply(id, object{"stopReason": "refusal"})
	}
}

// callTools calls the harness tool on each line of a prompt that is a JSON
// object with a tool and its arguments. "$HEAD" stands for the unit's commit.
func (a *agent) callTools(session, prompt string) {
	context := a.callTool(`{"name":"get_card_context","arguments":{}}`)
	var card struct {
		Head string `json:"head_sha"`
	}
	_ = json.Unmarshal([]byte(context), &card) // the calls then fail, and say so
	for line := range strings.Lines(prompt) {
		var call struct {
			Tool      string          `json:"tool"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal([]byte(line), &call) != nil {
			continue
		}
		params, _ := json.Marshal(object{"name": call.Tool, "arguments": call.Arguments}) // valid JSON always encodes
		a.say(session, call.Tool+": "+a.callTool(strings.ReplaceAll(string(params), "$HEAD", card.Head))+"\n")
	}
}

func (a *agent) callTool(params string) string {
	a.mu.Lock()
	server := a.tools
	a.mu.Unlock()
	req, err := http.NewRequest(http.MethodPost, server.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+params+`}`))
	if err != nil {
		return err.Error()
	}
	for _, h := range server.Headers {
		req.Header.Set(h.Name, h.Value)
	}
	client := http.Client{Timeout: time.Minute}
	res, err := client.Do(req)
	if err != nil {
		return "no answer"
	}
	defer res.Body.Close()
	var out struct {
		Result struct{ Content []struct{ Text string } }
	}
	if json.NewDecoder(res.Body).Decode(&out) != nil || len(out.Result.Content) == 0 {
		return res.Status
	}
	return out.Result.Content[0].Text
}

func (a *agent) play(session, prompt string, cancel <-chan struct{}) (string, *rpcError) {
	past, err := a.history(session)
	if err == nil {
		err = a.saveHistory(session, append(past, prompt))
	}
	if err != nil {
		return "", &rpcError{Code: codeParams, Message: err.Error()}
	}
	scenario := "summary"
	if all := scenarioPattern.FindAllStringSubmatch(prompt, -1); all != nil {
		scenario = all[len(all)-1][1] // a rebuilt prompt repeats earlier ones first
	}
	switch scenario {
	case "summary":
		a.update(session, object{"sessionUpdate": "tool_call", "toolCallId": "call-1", "title": "Read internal/calc/calc.go", "kind": "read", "status": "completed"})
		a.say(session, "Turn "+strconv.Itoa(len(past)+1)+": InRange checks ")
		a.say(session, "that a number is in a range.")
		if len(past) > 0 {
			a.say(session, " You asked before: "+past[len(past)-1])
		}
	case "call", "call-hang":
		a.callTools(session, prompt)
		if scenario == "call-hang" {
			select {} // the turn never ends
		}
	case "question":
		res, ok := a.ask("elicitation/create", object{
			"sessionId": session, "mode": "form", "message": "Which approach should I take?",
			"requestedSchema": object{
				"type": "object", "required": []string{"strategy"},
				"properties": object{"strategy": object{"type": "string", "enum": []string{"small", "thorough"}}},
			}}, cancel)
		if !ok {
			return "cancelled", nil
		}
		var r struct {
			Action  string
			Content struct{ Strategy string }
		}
		_ = json.Unmarshal(res, &r) // an unusable answer is reported as such
		a.say(session, strings.TrimSpace("Answer: "+r.Action+" "+r.Content.Strategy))
	case "choices": // in the form that the real adapters use
		option := func(name string) object { return object{"const": name, "title": name} }
		res, ok := a.ask("elicitation/create", object{
			"sessionId": session, "mode": "form", "message": "Please answer the following questions.",
			"requestedSchema": object{"type": "object", "properties": object{
				"question_0": object{"type": "string", "title": "Approach", "oneOf": []object{option("Small"), option("Large")}},
				"question_1": object{"type": "array", "title": "Scope", "items": object{"anyOf": []object{option("Docs"), option("Tests")}}},
			}}}, cancel)
		if !ok {
			return "cancelled", nil
		}
		var r struct{ Content json.RawMessage }
		_ = json.Unmarshal(res, &r) // an unusable answer is reported as such
		a.say(session, "Answer: "+string(r.Content))
	case "permission":
		res, ok := a.ask("session/request_permission", object{
			"sessionId": session,
			"toolCall":  object{"toolCallId": "call-1", "title": "Write docs/test-note.md", "kind": "edit", "status": "pending"},
			"options": []object{
				{"optionId": "yes", "name": "Allow once", "kind": "allow_once"},
				{"optionId": "no", "name": "Reject", "kind": "reject_once"},
			}}, cancel)
		if !ok {
			return "cancelled", nil
		}
		var r struct {
			Outcome struct{ Outcome, OptionID string }
		}
		_ = json.Unmarshal(res, &r) // an unusable answer is reported as such
		a.say(session, strings.TrimSpace("Permission: "+r.Outcome.Outcome+" "+r.Outcome.OptionID))
	case "long":
		for i := 1; ; i++ {
			a.say(session, "Step "+strconv.Itoa(i)+". ")
			select {
			case <-cancel:
				return "cancelled", nil
			case <-time.After(100 * time.Millisecond):
			}
		}
	case "secret":
		a.say(session, "Found "+InertToken+" for "+"someone"+"@example.com")
	case "thought":
		a.update(session, object{"sessionUpdate": "agent_thought_chunk", "content": object{"type": "text", "text": "private reasoning"}})
		a.say(session, "Public answer")
	case "duplicate":
		a.say(session, "This turn's result is sent twice")
	case "stray":
		a.say("another-session", "text for another session")
		a.say(session, "text for this session")
	case "rate-limit", "flood":
		return "", &rpcError{codeLimit, "Usage limit reached", object{"resetsAt": "2026-01-01T05:00:00Z"}}
	case "limit-without-reset":
		return "", &rpcError{Code: codeLimit, Message: "Usage limit reached"}
	case "overloaded":
		return "", &rpcError{Code: codeOverloaded, Message: "Too busy"}
	case "ask-flood":
		for i := range 100 {
			a.send(message{ID: json.RawMessage(strconv.Itoa(1000 + i)), Method: "session/request_permission",
				Params: json.RawMessage(`{"sessionId":` + strconv.Quote(session) + `,"toolCall":{"title":"Write"},"options":[]}`)})
		}
		<-cancel
		return "cancelled", nil
	case "huge-text":
		a.say(session, strings.Repeat("é", 400<<10))
	case "auth-lost":
		if err := os.Remove(a.signInFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", &rpcError{Code: codeParams, Message: err.Error()}
		}
		return "", &rpcError{Code: codeAuthRequired, Message: "Authentication required"}
	case "malformed":
		a.raw([]byte("this is not JSON\n"))
		<-cancel
	case "oversized":
		a.raw([]byte(`{"jsonrpc":"2.0","method":"x","params":"` + strings.Repeat("x", 4<<20) + "\"}\n"))
		<-cancel
	case "crash":
		a.say(session, "About to crash")
		fmt.Fprintln(a.stderr, "fake agent: crashed as asked")
		os.Exit(3)
	case "hang":
		child := exec.Command("sleep", "300")
		if err := child.Start(); err != nil {
			return "", &rpcError{Code: codeParams, Message: err.Error()}
		}
		a.say(session, "child "+strconv.Itoa(child.Process.Pid))
		select {} // ignores cancel, so only killing the process ends the turn
	case "detach", "detach-hang", "detach-crash":
		// Claude Code runs shell commands in a session of their own, like this.
		child := exec.Command("sh", "-c", "sleep 300; true")
		child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := child.Start(); err != nil {
			return "", &rpcError{Code: codeParams, Message: err.Error()}
		}
		a.say(session, "child "+strconv.Itoa(child.Process.Pid))
		switch scenario {
		case "detach-hang":
			select {}
		case "detach-crash":
			time.Sleep(1500 * time.Millisecond) // long enough for a supervisor to notice the child
			os.Exit(3)
		}
		<-cancel
		return "cancelled", nil
	default:
		return "", &rpcError{Code: codeParams, Message: "unknown scenario " + strconv.Quote(scenario)}
	}
	return "end_turn", nil
}
