package hooks

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
)

// The bridge of OpenCode sends the names of the events and of their members as Claude Code has them. The tool, its
// input and its result are as OpenCode has them, and this file gives them the form of Claude Code.

// openCodeEvents are those that the bridge sends.
var openCodeEvents = []string{
	"SessionStart", "SessionEnd", "UserPromptSubmit", "PreToolUse", "PostToolUse", "PostToolUseFailure", "Stop",
	"SubagentStart", "SubagentStop",
}

// openCodeTool is a tool of OpenCode in Claude Code: its name, and the members of its input with another name.
type openCodeTool struct {
	name    string
	members map[string]string
}

var openCodeTools = map[string]openCodeTool{
	"shell": {"Bash", map[string]string{"background": "run_in_background"}},
	"write": {"Write", map[string]string{"path": "file_path"}},
	"read":  {"Read", map[string]string{"path": "file_path"}},
	"edit": {"Edit", map[string]string{
		"path": "file_path", "oldString": "old_string", "newString": "new_string", "replaceAll": "replace_all",
	}},
	"patch":     {"apply_patch", map[string]string{"patchText": "command"}},
	"grep":      {"Grep", map[string]string{"include": "glob"}},
	"glob":      {"Glob", nil},
	"webfetch":  {"WebFetch", nil},
	"websearch": {"WebSearch", nil},
	"question":  {"AskUserQuestion", nil},
	"skill":     {"Skill", map[string]string{"id": "skill"}},
	"subagent":  {"Agent", map[string]string{"agent": "subagent_type"}},
}

// patches reports whether the client changes files with patches in the form of Codex.
func patches(client string) bool { return client == Codex || client == OpenCode }

// fromOpenCode gives an event of a tool of OpenCode the form of Claude Code.
func fromOpenCode(event fields) (fields, error) {
	if !toolEvent(event.text("hook_event_name")) {
		return event, nil
	}
	native := event.text("tool_name")
	tool, ok := openCodeTools[native]
	if server := event.text("server"); server != "" {
		tool, ok = openCodeTool{name: "mcp__" + catalog.ClaudeWord(server) + "__" + catalog.ClaudeWord(native)}, true
	}
	if !ok {
		return event, nil
	}
	set := map[string]any{"tool_name": tool.name}
	var input fields
	// reason: an input that is no object has no members to name
	if json.Unmarshal(event["tool_input"], &input, lenient) == nil && input != nil {
		input = input.renamed(tool.members)
		for _, member := range []string{"file_path", "path"} {
			if path := input.text(member); path != "" && !filepath.IsAbs(path) && event.text("server") == "" {
				var err error
				if input, err = input.with(member, filepath.Join(event.text("cwd"), path)); err != nil {
					return nil, err
				}
			}
		}
		set["tool_input"] = input
	}
	if native == "shell" && event.text("server") == "" {
		if err := shellResult(event, set); err != nil {
			return nil, err
		}
	}
	if result := event["tool_response"]; native == "patch" && len(result) > 0 {
		text := event.text("tool_response")
		if text == "" {
			text = string(result)
		}
		// Codex says here that a patch worked. OpenCode has another event for one that did not.
		set["tool_response"] = "Exit code: 0\n" + text
	}
	for _, member := range []string{"tool_name", "tool_input", "tool_response", "hook_event_name", "error"} {
		value, ok := set[member]
		if !ok {
			continue
		}
		var err error
		if event, err = event.with(member, value); err != nil {
			return nil, err
		}
	}
	return event, nil
}

// shellResult gives the result of a command its form. OpenCode has no failure for a command that ends with another
// exit code than 0, and Claude Code has.
func shellResult(event fields, set map[string]any) error {
	var result struct {
		Exit   jsontext.Value `json:"exitCode"`
		Output string         `json:"output"`
	}
	if event.text("hook_event_name") != "PostToolUse" ||
		json.Unmarshal(event["tool_response"], &result, lenient) != nil {
		return nil // reason: the hook then gets what OpenCode sent
	}
	if code := string(result.Exit); code != "" && code != "0" && code != "null" {
		set["hook_event_name"] = "PostToolUseFailure"
		set["error"] = strings.TrimSpace("Exit code " + code + "\n" + result.Output)
		return nil
	}
	set["tool_response"] = map[string]any{
		"stdout": result.Output, "stderr": "", "interrupted": false, "isImage": false,
	}
	return nil
}

// renamed is a copy with other names of the members. A member that already has such a name loses against the renamed
// one, which is what the client reads: else an agent could show a guard another path.
func (f fields) renamed(names map[string]string) fields {
	result := maps.Clone(f)
	for from := range names {
		delete(result, from)
	}
	for from, to := range names {
		if value, ok := f[from]; ok {
			result[to] = value
		}
	}
	return result
}

// toOpenCode gives a changed input the names of the members in OpenCode.
func toOpenCode(tool string, input jsontext.Value) (jsontext.Value, error) {
	var members fields
	if json.Unmarshal(input, &members, lenient) != nil || members == nil {
		return nil, fmt.Errorf("a changed input of %s is not a JSON object", tool)
	}
	for _, known := range openCodeTools {
		if known.name != tool {
			continue
		}
		back := map[string]string{}
		for own, name := range known.members {
			back[name] = own
		}
		members = members.renamed(back)
	}
	result, err := json.Marshal(members, lenient, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("encode the changed input of %s: %w", tool, err)
	}
	return result, nil
}

// bridged is the answer for the bridge.
type bridged struct {
	// Deny is why a call or a prompt must not go on.
	Deny string `json:"deny,omitzero"`
	// End ends the turn.
	End bool `json:"end,omitzero"`
	// Again is what the agent gets when it must go on.
	Again   string         `json:"again,omitzero"`
	Context string         `json:"context,omitzero"`
	Input   jsontext.Value `json:"input,omitzero"`
	// Result takes the place of that of the tool.
	Result string `json:"result,omitzero"`
}

func (r *runner) bridgeReply(v verdict) ([]byte, error) {
	name := r.event.name
	switch {
	case v.decision != deny:
		v.reasons = nil // reason: an allow can have one too, and it is not for the agent
	case len(v.reasons) == 0:
		v.reasons = []string{neutral}
	}
	answer := bridged{End: v.stop, Context: joined(v.contexts)}
	var err error
	switch {
	case name == "PreToolUse" || name == "UserPromptSubmit":
		switch {
		case v.stop || v.decision == deny:
			// The bridge ends a turn only after it stopped the call or the prompt.
			answer.Deny, answer.Context = joined(append(slices.Clone(v.reasons), v.stopReasons...)), ""
			if answer.Deny == "" {
				answer.Deny = neutral
			}
		case v.input != nil:
			answer.Input, err = toOpenCode(r.event.fields.text("tool_name"), v.input)
		}
	case stops(name):
		if answer.Context = ""; !v.stop {
			answer.Again = joined(append(slices.Clone(v.reasons), v.contexts...))
		}
	default:
		answer.Context = joined(append(slices.Clone(v.reasons), v.contexts...))
		var replaced []string
		replaced, err = replacedOutput(v.specific)
		answer.Result = joined(replaced)
	}
	if err != nil {
		return nil, err
	}
	return answer.encode()
}

func (b bridged) encode() ([]byte, error) {
	result, err := encode(b)
	return append(result, '\n'), err
}
