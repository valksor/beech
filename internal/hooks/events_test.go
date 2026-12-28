package hooks

import (
	"encoding/json/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/pkgformat"
)

// Each newer event with a deny, an exit code 2 and an answer of its own, as Claude Code 2.1.358 takes them.
func TestNewerEvents(t *testing.T) {
	events := map[string]map[string]any{
		"Setup": {"trigger": "init"}, "InstructionsLoaded": {"load_reason": "session_start"},
		"PermissionDenied": bash("ls"), "Interrupt": {"source": "user"}, "PostToolBatch": {"tool_calls": []any{}},
		"TaskCreated": {"task_id": "1"}, "TaskCompleted": {"task_id": "1"}, "TeammateIdle": {"teammate_name": "mate"},
		"ConfigChange": {"source": "user_settings"}, "PreModelSwitch": {"to_model": "claude-opus-4-6"},
		"Elicitation": {"mcp_server_name": "asker"}, "ElicitationResult": {"mcp_server_name": "asker"},
	}
	// The matcher of each event sees its field. An event without one ignores the matcher.
	matchers := map[string]string{
		"Setup": "init", "InstructionsLoaded": "session_start", "PermissionDenied": "Bash", "Interrupt": "user",
		"ConfigChange": "user_settings", "PreModelSwitch": "claude-opus-4-6", "Elicitation": "asker", "ElicitationResult": "asker",
	}
	groups := map[string][]group{}
	for event := range events {
		groups[event] = []group{on(matchers[event], strings.ToLower(event))}
		if matchers[event] != "" {
			groups[event] = append(groups[event], on("other", "never"))
		}
	}
	w := newWorld(t, map[string]plugin{"bed": hooked(t, groups)})
	w.rules(w.rule("bed"))
	send := func(event, does string) string {
		t.Helper()
		w.does(strings.ToLower(event), does)
		return w.claude(event, events[event]).raw
	}
	same := func(got, want string) bool {
		t.Helper()
		var first, second any
		if got == "" || json.Unmarshal([]byte(got), &first) != nil || json.Unmarshal([]byte(want), &second) != nil {
			return false
		}
		return reflect.DeepEqual(first, second)
	}
	specific := func(event, members string) string {
		return `{"hookSpecificOutput":{"hookEventName":"` + event + `",` + members + `}}`
	}
	block := `{"decision":"block","reason":"frost"}`
	quiet := []string{"Setup", "InstructionsLoaded", "PermissionDenied", "Interrupt"}
	loud := []string{"PostToolBatch", "TaskCreated", "TaskCompleted", "TeammateIdle", "ConfigChange"}
	for _, event := range slices.Concat(quiet, loud) {
		for _, does := range []string{exits("", 2, "frost"), exits(block, 0, "")} {
			if got := send(event, does); slices.Contains(quiet, event) != (got == "") || got != "" && !same(got, block) {
				t.Errorf("%s: %s", event, got)
			}
		}
	}
	for _, event := range []string{"Elicitation", "ElicitationResult"} {
		decline := specific(event, `"action":"decline"`)
		both := `{"decision":"block","hookSpecificOutput":{"hookEventName":"` + event + `","action":"accept","content":{}}}`
		for _, does := range []string{
			exits("", 2, "frost"), exits(block, 0, ""), exits(decline, 0, ""), exits(both, 0, ""),
		} {
			if got := send(event, does); !same(got, decline) {
				t.Errorf("%s: %s", event, got)
			}
		}
		for _, answer := range []string{`"action":"accept","content":{"bed":"north"}`, `"action":"cancel"`} {
			if got := send(event, exits(specific(event, answer), 0, "")); !same(got, specific(event, answer)) {
				t.Errorf("%s: %s", event, got)
			}
		}
	}
	for decision, want := range map[string]string{
		"allow": `"permissionDecision":"allow","permissionDecisionReason":"frost"`,
		"deny":  `"permissionDecision":"deny","permissionDecisionReason":"frost"`,
		// Nobody can be asked.
		"ask": `"permissionDecision":"deny","permissionDecisionReason":"` + AskText + `"`,
	} {
		does := exits(specific("PreModelSwitch", `"permissionDecision":"`+decision+`","permissionDecisionReason":"frost"`), 0, "")
		if got := send("PreModelSwitch", does); !strings.Contains(got, want) {
			t.Errorf("%s: %s", decision, got)
		}
	}
	if got := send("PostToolBatch", exits(specific("PostToolBatch", `"additionalContext":"dry"`), 0, "")); !same(got,
		specific("PostToolBatch", `"additionalContext":"dry"`)) {
		t.Errorf("context: %s", got)
	}
	if got := send("PermissionDenied", exits(specific("PermissionDenied", `"retry":true`), 0, "")); !same(got,
		specific("PermissionDenied", `"retry":true`)) {
		t.Errorf("retry: %s", got)
	}
	if w.count("never") != 0 {
		t.Error("a hook with another matcher ran")
	}
	for event := range events {
		if pkgformat.Since["event "+event] == 0 {
			t.Errorf("%s runs without a new approval", event)
		}
	}
}

// Claude Code keeps the model when a hook is too slow to say if it may change, and goes on after another slow hook.
func TestSlowHookOfAModel(t *testing.T) {
	groups := map[string][]group{}
	for _, event := range []string{"PreModelSwitch", "PreToolUse"} {
		groups[event] = []group{{Hooks: []map[string]any{with(command("slow"), map[string]any{"timeout": 1})}}}
	}
	w := newWorld(t, map[string]plugin{"bed": hooked(t, groups)})
	w.does("slow", "sleep 30")
	if got := w.claude("PreModelSwitch", map[string]any{"to_model": "b"}); got.decided() != deny {
		t.Errorf("slow: %s", got.raw)
	}
	if got := w.claude("PreToolUse", bash("ls")); got.decided() != "" {
		t.Errorf("a slow hook of a tool: %s", got.raw)
	}
	// Only a slow hook blocks. One that fails does not.
	w.does("slow", "exit 1")
	if got := w.claude("PreModelSwitch", map[string]any{"to_model": "b"}); got.decided() != "" {
		t.Errorf("failed: %s", got.raw)
	}
}
