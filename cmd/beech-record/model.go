package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"sync"
)

// step is one answer of the scripted model: tool calls, or text that ends the turn.
type step struct {
	Calls []call `json:"calls"`
	Text  string `json:"text"`
}

type call struct {
	Name string `json:"name"`
	// Space is the tool group that Codex uses for MCP servers.
	Space string         `json:"namespace"`
	Input map[string]any `json:"input"`
	// Raw is the input of a tool that takes text and not JSON.
	Raw string `json:"raw"`
}

type model struct {
	log   recorder
	steps []step
	mu    sync.Mutex
	next  int
}

func serveModel(log recorder, script string) error {
	data, err := os.ReadFile(script)
	if err != nil {
		return fmt.Errorf("read script: %w", err)
	}
	m := &model{log: log}
	if err := json.Unmarshal(data, &m.steps); err != nil {
		return fmt.Errorf("parse script: %w", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	fmt.Printf("http://%s\n", listener.Addr())
	return http.Serve(listener, m)
}

func (m *model) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Tools    []json.RawMessage `json:"tools"`
		Messages json.RawMessage   `json:"messages"`
		Input    json.RawMessage   `json:"input"`
		Stream   bool              `json:"stream"`
	}
	if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil {
		http.NotFound(w, r)
		return
	}
	reply := step{Text: "ok"}
	// Clients also ask for titles and summaries, without tools. Codex can send its tools inside the input.
	if len(body.Tools) > 0 || bytes.Contains(body.Input, []byte(`"additional_tools"`)) {
		m.mu.Lock()
		if m.next < len(m.steps) {
			reply = m.steps[m.next]
		}
		m.next++
		m.mu.Unlock()
	}
	record := map[string]any{"path": r.URL.Path, "tools": body.Tools, "messages": body.Messages, "input": body.Input}
	if err := m.log.add("model", record); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	events := anthropic
	switch r.URL.Path {
	case "/v1/messages":
	case "/v1/responses":
		events = openai
	default:
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, event := range events(reply) {
		data, err := json.Marshal(event)
		if err != nil {
			return
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event["type"], data); err != nil {
			return // the client is gone
		}
	}
}

type object = map[string]any

func anthropic(s step) []object {
	usage := object{"input_tokens": 1, "output_tokens": 1}
	events := []object{{"type": "message_start", "message": object{
		"id": "msg_1", "type": "message", "role": "assistant", "model": "recorded", "content": []any{}, "usage": usage,
	}}}
	block := func(i int, start, delta object) {
		events = append(events,
			object{"type": "content_block_start", "index": i, "content_block": start},
			object{"type": "content_block_delta", "index": i, "delta": delta},
			object{"type": "content_block_stop", "index": i})
	}
	reason := "tool_use"
	for i, c := range s.Calls {
		block(i, object{"type": "tool_use", "id": callID(c, i), "name": c.Name, "input": object{}},
			object{"type": "input_json_delta", "partial_json": encode(c.Input)})
	}
	if len(s.Calls) == 0 {
		reason = "end_turn"
		block(0, object{"type": "text", "text": ""}, object{"type": "text_delta", "text": s.Text})
	}
	return append(events,
		object{"type": "message_delta", "delta": object{"stop_reason": reason}, "usage": usage},
		object{"type": "message_stop"})
}

func openai(s step) []object {
	events := []object{{"type": "response.created", "response": object{"id": "resp_1"}}}
	items := []object{}
	for i, c := range s.Calls {
		item := object{"type": "function_call", "call_id": callID(c, i), "name": c.Name, "arguments": encode(c.Input)}
		if c.Raw != "" {
			item = object{"type": "custom_tool_call", "call_id": callID(c, i), "name": c.Name, "input": c.Raw}
		}
		if c.Space != "" {
			item["namespace"] = c.Space
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		items = append(items, object{"type": "message", "role": "assistant", "id": "msg_1",
			"content": []any{object{"type": "output_text", "text": s.Text}}})
	}
	for _, item := range items {
		events = append(events, object{"type": "response.output_item.done", "item": item})
	}
	return append(events, object{"type": "response.completed", "response": object{
		"id": "resp_1", "usage": object{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2},
	}})
}

var callCount struct {
	sync.Mutex
	n int
}

// callID is unique in one run, because clients reject a repeated ID.
func callID(c call, i int) string {
	callCount.Lock()
	defer callCount.Unlock()
	callCount.n++
	return fmt.Sprintf("toolu_%s_%d_%d", c.Name, callCount.n, i)
}

func encode(v any) string {
	if v == nil {
		return "{}"
	}
	data, err := json.Marshal(v)
	if err != nil {
		return "{}" // reason: the values came from JSON, so this cannot fail
	}
	return string(data)
}
