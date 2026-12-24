package hooks

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
)

// portableSources are those of SessionStart that the Agent Plugins format takes.
var portableSources = []string{"startup", "clear", "fork"}

type profile struct {
	Name   string `json:"name"`
	Input  any    `json:"input"`
	Result any    `json:"result,omitzero"`
}

type change struct {
	Kind string `json:"kind"`
	Path string `json:"path,omitzero"`
	From string `json:"from,omitzero"`
	To   string `json:"to,omitzero"`
}

// portableInput is the input of a hook of the Agent Plugins format: only the members of its schema.
func portableInput(name, directory string, c call) ([]byte, error) {
	session := c.fields.text("session_id")
	if session == "" {
		return nil, errors.New("the event has no session ID")
	}
	input := map[string]any{"hook_event_name": name, "session_id": session, "cwd": directory}
	switch name {
	case "UserPromptSubmit":
		input["prompt"] = c.fields.text("prompt")
	case "Stop":
		input["continuation_active"] = c.fields.flag("stop_hook_active")
	case "PreToolUse", "PostToolUse":
		id, tool := c.fields.text("tool_use_id"), c.fields.text("tool_name")
		if id == "" || tool == "" {
			return nil, errors.New("the event has no tool call ID")
		}
		input["tool_use_id"], input["tool_name"], input["tool_input"] = id, tool, c.fields["tool_input"]
		if name == "PostToolUse" {
			input["tool_result"] = c.fields["tool_response"]
		}
		if found := toolProfile(name == "PostToolUse", directory, tool, c); found != nil {
			input["tool_profile"] = found
		}
	}
	encoded, err := json.Marshal(input, lenient, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("encode the input: %w", err)
	}
	return encoded, nil
}

// toolProfile is the portable view of a tool call, or nil when none applies.
func toolProfile(done bool, directory, tool string, c call) *profile {
	var input fields
	// reason: an input that is no object has no profile
	_ = json.Unmarshal(c.fields["tool_input"], &input, lenient)
	absolute := func(path string) string {
		if filepath.IsAbs(path) {
			return path
		}
		return filepath.Join(directory, path)
	}
	switch {
	case strings.HasPrefix(tool, "mcp__"):
		return mcpProfile(done, tool, c)
	case tool == "Bash":
		// The clients give no exit code of a completed command, and the format needs one.
		if done || input["command"] == nil {
			return nil
		}
		return &profile{Name: "shell", Input: map[string]any{"command": input.text("command")}}
	case tool == "Read" && input.text("file_path") != "":
		return readProfile(done, absolute(input.text("file_path")), c)
	case tool == "WebFetch" || tool == "WebSearch":
		return webProfile(done, input)
	}
	var changes []change
	switch path := input.text("file_path"); {
	case tool == "apply_patch":
		for _, o := range c.patch {
			switch {
			case o.kind == "add":
				changes = append(changes, change{Kind: "write", Path: o.path})
			case o.kind == "delete":
				changes = append(changes, change{Kind: "delete", Path: o.path})
			case o.to == "" || o.hunks:
				changes = append(changes, change{Kind: "edit", Path: o.path})
			}
			if o.to != "" {
				changes = append(changes, change{Kind: "move", From: o.path, To: o.to})
			}
		}
	case path != "" && tool == "Write":
		changes = []change{{Kind: "write", Path: absolute(path)}}
	case path != "" && (tool == "Edit" || tool == "MultiEdit"):
		changes = []change{{Kind: "edit", Path: absolute(path)}}
	}
	if len(changes) == 0 {
		return nil
	}
	result := &profile{Name: "file.modify", Input: map[string]any{"operations": changes}}
	if done {
		// An event after a tool comes only for a call that worked. The patch of Codex says it in its result.
		output := c.fields.text("tool_response")
		switch {
		case tool != "apply_patch" || strings.HasPrefix(output, "Exit code: 0\n"):
			result.Result = map[string]any{}
		case output != "":
			result.Result = map[string]any{"error": output}
		default:
			return nil
		}
	}
	return result
}

// webProfile gives none after the tool, because the form of these results is not known.
func webProfile(done bool, input fields) *profile {
	address, query := input.text("url"), input.text("query")
	target, err := url.Parse(address)
	switch {
	case done:
	case query != "":
		return &profile{Name: "web.search", Input: map[string]any{"queries": []string{query}}}
	case err == nil && (target.Scheme == "http" || target.Scheme == "https") && target.Host != "":
		return &profile{Name: "web.fetch", Input: map[string]any{"url": address}}
	}
	return nil
}

func mcpProfile(done bool, tool string, c call) *profile {
	_, name, found := strings.Cut(strings.TrimPrefix(tool, "mcp__"), "__")
	if !found {
		return nil
	}
	arguments := c.fields["tool_input"]
	if arguments.Kind() != '{' {
		arguments = jsontext.Value("{}")
	}
	result := &profile{Name: "mcp", Input: map[string]any{"name": name, "arguments": arguments}}
	if !done {
		return result
	}
	response := c.fields["tool_response"]
	var members fields
	switch {
	case response.Kind() == '[':
		result.Result = map[string]any{"content": response}
	case response.Kind() == '"':
		result.Result = map[string]any{"content": []any{map[string]any{"type": "text", "text": c.fields.text("tool_response")}}}
	case json.Unmarshal(response, &members, lenient) == nil && members["content"] != nil:
		result.Result = response
	default:
		return nil
	}
	return result
}

// readProfile gives a result only for a text, which is the form that Beech knows.
func readProfile(done bool, path string, c call) *profile {
	result := &profile{Name: "file.read", Input: map[string]any{"path": path}}
	if !done {
		return result
	}
	var response struct {
		Type string `json:"type"`
		File struct {
			Content *string `json:"content"`
		} `json:"file"`
	}
	if json.Unmarshal(c.fields["tool_response"], &response, lenient) != nil ||
		response.Type != "text" || response.File.Content == nil {
		return nil
	}
	result.Result = map[string]any{"content": []any{map[string]any{"type": "text", "text": *response.File.Content}}}
	return result
}

// readPortable reads an answer of the Agent Plugins format: exit code 0, and nothing or one object of the schema.
func readPortable(event string, exit int, stdout string) (answer, error) {
	if exit != 0 {
		return answer{}, fmt.Errorf("exit code %d", exit)
	}
	text := strings.Trim(stdout, " \t\r\n")
	if text == "" {
		return answer{}, nil
	}
	var members map[string]jsontext.Value
	if json.Unmarshal([]byte(text), &members) != nil || members == nil {
		return answer{}, errOutput
	}
	read := fields(members)
	keys := strings.Join(slices.Sorted(maps.Keys(members)), " ")
	decision, reason, context := read.text("decision"), read.text("reason"), read.text("additional_context")
	switch {
	case keys == "additional_context" && context != "" &&
		(event == "SessionStart" || event == "UserPromptSubmit" || event == "PostToolUse"):
		return answer{context: []string{context}}, nil
	case keys == "decision" && decision == "allow" && event == "PreToolUse":
		return answer{decision: allow}, nil
	case keys == "decision reason" && reason != "" &&
		(decision == "deny" && (event == "UserPromptSubmit" || event == "PreToolUse") ||
			decision == "continue" && event == "Stop"):
		return answer{decision: deny, reason: reason}, nil
	}
	return answer{}, errOutput
}
