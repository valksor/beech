package server

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	sessions "github.com/valksor/beech/internal/session"
)

// helped is a lab with three agents, a skill and a program of "beds", and the server "beds".
func helped(t *testing.T) *guard {
	t.Helper()
	g := &guard{lab: newLab(t, func(l *lab) map[string]any {
		agent := func(name, members string) {
			l.files["beds/agents/"+name+".md"] = "---\ndescription: " + name + "\n" + members + "---\nWork.\n"
		}
		agent("reader", "tools: mcp__plugin_beds_beds__look, mcp__beds__dig, Skill\ndisallowedTools: mcp__beds__dig\n")
		agent("digger", "disallowedTools: mcp__beds__dig, Skill\n")
		agent("nothing", "tools: []\n")
		l.bin("hello", "echo hello\n")
		return map[string]any{"beds": l.program("beds", nil)}
	}), home: os.Getenv("HOME")}
	noWatch(t)
	return g
}

// child makes a session below the one in the folder, and returns its client.
func (g *guard) child(folder string, content sessions.Session) (*toolClient, string) {
	g.t.Helper()
	content.Parent = filepath.Base(folder)
	handle, made := g.stored(content)
	return g.client(handle), made
}

// may says which of the calls the client can make.
func (c *toolClient) may() []string {
	c.t.Helper()
	var result []string
	for name, call := range map[string]struct {
		tool      string
		arguments map[string]any
	}{
		"look":    {callRead, map[string]any{"tool": "beds__look", "arguments": map[string]any{}}},
		"dig":     {"write_beds", map[string]any{"tool": "beds__dig", "arguments": map[string]any{}}},
		"row":     {"write_beds", map[string]any{"tool": "beds__seed_row", "arguments": map[string]any{}}},
		"skill":   {"load", map[string]any{"name": "beds:s"}},
		"agent":   {"load", map[string]any{"name": "beds:digger"}},
		"program": {"run", map[string]any{"package": "beds", "command": []string{"hello"}}},
	} {
		got, err := c.session.CallTool(context.Background(), &mcp.CallToolParams{Name: call.tool, Arguments: call.arguments})
		if err == nil && !got.IsError {
			result = append(result, name)
		}
	}
	slices.Sort(result)
	return result
}

func TestAChildGetsNoMoreThanItsParentAndItsAgent(t *testing.T) {
	g := helped(t)
	handle, folder := g.stored(sessions.Session{})
	parent := g.client(handle)
	want := func(name string, c *toolClient, calls ...string) {
		t.Helper()
		if got := c.may(); !slices.Equal(got, calls) {
			t.Errorf("%s: %v, not %v", name, got, calls)
		}
	}
	want("parent", parent, "agent", "dig", "look", "program", "row", "skill")

	reader, readerFolder := g.child(folder, sessions.Session{Agent: "beds@shed:reader"})
	want("reader", reader, "look", "skill")
	digger, _ := g.child(folder, sessions.Session{Agent: "beds@shed:digger"})
	want("digger", digger, "agent", "look", "program", "row")
	reading, _ := g.child(folder, sessions.Session{ReadOnly: true})
	want("read only", reading, "agent", "look", "skill")
	nothing, _ := g.child(folder, sessions.Session{Agent: "beds@shed:nothing"})
	want("no tools", nothing)
	gone, _ := g.child(folder, sessions.Session{Agent: "beds@shed:absent"})
	want("an agent that is gone", gone)
	// A grandchild keeps the limits of the child, which here has no tool to start an agent.
	deeper, _ := g.child(readerFolder, sessions.Session{Agent: "beds@shed:digger"})
	want("below the reader", deeper)

	g.change(folder, func(s *sessions.Session) { s.Off = []string{"beds@shed/server/beds/look"} })
	want("reader after the parent lost a tool", reader, "skill")
	g.change(folder, func(s *sessions.Session) { s.Off = []string{"beds@shed/skill/s"} })
	want("reader after the parent lost a skill", reader, "look")
	g.change(folder, func(s *sessions.Session) { s.Off = nil })
	want("reader again", reader, "look", "skill")

	if err := sessions.End(context.Background(), folder); err != nil {
		t.Fatal(err)
	}
	want("after the end of the parent", reader)
	got, err := reader.session.CallTool(context.Background(), &mcp.CallToolParams{Name: "load", Arguments: map[string]any{"name": "beds:s"}})
	if err != nil || !strings.Contains(said(got), "the parent session") {
		t.Errorf("%v %v", err, said(got))
	}
}
