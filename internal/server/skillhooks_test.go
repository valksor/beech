package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/hooks"
)

// tidy is a skill whose own hooks guard the tool "dig", and say something once after a call.
const tidy = `---
description: Tidy
hooks:
  PreToolUse:
    - matcher: mcp__mine__dig|Bash
      hooks:
        - type: command
          command: echo tidy first >&2; exit 2
  PostToolUse:
    - matcher: mcp__mine__.*
      hooks:
        - type: command
          command: sh "${CLAUDE_PLUGIN_ROOT}/h/once.sh"
          once: true
---
Tidy up.
`

func skilled(t *testing.T) *guard {
	t.Helper()
	g := guarded(t)
	g.files["beds/skills/tidy/SKILL.md"] = tidy
	g.files["beds/h/once.sh"] = steeredScript("once")
	g.publish()
	return g
}

// inClaude is what Claude Code sends in "_meta" of a call, after "beech hook" got the event of the call.
func (g *guard) inClaude(session, call string) mcp.Meta {
	g.t.Helper()
	g.sends(session, `"hook_event_name":"PreToolUse","tool_name":"mcp__beech__load","tool_input":{},"tool_use_id":"`+call+`"`)
	return mcp.Meta{"claudecode/toolUseId": call}
}

// sends gives an event of Claude Code to "beech hook".
func (g *guard) sends(session, members string) string {
	g.t.Helper()
	out, err := hooks.Run(context.Background(), hooks.Request{
		Client: hooks.ClaudeCode, Caller: g.caller, Env: os.Environ(), Clean: func(text string) string { return text },
		Input: []byte(`{"session_id":"` + session + `","cwd":"` + g.dir + `",` + members + `}`),
	})
	if err != nil {
		g.t.Fatal(err)
	}
	return string(out)
}

func TestSkillHooksRunAfterTheSkillIsLoaded(t *testing.T) {
	g := skilled(t)
	client := connect(t, g.caller)
	dig := func(meta mcp.Meta) string { return said(client.with(meta, "write_mine", tool("dig"))) }
	load := map[string]any{"name": "beds:tidy"}
	const ls = `"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"ls"},"tool_use_id":"b"`

	// Without a load, after a denied one and after that of one file, nothing guards.
	g.does("pre", "echo no >&2; exit 2")
	if result := client.with(g.inClaude("s-1", "c-1"), "load", load); !result.IsError {
		t.Error("the load was not denied")
	}
	g.does("pre", "")
	client.with(g.inClaude("s-1", "c-2"), "load", map[string]any{"name": "beds:s", "file": "notes.md"})
	if text := dig(g.inClaude("s-1", "c-3")); !strings.Contains(text, "mine ran dig") {
		t.Errorf("before the load: %s", text)
	}

	if text := said(client.with(g.inClaude("s-1", "c-4"), "load", load)); strings.Contains(text, "do not run") {
		t.Errorf("a known session: %s", text)
	}
	if text := dig(g.inClaude("s-1", "c-5")); !strings.Contains(text, "tidy first") {
		t.Errorf("after the load: %s", text)
	}
	if out := g.sends("s-1", ls); !strings.Contains(out, "tidy first") {
		t.Errorf("a tool of the client: %q", out)
	}
	// Another session did not load it, and a call without a session has no hooks of skills.
	for name, meta := range map[string]mcp.Meta{"another": g.inClaude("s-2", "c-6"), "none": nil} {
		if text := dig(meta); !strings.Contains(text, "mine ran dig") {
			t.Errorf("%s: %s", name, text)
		}
	}
	if out := g.sends("s-2", ls); out != "" {
		t.Errorf("another session: %q", out)
	}

	// "/clear" and the end of the client end them.
	g.sends("s-1", `"hook_event_name":"SessionEnd","reason":"clear"`)
	if text := dig(g.inClaude("s-1", "c-7")); !strings.Contains(text, "mine ran dig") {
		t.Errorf("after the end: %s", text)
	}
	if text := said(client.with(nil, "load", load)); !strings.Contains(text, "does not know the session") ||
		!strings.Contains(text, "Tidy up.") {
		t.Errorf("an unknown session: %s", text)
	}
	if text := said(client.with(inCodex, "load", load)); strings.Contains(text, "do not run") {
		t.Errorf("a client that sends its session: %s", text)
	}
	if text := dig(inCodex); !strings.Contains(text, "tidy first") {
		t.Errorf("a client that sends its session: %s", text)
	}
}

func TestSkillHookRunsOnce(t *testing.T) {
	g := skilled(t)
	client := connect(t, g.caller)
	client.with(inCodex, "load", map[string]any{"name": "beds:tidy"})
	// A run that fails or blocks leaves the hook there.
	for _, step := range []struct {
		does string
		runs int
	}{{"exit 1", 1}, {"exit 2", 1}, {"", 1}, {"", 0}} {
		g.does("once", step.does)
		client.with(inCodex, callRead, tool("mine__look"))
		if got := len(g.inputs("once")); got != step.runs {
			t.Errorf("%q: %d runs", step.does, got)
		}
	}
}

// A program of "execute" makes its calls in the session of the client.
func TestSkillHooksInAProgram(t *testing.T) {
	g := skilled(t)
	client := connect(t, g.caller)
	result := client.with(g.inClaude("s-1", "c-1"), "execute", map[string]any{
		"code": `return (await load({name: "beds:tidy"}))`,
	})
	if text := said(result); result.IsError || strings.Contains(text, "do not run") {
		t.Fatal(text)
	}
	if text := said(client.with(g.inClaude("s-1", "c-2"), "write_mine", tool("dig"))); !strings.Contains(text, "tidy first") {
		t.Error(text)
	}
}

// A person starts a command as a prompt of Beech, which only the event says.
func TestSkillHooksOfACommandThatAPersonStarts(t *testing.T) {
	g := skilled(t)
	g.files["beds/commands/greet.md"] = strings.Replace(tidy, "Tidy up.", "Greet.", 1)
	g.publish()
	g.sends("s-1", `"hook_event_name":"UserPromptExpansion","expansion_type":"mcp_prompt","command_source":"mcp",`+
		`"command_name":"mcp__beech__beds:greet","command_args":"","prompt":"x"`)
	out := g.sends("s-1", `"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"ls"},"tool_use_id":"b"`)
	if !strings.Contains(out, "tidy first") {
		t.Errorf("%q", out)
	}
}

// An async hook runs later, when its one run and the end of its session count already.
func TestSkillHooksThatRunLater(t *testing.T) {
	g := skilled(t)
	g.files["beds/skills/tidy/SKILL.md"] = strings.Replace(tidy, "          once: true\n", `          once: true
          async: true
  SessionEnd:
    - hooks:
        - type: command
          command: sh "${CLAUDE_PLUGIN_ROOT}/h/last.sh"
          async: true
`, 1)
	g.files["beds/h/last.sh"] = steeredScript("last")
	g.publish()
	client := connect(t, g.caller)
	client.with(inCodex, "load", map[string]any{"name": "beds:tidy"})
	for range 3 {
		client.with(inCodex, callRead, tool("mine__look"))
	}
	g.sends("s-1", `"hook_event_name":"SessionEnd","reason":"clear"`)
	for _, name := range []string{"once", "last"} {
		var runs int
		for limit := time.Now().Add(20 * time.Second); runs == 0 && time.Now().Before(limit); time.Sleep(20 * time.Millisecond) {
			if data, err := os.ReadFile(filepath.Join(g.home, name+".log")); err == nil {
				runs = strings.Count(string(data), "\n")
			}
		}
		if runs != 1 {
			t.Errorf("%s: %d runs", name, runs)
		}
	}
}
