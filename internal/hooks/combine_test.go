package hooks

import (
	"context"
	"encoding/json/v2"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
)

func TestCombination(t *testing.T) {
	w := newWorld(t, map[string]plugin{
		"a": hooked(t, map[string][]group{"PreToolUse": {on("", "first")}}),
		"b": hooked(t, map[string][]group{"PreToolUse": {on("", "second", "third")}}),
	})
	names := []string{"first", "second", "third"}
	send := func(does map[string]string) reply {
		for _, name := range names {
			w.does(name, does[name])
		}
		return w.claude("PreToolUse", bash("old"))
	}
	runs := func(what string, want ...int) {
		t.Helper()
		for i, name := range names {
			if got := w.count(name); got != want[i] {
				t.Errorf("%s: %s ran %d times, want %d", what, name, got, want[i])
			}
		}
	}
	for name, test := range map[string]struct {
		does          map[string]string
		decision, why string
	}{
		"allow and deny": {map[string]string{"first": says(allow, "yes"), "second": says(deny, "no")}, deny, "no"},
		"deny and allow": {map[string]string{"first": says(deny, "no"), "second": says(allow, "yes")}, deny, "no"},
		"ask and allow":  {map[string]string{"first": says(allow, "yes"), "second": says(ask, "sure?")}, deny, AskText},
		"two asks":       {map[string]string{"first": says(ask, "one?"), "second": says(ask, "two?")}, deny, AskText},
		"two denies, in order": {
			map[string]string{"third": says(deny, "c"), "second": says(deny, "b"), "first": says(deny, "a")},
			deny, "a\n\nb\n\nc",
		},
		"allows": {map[string]string{"first": says(allow, "yes"), "third": says(allow, "too")}, allow, "yes\n\ntoo"},
	} {
		got := send(test.does)
		if got.decided() != test.decision || got.why() != test.why {
			t.Errorf("%s: %q", name, got.raw)
		}
		runs(name, 1, 1, 1)
	}
	got := send(map[string]string{"first": says(ask, "one?"), "second": says(ask, "two?")})
	for _, text := range []string{"a@garden asked for a person: one?", "b@garden asked for a person: two?"} {
		if !strings.Contains(got.SystemMessage, text) {
			t.Errorf("two asks: %q", got.SystemMessage)
		}
	}

	// One change: the others run again with the new input, and an allow for the old one is gone.
	context := func(text string) string {
		return `printf '%s' '{"hookSpecificOutput":{"hookEventName":"PreToolUse","additionalContext":"` + text + `"}}'`
	}
	seen := `case "$input" in *new*) ` + context("sees new") + `;; *) ` + says(allow, "old is fine") + `;; esac`
	got = send(map[string]string{"first": changes("new"), "second": seen})
	if got.decided() != allow || got.Specific.UpdatedInput["command"] != "new" || got.why() != "" ||
		got.Specific.Context != "sees new" {
		t.Errorf("one change: %q", got.raw)
	}
	runs("one change", 1, 2, 2)
	if input := w.got("second")["tool_input"].(map[string]any)["command"]; input != "new" {
		t.Errorf("the second run had %v", input)
	}

	// An ask for the old input stays.
	got = send(map[string]string{"first": changes("new"), "second": `case "$input" in *new*) :;; *) ` +
		says(ask, "old?") + `;; esac`})
	if got.decided() != deny || got.why() != AskText {
		t.Errorf("an ask of round 1: %q", got.raw)
	}

	rule := w.rule("a", "b")
	rule.Required = []config.Required{required(key("b") + "/hook/third.sh")}
	w.rules(rule)
	got = send(map[string]string{
		"first": changes("new"), "third": `case "$input" in *new*) ` + says(deny, "not new") + `;; esac`,
	})
	if got.decided() != deny || got.why() != "not new" || got.Specific.UpdatedInput != nil {
		t.Errorf("a change that a required hook denies: %q", got.raw)
	}
	runs("a denied change", 1, 2, 2)

	got = send(map[string]string{"first": changes("same"), "second": changes("same")})
	if got.decided() != deny || !strings.Contains(got.why(), "second.sh of b@garden both changed") ||
		!strings.Contains(got.why(), "first.sh of a@garden") || got.Specific.UpdatedInput != nil {
		t.Errorf("two changes: %q", got.raw)
	}
	runs("two changes", 1, 1, 1)

	got = send(map[string]string{
		"first": changes("new"), "second": `case "$input" in *new*) ` + changes("newer") + `;; esac`,
	})
	if got.decided() != deny || !strings.Contains(got.why(), "second.sh of b@garden changed the input again") {
		t.Errorf("a further change: %q", got.raw)
	}
	runs("a further change", 1, 2, 2)

	got = send(map[string]string{"first": says(deny, "no"), "second": changes("new")})
	if got.decided() != deny || got.why() != "no" {
		t.Errorf("a deny in round 1: %q", got.raw)
	}
	runs("a deny in round 1", 1, 1, 1)
}

func TestSeveralTexts(t *testing.T) {
	w := newWorld(t, map[string]plugin{
		"a": hooked(t, map[string][]group{"Stop": {on("", "first")}, "SessionStart": {on("startup", "start")}}),
		"b": hooked(t, map[string][]group{"Stop": {on("", "second")}, "SessionStart": {on("", "more")}}),
	})
	w.does("start", "echo one")
	w.does("more", `printf '%s' '{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"two",`+
		`"sessionTitle":"beds"},"terminalSequence":"bell"}'`)
	got := w.claude("SessionStart", map[string]any{"source": "startup"})
	if got.Specific.Context != "one\n\ntwo" || got.Specific.Title != "beds" || got.Sequence != "bell" {
		t.Errorf("%q", got.raw)
	}
	w.does("start", "echo one")
	if w.claude("SessionStart", map[string]any{"source": "resume"}); w.count("start") != 0 {
		t.Error("the matcher of the source is not read")
	}

	stop := map[string]any{"stop_hook_active": false}
	w.does("first", `printf '%s' '{"decision":"block","reason":"go on"}'`)
	w.does("second", `printf '%s' '{"continue":false,"stopReason":"enough"}'`)
	if got = w.claude("Stop", stop); got.Decision != "" || got.Continue == nil || *got.Continue || got.StopReason != "enough" {
		t.Errorf("continue false and a block: %q", got.raw)
	}
}

func TestIf(t *testing.T) {
	only := func(name, condition string) group {
		return group{Hooks: []map[string]any{with(command(name), map[string]any{"if": condition})}}
	}
	w := newWorld(t, map[string]plugin{"a": hooked(t, map[string][]group{
		"PreToolUse": {only("git", "Bash(git *)")}, "Stop": {only("stop", "Bash(git *)")},
	})})
	for line, runs := range map[string]int{"npm test && git push": 1, "npm test": 0} {
		w.does("git", "")
		w.claude("PreToolUse", bash(line))
		if got := w.count("git"); got != runs {
			t.Errorf("%q: ran %d times", line, got)
		}
	}
	w.does("stop", "")
	if w.claude("Stop", bash("git push")); w.count("stop") != 0 {
		t.Error(`a hook with "if" ran for an event without a tool`)
	}
}

// A "Bash" matcher also takes a command of the Monitor tool, but cannot allow or change it.
func TestMonitor(t *testing.T) {
	w := newWorld(t, map[string]plugin{"a": hooked(t, map[string][]group{"PreToolUse": {on("Bash", "guard")}})})
	monitor := map[string]any{"tool_name": "Monitor", "tool_input": map[string]any{"command": "tail x"}}
	for do, want := range map[string]string{says(deny, "no"): deny, says(allow, "yes"): "", changes("new"): ""} {
		w.does("guard", do)
		got := w.claude("PreToolUse", monitor)
		if got.decided() != want || got.Specific.UpdatedInput != nil || w.got("guard")["tool_name"] != "Bash" {
			t.Errorf("%s: %q", do, got.raw)
		}
	}
}

func TestAsyncHookAndTotalLimit(t *testing.T) {
	later := with(command("later"), map[string]any{"async": true})
	w := newWorld(t, map[string]plugin{"a": hooked(t, map[string][]group{
		"SessionEnd": {on("", "slow"), {Hooks: []map[string]any{later}}},
	})})
	w.does("slow", "sleep 30")
	w.does("later", "")
	// Codex gives the entry of Beech 3 seconds at the end of a session, which is less than the limit of one hook.
	got := w.ask(options{client: Codex}, w.event("SessionEnd"))
	if !strings.Contains(got.SystemMessage, "the time limit of all hooks was reached") {
		t.Errorf("%q", got.raw)
	}
	// The async hook is not one of them: it runs after the answer.
	w.settle()
	if w.count("later") != 1 {
		t.Errorf("the async hook ran %d times", w.count("later"))
	}
}

// A required hook that is still running at the total limit is a deny, and Beech answers before the client gives up.
func TestRequiredHookAtTheTotalLimit(t *testing.T) {
	for _, client := range []string{ClaudeCode, Codex} {
		for _, event := range Events(client) {
			if limit := Limits(client, event); limit.Total <= 0 || limit.Total >= limit.Entry {
				t.Errorf("%s %s: Beech has %v of the %v of the client", client, event, limit.Total, limit.Entry)
			}
		}
	}
	w := newWorld(t, map[string]plugin{"a": pre(t, "slow")})
	rule := w.rule("a")
	rule.Required = []config.Required{required(key("a") + "/hook/slow.sh")}
	w.rules(rule)
	w.does("slow", "sleep 30")
	input, err := json.Marshal(w.event("PreToolUse", bash("ls")), json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	// The limit of the client is minutes long, so the test gives the run a shorter one.
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	out, err := Run(ctx, Request{
		Client: ClaudeCode, Input: input, Env: w.env, Clean: func(text string) string { return text },
		Caller: catalog.Caller{Dir: w.dir, Role: scope.DefaultRole},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(out); !strings.Contains(got, `"permissionDecision":"deny"`) ||
		!strings.Contains(got, "the time limit of all hooks was reached") {
		t.Errorf("%q", got)
	}
}

func TestAsk(t *testing.T) {
	w := newWorld(t, map[string]plugin{"a": pre(t, "first")})
	w.does("first", says(ask, "sure?"))
	got := w.claude("PreToolUse", bash("ls"))
	want := "Beech blocked this. A yes in the chat does not unblock it. A person must do it outside the agent."
	if got.decided() != deny || got.why() != want ||
		got.SystemMessage != "Beech: PreToolUse:first.sh of a@garden asked for a person: sure?" {
		t.Errorf("%q", got.raw)
	}
	if got = w.ask(options{ask: true}, w.event("PreToolUse", bash("ls"))); got.decided() != ask || got.why() != "sure?" {
		t.Errorf("with --ask: %q", got.raw)
	}
	_, err := Run(t.Context(), Request{Client: Codex, Ask: true})
	if err == nil || !strings.Contains(err.Error(), `Codex continues with the call after an "ask"`) {
		t.Errorf("Codex with --ask: %v", err)
	}
}

func TestToolsOfBeech(t *testing.T) {
	w := newWorld(t, map[string]plugin{"a": pre(t, "first")})
	for name, test := range map[string]struct {
		client string
		event  map[string]any
		runs   int
	}{
		"Claude Code": {ClaudeCode, map[string]any{"tool_name": "mcp__beech__load"}, 0},
		"Codex":       {Codex, map[string]any{"tool_name": "mcp__beech__load"}, 0},
		"a server of the project with that name": {ClaudeCode, map[string]any{
			"tool_name": "mcp__beech__load", "mcp_server": map[string]any{"name": "beech", "source": "project"},
		}, 1},
		"a local one": {ClaudeCode, map[string]any{
			"tool_name": "mcp__beech__load", "mcp_server": map[string]any{"name": "beech", "source": "local"},
		}, 1},
		"the one of a user": {ClaudeCode, map[string]any{
			"tool_name": "mcp__beech__load", "mcp_server": map[string]any{"name": "beech", "source": "user"},
		}, 0},
	} {
		w.does("first", "")
		w.ask(options{client: test.client}, w.event("PreToolUse", test.event))
		if got := w.count("first"); got != test.runs {
			t.Errorf("%s: ran %d times", name, got)
		}
	}
}

func TestPromptOfBeech(t *testing.T) {
	bed := hooked(t, map[string][]group{"UserPromptExpansion": {on("bed:sow", "expand")}})
	bed["commands/sow.md"] = "---\ndescription: sow\n---\nSow.\n"
	w := newWorld(t, map[string]plugin{"bed": bed})
	prompt := map[string]any{
		"command_name": "mcp__beech__bed:sow", "command_args": "beans now", "command_source": "mcp",
		"expansion_type": "mcp_prompt", "prompt": "/mcp__beech__bed:sow beans now",
	}
	w.does("expand", "")
	w.claude("UserPromptExpansion", prompt)
	got := w.got("expand")
	for member, want := range map[string]string{
		"command_name": "bed:sow", "expansion_type": "slash_command", "command_source": "plugin",
		"prompt": "/bed:sow beans now", "command_args": "beans now",
	} {
		if got[member] != want {
			t.Errorf("%s is %v, want %q", member, got[member], want)
		}
	}
	// A prompt that Beech does not offer passes unchanged, so the matcher of the command does not take it.
	prompt["command_name"] = "mcp__beech__bed:none"
	w.does("expand", "")
	if w.claude("UserPromptExpansion", prompt); w.count("expand") != 0 {
		t.Errorf("an unknown prompt: %v", w.got("expand"))
	}
}

func TestOtherAnswersOfClaude(t *testing.T) {
	w := newWorld(t, map[string]plugin{"a": hooked(t, map[string][]group{
		"PermissionRequest": {on("", "permit")}, "PreCompact": {on("", "compact")},
		"UserPromptSubmit": {on("", "submit")}, "PostToolUse": {on("", "after")}, "SessionEnd": {on("", "end")},
	})})
	w.does("permit", `printf '%s' '{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":`+
		`{"behavior":"allow","updatedInput":{"command":"new"}}}}'`)
	got := w.claude("PermissionRequest", bash("ls"))
	if got.decided() != allow || got.Specific.Decision.UpdatedInput["command"] != "new" {
		t.Errorf("a permission: %q", got.raw)
	}
	w.does("permit", "echo no >&2; exit 2")
	if got = w.claude("PermissionRequest", bash("ls")); got.raw != "" {
		t.Errorf("exit 2 of a permission is no decision: %q", got.raw)
	}
	w.does("compact", "echo keep the beds")
	if got = w.claude("PreCompact", map[string]any{"trigger": "auto"}); got.raw != "keep the beds" {
		t.Errorf("instructions of a compaction: %q", got.raw)
	}
	w.does("compact", "echo not now >&2; exit 2")
	if got = w.claude("PreCompact", map[string]any{"trigger": "auto"}); got.decided() != deny || got.why() != "not now" {
		t.Errorf("a blocked compaction: %q", got.raw)
	}
	w.does("submit", "echo not that >&2; exit 2")
	if got = w.claude("UserPromptSubmit"); got.decided() != deny || got.why() != "not that" {
		t.Errorf("a blocked prompt: %q", got.raw)
	}
	w.does("after", `printf '%s' '{"hookSpecificOutput":{"hookEventName":"PostToolUse","updatedToolOutput":"cut"}}'`)
	if got = w.claude("PostToolUse", bash("ls")); !strings.Contains(got.raw, `"updatedToolOutput":"cut"`) {
		t.Errorf("a new output: %q", got.raw)
	}
	w.does("end", "echo bye >&2; exit 2")
	if got = w.claude("SessionEnd", map[string]any{"reason": "clear"}); got.decided() != "" || got.SystemMessage != "bye" {
		t.Errorf("exit 2 at the end: %q", got.raw)
	}
}
