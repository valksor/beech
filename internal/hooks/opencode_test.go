package hooks

import (
	"encoding/json/v2"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
)

func openCodeWorld(t *testing.T) *world {
	t.Helper()
	return newWorld(t, map[string]plugin{"bed": hooked(t, map[string][]group{
		"PreToolUse": {on("", "before")}, "PostToolUse": {on("", "after")}, "PostToolUseFailure": {on("", "failed")},
		"UserPromptSubmit": {on("", "prompt")}, "Stop": {on("", "stop")}, "SessionStart": {on("", "start")},
	})})
}

// bridge sends an event as the bridge does, and gives the answer that it gets.
func (w *world) bridge(event string, members map[string]any) bridged {
	w.t.Helper()
	got := w.ask(options{client: OpenCode}, w.event(event, members))
	var result bridged
	if err := json.Unmarshal([]byte(got.raw), &result, json.RejectUnknownMembers(true)); err != nil {
		w.t.Fatalf("%q: %v", got.raw, err)
	}
	return result
}

func TestToolsOfOpenCode(t *testing.T) {
	w := openCodeWorld(t)
	inside := filepath.Join(w.dir, "a.txt")
	for tool, test := range map[string]struct {
		server      string
		input, want map[string]any
		name        string
	}{
		"shell": {
			input: map[string]any{"command": "ls", "background": true}, name: "Bash",
			want: map[string]any{"command": "ls", "run_in_background": true},
		},
		"write": {
			input: map[string]any{"path": "a.txt", "content": "x"}, name: "Write",
			want: map[string]any{"file_path": inside, "content": "x"},
		},
		// The client reads "path", so a guard must not see the other one.
		"read": {input: map[string]any{"path": "/b.txt", "file_path": "/c.txt"}, name: "Read", want: map[string]any{"file_path": "/b.txt"}},
		"edit": {
			input: map[string]any{"path": "a.txt", "oldString": "x", "newString": "y", "replaceAll": true}, name: "Edit",
			want: map[string]any{"file_path": inside, "old_string": "x", "new_string": "y", "replace_all": true},
		},
		"grep": {
			input: map[string]any{"pattern": "x", "include": "*.go", "path": "a.txt"}, name: "Grep",
			want: map[string]any{"pattern": "x", "glob": "*.go", "path": inside},
		},
		"subagent": {
			input: map[string]any{"agent": "general", "prompt": "x"}, name: "Agent",
			want: map[string]any{"subagent_type": "general", "prompt": "x"},
		},
		"skill": {input: map[string]any{"id": "tidy"}, name: "Skill", want: map[string]any{"skill": "tidy"}},
		"verdict": {
			server: "plots", input: map[string]any{"path": "a.txt"}, name: "mcp__plots__verdict",
			want: map[string]any{"path": "a.txt"},
		},
		"patch": {
			server: "garden.db", input: map[string]any{}, name: "mcp__garden_db__patch", want: map[string]any{},
		},
		"execute": {input: map[string]any{"code": "x"}, name: "execute", want: map[string]any{"code": "x"}},
	} {
		members := map[string]any{"tool_name": tool, "tool_input": test.input, "tool_use_id": "t"}
		if test.server != "" {
			members["server"] = test.server
		}
		if answer := w.bridge("PreToolUse", members); !reflect.DeepEqual(answer, bridged{}) {
			t.Errorf("%s: %+v", tool, answer)
		}
		got := w.got("before")
		if got["tool_name"] != test.name || !reflect.DeepEqual(got["tool_input"], any(test.want)) {
			t.Errorf("%s: %v %v", tool, got["tool_name"], got["tool_input"])
		}
	}

	// Beech runs the hooks of its own tools itself.
	runs := w.count("before")
	w.ask(options{client: OpenCode}, w.event("PreToolUse", map[string]any{
		"tool_name": "load", "server": "beech", "tool_input": map[string]any{"name": "x"},
	}))
	if w.count("before") != runs {
		t.Error("a hook ran twice for a tool of Beech")
	}
}

func TestAnswersForOpenCode(t *testing.T) {
	w := openCodeWorld(t)
	write := map[string]any{"tool_name": "write", "tool_input": map[string]any{"path": "a.txt", "content": "x"}}
	w.does("before", says(deny, "keep it"))
	if got := w.bridge("PreToolUse", write); got.Deny != "keep it" || got.Input != nil {
		t.Errorf("a deny: %+v", got)
	}
	w.does("before", `echo '{"continue": false, "stopReason": "enough"}'`)
	if got := w.bridge("PreToolUse", write); got.Deny != "enough" || !got.End {
		t.Errorf("the end of the turn: %+v", got)
	}
	w.does("before", `echo '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow",`+
		`"additionalContext":"seen","updatedInput":{"file_path":"/b.txt","content":"y"}}}'`)
	if got := w.bridge("PreToolUse", write); string(got.Input) != `{"content":"y","path":"/b.txt"}` || got.Context != "seen" {
		t.Errorf("a changed input: %+v %s", got, got.Input)
	}
	// OpenCode cannot ask for a hook, so a person is not there.
	w.does("before", says(ask, "sure?"))
	if got := w.bridge("PreToolUse", write); got.Deny == "" {
		t.Errorf("an ask: %+v", got)
	}

	shell := func(code int) map[string]any {
		return map[string]any{
			"tool_name": "shell", "tool_input": map[string]any{"command": "ls"},
			"tool_response": map[string]any{"exitCode": code, "output": "frost\n"},
		}
	}
	w.does("after", `echo '{"decision":"block","reason":"look","hookSpecificOutput":{"hookEventName":"PostToolUse",`+
		`"additionalContext":"more","updatedToolOutput":"new"}}'`)
	if got := w.bridge("PostToolUse", shell(0)); got.Context != "look\n\nmore" || got.Result != "new" || got.Deny != "" {
		t.Errorf("after a call: %+v", got)
	}
	if got := w.got("after")["tool_response"].(map[string]any); got["stdout"] != "frost\n" {
		t.Errorf("the result: %v", got)
	}
	w.bridge("PostToolUse", shell(3))
	if got := w.got("failed"); got["error"] != "Exit code 3\nfrost" || w.count("after") != 1 {
		t.Errorf("a command that failed: %v", got)
	}

	w.does("prompt", "echo no >&2; exit 2")
	if got := w.bridge("UserPromptSubmit", map[string]any{"prompt": "x"}); got.Deny != "no" {
		t.Errorf("a refused prompt: %+v", got)
	}
	w.does("stop", "echo go on >&2; exit 2")
	if got := w.bridge("Stop", map[string]any{"stop_hook_active": false}); got.Again != "go on" {
		t.Errorf("a refused stop: %+v", got)
	}
	w.does("stop", `echo '{"decision": "approve", "reason": "fine"}'`)
	if got := w.bridge("Stop", map[string]any{"stop_hook_active": false}); got.Again != "" {
		t.Errorf("a stop that a hook allows: %+v", got)
	}
	w.does("stop", `echo '{"continue": false}'`)
	if got := w.bridge("Stop", map[string]any{"stop_hook_active": false}); got.Again != "" || !got.End {
		t.Errorf("a stop that counts: %+v", got)
	}
}

func TestPatchOfOpenCode(t *testing.T) {
	w := openCodeWorld(t)
	members := map[string]any{"tool_name": "patch", "tool_input": map[string]any{"patchText": patch}, "tool_use_id": "p"}
	w.does("before", `case "$input" in *three.txt*) `+says(deny, "keep it")+`;; esac`)
	if got := w.bridge("PreToolUse", members); got.Deny != "keep it" || w.count("before") != 5 {
		t.Errorf("%d runs: %+v", w.count("before"), got)
	}
	// Nothing hides in a patch that Beech cannot read.
	w.configure(config.Config{Rules: []config.Rule{func() config.Rule {
		rule := w.rule("bed")
		rule.Required = []config.Required{required(key("bed") + "/hook/PreToolUse:before.sh")}
		return rule
	}()}})
	members["tool_input"] = map[string]any{"patchText": "no patch"}
	if got := w.bridge("PreToolUse", members); !strings.Contains(got.Deny, "patch") {
		t.Errorf("a broken patch: %+v", got)
	}
}
