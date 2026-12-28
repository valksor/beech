package server

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/testrepo"
)

// toolGuard is a guard whose package beds has a hook that asks its own server, for each tool that the matcher takes.
func toolGuard(t *testing.T, matcher string) *guard {
	t.Helper()
	g := guarded(t)
	g.files["beds/hooks/hooks.json"] = hooksFile(t, map[string]any{"PreToolUse": []any{
		hookGroup("mcp__plugin_beds.*", "pre"),
		map[string]any{"matcher": matcher, "hooks": []any{map[string]any{
			"type": "mcp_tool", "server": "plugin:beds:beds", "tool": "verdict",
			"input": map[string]any{
				"tool": "${tool_name}", "row": "${tool_input.row}", "all": "${tool_input}", "deep": []any{"x${missing}", 7},
			},
		}}},
	}})
	g.verdict("")
	g.publish()
	return g
}

// verdict is what the tool of the hook says.
func (g *guard) verdict(text string) {
	g.t.Helper()
	testrepo.Write(g.t, g.folder, map[string]string{"verdict-beds": text})
}

func hookAnswer(decision string) string {
	return `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"` + decision +
		`","permissionDecisionReason":"frost"}}`
}

// event sends a shell command of Claude Code to the hooks, as "beech hook" does.
func (g *guard) event(tools HookTools, input string) string {
	g.t.Helper()
	out, err := hooks.Run(context.Background(), hooks.Request{
		Client: hooks.ClaudeCode, Caller: g.caller, Env: os.Environ(), Call: tools.Call,
		Input: []byte(`{"hook_event_name":"PreToolUse","session_id":"s-1","cwd":"` + g.dir + `","tool_name":"Bash",` +
			`"tool_use_id":"t-1","tool_input":` + input + `}`),
		Clean: func(text string) string { return text },
	})
	if err != nil {
		g.t.Fatal(err)
	}
	return string(out)
}

const toolHook = "beds@shed/hook/PreToolUse:verdict"

// requiredTool has the matcher too, as "beech rule set" stores it.
const requiredTool = `{"hook":"` + toolHook + `","events":[{"event":"PreToolUse","matcher":"mcp__mine__.*"}]}`

func TestHookThatCallsATool(t *testing.T) {
	g := toolGuard(t, "mcp__mine__.*")
	client := connect(t, g.caller)
	dig := func() (text string, failed bool) {
		result := client.invoke("write_mine", tool("dig", map[string]any{"row": 2}))
		return said(result), result.IsError
	}

	g.verdict(hookAnswer("deny"))
	if text, failed := dig(); !failed || !strings.Contains(text, "frost") || len(g.logged("call mine dig")) != 0 {
		t.Errorf("deny: %s", text)
	}
	want := `call beds verdict {"all":"{\"row\":2}","deep":["x",7],"row":"2","tool":"mcp__mine__dig"}`
	if got := g.logged("call beds verdict"); len(got) != 1 || got[0] != want {
		t.Errorf("the input: %q", got)
	}
	// Other hooks see the call of the hook, and its server is the one that the agent uses.
	if got := g.inputs("pre"); len(got) != 1 || got[0]["tool_name"] != "mcp__plugin_beds_beds__verdict" {
		t.Errorf("the hooks around it: %v", got)
	}
	client.use(callRead, "beds__look")
	if got := g.logged("start beds"); len(got) != 1 {
		t.Errorf("starts of the server: %q", got)
	}

	for name, test := range map[string]struct{ verdict, pre, want string }{
		"allow":              {verdict: hookAnswer("allow"), want: "mine ran dig"},
		"nothing":            {want: "mine ran dig"},
		"a text":             {verdict: "all is well", want: "mine ran dig"},
		"its call is denied": {verdict: hookAnswer("deny"), pre: decides("deny", "no"), want: "a hook blocked its call"},
	} {
		g.verdict(test.verdict)
		g.does("pre", test.pre)
		if text, failed := dig(); failed || !strings.Contains(text, test.want) {
			t.Errorf("%s: %s", name, text)
		}
	}

	g.does("pre", "")
	g.require(requiredTool)
	for name, test := range map[string]struct {
		verdict, pre string
		denied       bool
	}{
		"allow":              {verdict: hookAnswer("allow")},
		"nothing":            {},
		"a text":             {verdict: "all is well", denied: true},
		"its call is denied": {pre: decides("deny", "no"), denied: true},
	} {
		g.verdict(test.verdict)
		g.does("pre", test.pre)
		if text, failed := dig(); failed != test.denied {
			t.Errorf("required, %s: %s", name, text)
		}
	}
}

// The hook gets what an agent with the same role gets, and a rule that requires it holds.
func TestHookThatCallsAToolFollowsTheRole(t *testing.T) {
	g := toolGuard(t, "mcp__mine__.*")
	g.approvals["server/mine"] = `["look"]`
	g.require(requiredTool)
	reader := g.caller
	reader.Role, reader.RoleGiven = "reader", true
	client := connect(t, reader)
	g.verdict(hookAnswer("allow"))
	client.refuse(callRead, "mine__look", "is not available here")
	g.approvals["beds"] = `["look","verdict"]`
	g.configure()
	client.use(callRead, "mine__look", "mine ran look")
}

// A hook that takes the call of itself ends, and is a failure.
func TestHookThatCallsAToolCannotLoop(t *testing.T) {
	g := toolGuard(t, "")
	client := connect(t, g.caller)
	g.verdict(hookAnswer("allow"))
	client.use("write_mine", "dig", "mine ran dig")
	if got := g.logged("call beds verdict"); len(got) != 1 {
		t.Errorf("%q", got)
	}
	g.require(requiredHook(toolHook))
	client.refuse("write_mine", "dig", "a hook blocked its call")
}

// "beech hook" has no connection yet, so the server starts for the event and ends after it.
func TestHookToolsStartAndEndAServer(t *testing.T) {
	g := toolGuard(t, "Bash")
	g.verdict(hookAnswer("deny"))
	tools := NewHookTools()
	out := g.event(tools, `{"command":"ls"}`)
	if err := tools.Close(); err != nil {
		t.Error(err)
	}
	if !strings.Contains(out, `"deny"`) || !strings.Contains(out, "frost") {
		t.Errorf("%q", out)
	}
	if got := g.logged("start beds"); len(got) != 1 {
		t.Errorf("%q", got)
	}
	gone(t, g.pids("beds"))
}
