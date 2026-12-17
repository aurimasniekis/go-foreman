// Package fakeclaude is a scripted stand-in for Anthropic's Messages API. It
// drives the real Claude Code through a fixed sequence of answers, so that
// tests are deterministic, need no credential and cost nothing.
//
// The script travels in the prompt, see Script.
package fakeclaude

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Script is a fixed conversation. The n-th answer of the model is step n; the
// last step repeats.
type Script []Step

// Step is one answer.
type Step struct {
	Text  string `json:"text,omitempty"`
	Tool  string `json:"tool,omitempty"`
	Input any    `json:"input,omitempty"`
	// DelayMS is waited before the answer and spread over its text.
	DelayMS int `json:"delay_ms,omitempty"`
	// Tokens of this answer; the defaults are 1000 in and 50 out.
	InputTokens  int `json:"input_tokens,omitempty"`
	OutputTokens int `json:"output_tokens,omitempty"`
	// Status other than zero answers with an API error instead.
	Status int    `json:"status,omitempty"`
	Error  string `json:"error,omitempty"`
}

const open, closing = "<fakeclaude>", "</fakeclaude>"

// Prompt puts the script behind a prompt.
func (s Script) Prompt(text string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return text + "\n\n" + open + string(b) + closing
}

// Find reads the script from a prompt.
func Find(prompt string) (Script, bool) {
	_, rest, ok := strings.Cut(prompt, open)
	if !ok {
		return nil, false
	}
	body, _, ok := strings.Cut(rest, closing)
	var s Script
	return s, ok && json.Unmarshal([]byte(body), &s) == nil && len(s) > 0
}

// Server answers the Messages API.
type Server struct {
	// Key, when set, must be the API key of every request.
	Key string
	// OnRequest sees each request to /v1/messages.
	OnRequest func(r *http.Request)
	// Fallback gives the script of a conversation whose prompt has none.
	// Without it such a conversation is answered "Done.".
	Fallback func(c Conversation) Script
}

// Conversation is what a fallback sees of a request.
type Conversation struct {
	// Tools are the tools offered, by name and description.
	Tools map[string]string
	// System is the system prompt's text.
	System string
}

type request struct {
	Model    string            `json:"model"`
	System   json.RawMessage   `json:"system"`
	Tools    []json.RawMessage `json:"tools"`
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
}

func text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &blocks)
	var b strings.Builder
	for _, x := range blocks {
		b.WriteString(x.Text)
		b.WriteByte('\n')
	}
	return b.String()
}

func (q request) step(fallback func(Conversation) Script) Step {
	turn := 0
	var script Script
	for _, m := range q.Messages {
		if m.Role == "assistant" {
			turn++
		} else if s, ok := Find(text(m.Content)); ok && script == nil {
			script = s
		}
	}
	if len(script) == 0 && fallback != nil && len(q.Tools) > 0 {
		tools := map[string]string{}
		for _, raw := range q.Tools {
			var t struct{ Name, Description string }
			if json.Unmarshal(raw, &t) == nil {
				tools[t.Name] = t.Description
			}
		}
		script = fallback(Conversation{Tools: tools, System: text(q.System)})
	}
	if len(script) == 0 || len(q.Tools) == 0 { // such as a request for a title
		return Step{Text: "Done."}
	}
	return script[min(turn, len(script)-1)]
}

func fail(w http.ResponseWriter, status int, kind, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]string{"type": kind, "message": message}})
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.Key != "" && r.Header.Get("X-Api-Key") != s.Key {
		fail(w, http.StatusUnauthorized, "authentication_error", "invalid x-api-key")
		return
	}
	switch r.URL.Path {
	case "/v1/messages/count_tokens":
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"input_tokens":1000}`))
		return
	case "/v1/models":
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"type":"model","id":"claude-sonnet-5-5","display_name":"Claude Sonnet 5.5"}],"has_more":false}`))
		return
	case "/v1/messages":
	default:
		fail(w, http.StatusNotFound, "not_found_error", "no such endpoint")
		return
	}
	var q request
	if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
		fail(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	if s.OnRequest != nil {
		s.OnRequest(r)
	}
	st := q.step(s.Fallback)
	if st.Status != 0 {
		fail(w, st.Status, st.Error, "scripted failure")
		return
	}
	stream(w, r, q.Model, st)
}

type m = map[string]any

func stream(w http.ResponseWriter, r *http.Request, model string, st Step) {
	w.Header().Set("Content-Type", "text/event-stream")
	rc := http.NewResponseController(w)
	send := func(name string, v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b)
		_ = rc.Flush()
	}
	in, out := st.InputTokens, st.OutputTokens
	if in == 0 {
		in = 1000
	}
	if out == 0 {
		out = 50
	}
	send("message_start", m{"type": "message_start", "message": m{
		"id": fmt.Sprintf("msg_%d", time.Now().UnixNano()), "type": "message", "role": "assistant", "model": model, "content": []any{},
		"stop_reason": nil, "stop_sequence": nil,
		"usage": m{"input_tokens": in, "output_tokens": 1, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0},
	}})
	index := 0
	words := strings.SplitAfter(st.Text, " ")
	pause := time.Duration(st.DelayMS) * time.Millisecond / time.Duration(len(words))
	if st.Text != "" {
		send("content_block_start", m{"type": "content_block_start", "index": 0, "content_block": m{"type": "text", "text": ""}})
		for _, word := range words {
			select {
			case <-time.After(pause):
			case <-r.Context().Done():
				return
			}
			send("content_block_delta", m{"type": "content_block_delta", "index": 0, "delta": m{"type": "text_delta", "text": word}})
		}
		send("content_block_stop", m{"type": "content_block_stop", "index": 0})
		index++
	}
	stop := "end_turn"
	if st.Tool != "" {
		stop = "tool_use"
		input, _ := json.Marshal(st.Input)
		send("content_block_start", m{"type": "content_block_start", "index": index, "content_block": m{
			"type": "tool_use", "id": fmt.Sprintf("toolu_%d", time.Now().UnixNano()), "name": st.Tool, "input": m{},
		}})
		send("content_block_delta", m{"type": "content_block_delta", "index": index, "delta": m{"type": "input_json_delta", "partial_json": string(input)}})
		send("content_block_stop", m{"type": "content_block_stop", "index": index})
	}
	send("message_delta", m{"type": "message_delta", "delta": m{"stop_reason": stop, "stop_sequence": nil}, "usage": m{"output_tokens": out}})
	send("message_stop", m{"type": "message_stop"})
}
