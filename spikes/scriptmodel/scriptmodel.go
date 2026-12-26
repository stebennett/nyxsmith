// Package scriptmodel stands in for a provider's model. The real agent program
// connects to it and gets a fixed list of tool calls, so a test can see what the
// program allows without a model, an account or a refusal by the model.
package scriptmodel

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
)

// Call is one tool call. Patch is used instead of Input for a Codex tool that
// takes plain text.
type Call struct {
	Tool      string
	Namespace string // for Codex tools that come from an MCP server
	Input     map[string]any
	Patch     string
}

// Server gives the calls in order, one per request, and then ends the turn.
type Server struct {
	Calls []Call
	// Failure is sent instead of an answer once the calls are done.
	Failure *Failure

	mu      sync.Mutex
	seen    []string
	results []string
	tools   []string
}

// Failure is an error answer in the provider's own form.
type Failure struct {
	Status int
	Header map[string]string
	Body   string
}

// Requests returns the raw requests that offered the model tools.
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.seen)
}

// Results returns what the agent reported for each call.
func (s *Server) Results() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.results)
}

// Tools returns the names of the tools that the agent offered the model.
func (s *Server) Tools() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.tools)
}

type body struct {
	Tools []struct {
		Name  string
		Type  string
		Tools []struct{ Name string } // a Codex namespace
	}
	Messages []struct{ Content json.RawMessage } // Anthropic
	Input    []struct {                          // OpenAI
		Type   string
		Output json.RawMessage
	}
}

// outputs returns the tool results in a request, oldest first.
func (b body) outputs() []string {
	var out []string
	for _, m := range b.Messages {
		var blocks []struct {
			Type    string
			Content json.RawMessage
		}
		_ = json.Unmarshal(m.Content, &blocks) // plain text has no blocks
		for _, c := range blocks {
			if c.Type == "tool_result" {
				out = append(out, plain(c.Content))
			}
		}
	}
	for _, i := range b.Input {
		if strings.HasSuffix(i.Type, "_call_output") {
			out = append(out, plain(i.Output))
		}
	}
	return out
}

// plain joins the text in a value that is a string or a list of text blocks.
func plain(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct{ Text string }
	if json.Unmarshal(raw, &blocks) == nil {
		for _, b := range blocks {
			s += b.Text
		}
		return s
	}
	return string(raw)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	var b body
	if err != nil || r.Method != http.MethodPost || json.Unmarshal(raw, &b) != nil {
		http.Error(w, "{}", http.StatusNotFound)
		return
	}
	if len(b.Tools) > 0 {
		s.mu.Lock()
		s.seen = append(s.seen, string(raw))
		s.mu.Unlock()
		if s.Failure != nil && len(b.outputs()) >= len(s.Calls) {
			for name, value := range s.Failure.Header {
				w.Header().Set(name, value)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(s.Failure.Status)
			_, _ = io.WriteString(w, s.Failure.Body) // fails only if the agent has gone
			return
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(kind string, v map[string]any) {
		v["type"] = kind
		j, _ := json.Marshal(v) // plain maps always encode
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, j)
	}
	var next *Call
	n := 0
	if len(b.Tools) > 0 { // requests without tools are for titles and summaries
		done := b.outputs()
		n = len(done)
		s.mu.Lock()
		if n >= len(s.results) {
			s.results = done
		}
		s.tools = nil
		for _, t := range b.Tools {
			s.tools = append(s.tools, strings.Trim(t.Name+" "+t.Type, " "))
			for _, inner := range t.Tools {
				s.tools = append(s.tools, t.Name+"/"+inner.Name)
			}
		}
		s.mu.Unlock()
		if n < len(s.Calls) {
			next = &s.Calls[n]
		}
	}
	if strings.HasSuffix(r.URL.Path, "/responses") {
		openAI(send, next, n)
	} else {
		anthropic(send, next, n)
	}
}

func anthropic(send func(string, map[string]any), c *Call, n int) {
	send("message_start", map[string]any{"message": map[string]any{"id": fmt.Sprintf("msg_%d", n), "type": "message", "role": "assistant",
		"model": "scripted", "content": []any{}, "usage": map[string]any{"input_tokens": 1, "output_tokens": 1}}})
	stop, block, delta := "end_turn", map[string]any{"type": "text", "text": ""}, map[string]any{"type": "text_delta", "text": "done"}
	if c != nil {
		input, _ := json.Marshal(c.Input) // plain maps always encode
		stop = "tool_use"
		block = map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_%d", n), "name": c.Tool, "input": map[string]any{}}
		delta = map[string]any{"type": "input_json_delta", "partial_json": string(input)}
	}
	send("content_block_start", map[string]any{"index": 0, "content_block": block})
	send("content_block_delta", map[string]any{"index": 0, "delta": delta})
	send("content_block_stop", map[string]any{"index": 0})
	send("message_delta", map[string]any{"delta": map[string]any{"stop_reason": stop}, "usage": map[string]any{"output_tokens": 1}})
	send("message_stop", map[string]any{})
}

func openAI(send func(string, map[string]any), c *Call, n int) {
	id := fmt.Sprintf("resp_%d", n)
	send("response.created", map[string]any{"response": map[string]any{"id": id}})
	item := map[string]any{"type": "message", "role": "assistant", "id": fmt.Sprintf("msg_%d", n),
		"content": []any{map[string]any{"type": "output_text", "text": "done"}}}
	if c != nil {
		input, _ := json.Marshal(c.Input) // plain maps always encode
		item = map[string]any{"type": "function_call", "call_id": fmt.Sprintf("call_%d", n), "name": c.Tool, "arguments": string(input)}
		if c.Namespace != "" {
			item["namespace"] = c.Namespace
		}
		if c.Patch != "" {
			item = map[string]any{"type": "custom_tool_call", "call_id": fmt.Sprintf("call_%d", n), "name": c.Tool, "input": c.Patch}
		}
	}
	send("response.output_item.done", map[string]any{"output_index": 0, "item": item})
	send("response.completed", map[string]any{"response": map[string]any{"id": id,
		"usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}})
}
