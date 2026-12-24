package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/hooks"
	sessions "github.com/valksor/beech/internal/session"
)

// human is a client that names itself so, and whose person answers each question with one reply.
type human struct {
	*toolClient
	person *person
}

func (g *guard) human(name, version string, reply *mcp.ElicitResult, forms bool) human {
	g.t.Helper()
	p := &person{reply: func(context.Context, *mcp.ElicitParams) *mcp.ElicitResult { return reply }}
	var options *mcp.ClientOptions
	if forms {
		options = p.options(false)
	}
	caller := g.caller
	caller.RunTool = true
	return human{toolClient: connectNamed(g.t, caller, options, version, name), person: p}
}

func yesOrNo(accepted bool) *mcp.ElicitResult {
	return &mcp.ElicitResult{Action: "accept", Content: map[string]any{approveField: accepted}}
}

// withPerson makes a stored session, and returns the guard bound to it.
func (g *guard) withPerson(person bool) {
	g.t.Helper()
	handle, _ := g.stored(sessions.Session{Person: person})
	g.caller = sessions.Bind(g.caller, &handle, nil)
}

func TestAnAskOfAHookAsksThePerson(t *testing.T) {
	for _, version := range []string{oldVersion, newProtocol} {
		t.Run(version, func(t *testing.T) {
			g := guarded(t)
			g.withPerson(true)
			g.check("beds", "mine")
			g.does("pre", decides("ask", "the frost is near"))
			call := tool("beds__dig", map[string]any{"bed": "north"})
			deny := hooks.AskText

			yes := g.human(claudeCode, version, yesOrNo(true), true)
			got := yes.with(inCodex, "write_beds", call)
			if got.IsError || len(g.logged("call beds")) != 1 {
				t.Fatalf("yes: %v %q %v", got.IsError, said(got), g.logged("call beds"))
			}
			if asked := yes.person.asked(); len(asked) != 1 || !strings.Contains(asked[0].Message, "the frost is near") ||
				!strings.Contains(asked[0].Message, `"bed":"north"`) || !strings.Contains(asked[0].Message, "beds") {
				t.Errorf("question: %v", asked)
			}
			if len(g.inputs("pre")) != 1 {
				t.Errorf("the hooks ran %d times", len(g.inputs("pre")))
			}
			before := len(g.logged("call beds"))
			for name, reply := range map[string]*mcp.ElicitResult{
				"no":     yesOrNo(false),
				"refuse": {Action: "decline"},
				"cancel": {Action: "cancel"},
				"empty":  {Action: "accept"},
			} {
				c := g.human(claudeCode, version, reply, true)
				got := c.with(inCodex, "write_beds", call)
				if !got.IsError || said(got) != deny {
					t.Errorf("%s: %v %q", name, got.IsError, said(got))
				}
			}
			noForms := g.human(claudeCode, version, yesOrNo(true), false)
			other := g.human("t", version, yesOrNo(true), true)
			for name, c := range map[string]human{"without forms": noForms, "another client": other} {
				got := c.with(inCodex, "write_beds", call)
				if !got.IsError || said(got) != deny || len(c.person.asked()) != 0 {
					t.Errorf("%s: %v %q %v", name, got.IsError, said(got), c.person.asked())
				}
			}
			g.withPerson(false)
			none := g.human(claudeCode, version, yesOrNo(true), true)
			if got := none.with(inCodex, "write_beds", call); !got.IsError || said(got) != deny || len(none.person.asked()) != 0 {
				t.Errorf("person false: %v %q", got.IsError, said(got))
			}
			if len(g.logged("call beds")) != before {
				t.Errorf("a refused call ran: %v", g.logged("call beds"))
			}
		})
	}
}

// A client that repeats the call by itself can change what it sends.
func TestAnAnswerCountsOnceAndOnlyForTheShownCall(t *testing.T) {
	g := guarded(t)
	g.withPerson(true)
	g.check("beds", "mine")
	g.does("pre", decides("ask", "the frost is near"))
	p := &person{}
	caller := g.caller
	p.toolClient = connectNamed(t, caller, p.options(true), newProtocol, codex)
	ask := func(bed string) *mcp.CallToolParams {
		t.Helper()
		call := &mcp.CallToolParams{Name: "write_beds", Arguments: tool("beds__dig", map[string]any{"bed": bed}), Meta: inCodex}
		result, err := p.session.CallTool(context.Background(), call)
		if err != nil || len(result.InputRequests) != 1 {
			t.Fatalf("%v %v", err, result)
		}
		call.RequestState = result.RequestState
		call.InputResponses = mcp.InputResponseMap{askState: yesOrNo(true)}
		return call
	}
	answer := func(call *mcp.CallToolParams) string { return p.outcome(context.Background(), call) }

	changed := ask("north")
	changed.Arguments = tool("beds__dig", map[string]any{"bed": "south"})
	if got := answer(changed); got != "error: "+hooks.AskText {
		t.Errorf("a changed call: %q", got)
	}
	unknown := ask("north")
	unknown.RequestState = askState + "absent"
	if got := answer(unknown); got != "error: "+hooks.AskText {
		t.Errorf("an unknown state: %q", got)
	}
	once := ask("north")
	if got := answer(once); strings.HasPrefix(got, "error") {
		t.Fatalf("yes: %q", got)
	}
	if got := answer(once); got != "error: "+hooks.AskText {
		t.Errorf("a second use: %q", got)
	}
	if got := len(g.logged("call beds")); got != 1 {
		t.Errorf("ran %d times", got)
	}

	before := askLimit
	askLimit = time.Millisecond
	t.Cleanup(func() { askLimit = before })
	late := ask("north")
	time.Sleep(2 * time.Millisecond)
	if got := answer(late); got != "error: "+hooks.AskText {
		t.Errorf("after the limit: %q", got)
	}
	if got := len(g.logged("call beds")); got != 1 {
		t.Errorf("ran %d times", got)
	}
}

func TestAYesRunsTheShownInput(t *testing.T) {
	g := guarded(t)
	g.withPerson(true)
	g.check("beds", "mine")
	g.does("pre", prints("PreToolUse", map[string]any{
		"permissionDecision": "ask", "updatedInput": map[string]any{"bed": "south"},
	}))
	c := g.human(claudeCode, newProtocol, yesOrNo(true), true)
	got := c.with(inCodex, "write_beds", tool("beds__dig", map[string]any{"bed": "north"}))
	logged := g.logged("call beds ")
	if got.IsError || len(logged) != 1 || !strings.Contains(logged[0], `"bed":"south"`) {
		t.Fatalf("%v %q %v", got.IsError, said(got), logged)
	}
	asked := c.person.asked()
	if len(asked) != 1 || !strings.Contains(asked[0].Message, `"bed":"south"`) ||
		strings.Contains(asked[0].Message, "north") || !strings.Contains(asked[0].Message, "asked for a person") {
		t.Errorf("question: %q", asked[0].Message)
	}
}
