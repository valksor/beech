package server

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	sessions "github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// printsID is a program of the package that says what it got of the session.
const printsID = `printf 'id=%s handle=%s' "$CLAUDE_CODE_SESSION_ID" "$BEECH_SESSION"`

// hosted is a lab with hooks, the program "who", declared as read-only too, and the server "beds".
func hosted(t *testing.T) *guard {
	t.Helper()
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	// Nothing of the shell of the person counts here.
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	g := &guard{lab: newLab(t, func(l *lab) map[string]any {
		l.hook()
		l.bin("who", printsID+"\n")
		return map[string]any{"beds": l.program("beds", nil)}
	}), home: os.Getenv("HOME")}
	g.rule = `"packages":["beds@shed","hoses@shed"]`
	g.configure()
	g.programs = fmt.Sprintf(`"who":{"source":%q,"package":"beds@shed","command":["who"]}`, g.source())
	g.configure()
	noWatch(t)
	return g
}

// stored makes a session of the project of the lab.
func (g *guard) stored(content sessions.Session) (handle, folder string) {
	g.t.Helper()
	home, err := store.Open()
	if err != nil {
		g.t.Fatal(err)
	}
	content.Directory = g.dir
	handle, _, folder, err = sessions.New(home, content)
	if err != nil {
		g.t.Fatal(err)
	}
	return handle, folder
}

func (g *guard) client(handle string) *toolClient {
	g.t.Helper()
	caller := g.caller
	caller.RunTool = true
	return connect(g.t, sessions.Bind(caller, &handle, nil))
}

func (g *guard) change(folder string, change func(*sessions.Session)) {
	g.t.Helper()
	err := sessions.Change(context.Background(), folder, func(s *sessions.Session) error { change(s); return nil })
	if err != nil {
		g.t.Fatal(err)
	}
}

// ids is what each way to run code of the package gets as the session ID, and what the last hook got.
func (g *guard) ids(c *toolClient) []string {
	g.t.Helper()
	g.does("pre", "")
	result := []string{
		said(c.invoke("run", map[string]any{"package": "beds", "command": []string{"who"}})),
		said(c.invoke(callRead, map[string]any{"tool": "program_who"})),
	}
	c.use(callRead, "beds__look")
	logged := g.logged("session beds ")
	if len(logged) > 0 {
		result = append(result, logged[len(logged)-1])
	}
	for _, input := range g.inputs("pre") {
		result = append(result, fmt.Sprint("hook ", input["session_id"]))
	}
	return result
}

func TestSessionIDReachesCodeOfThePackage(t *testing.T) {
	g := hosted(t)
	handle, folder := g.stored(sessions.Session{ID: "spring"})
	c := g.client(handle)
	check := func(id string) {
		t.Helper()
		got := g.ids(c)
		if len(got) != 6 || !strings.Contains(got[0], "id="+id+" ") || !strings.Contains(got[1], "id="+id+" ") ||
			got[2] != "session beds "+id {
			t.Fatalf("%q", got)
		}
		for _, line := range got[3:] {
			if line != "hook "+id {
				t.Errorf("%q", got)
			}
		}
		// The handle of --session is in no environment of a program.
		if strings.Contains(strings.Join(got, "\n"), handle) {
			t.Errorf("the handle is in %q", got)
		}
	}
	check("spring")
	starts := len(g.logged("start beds "))
	g.change(folder, func(s *sessions.Session) { s.ID = "summer" })
	check("summer")
	if got := len(g.logged("start beds ")); got != starts+1 {
		t.Errorf("the server started %d times, not %d", got, starts+1)
	}
}

func TestNoSessionNoID(t *testing.T) {
	g := hosted(t)
	caller := g.caller
	caller.RunTool = true
	got := g.ids(connect(t, sessions.Bind(caller, nil, nil)))
	for _, text := range got {
		if strings.Contains(text, "session beds ") {
			t.Errorf("an ID that no client sent: %q", got)
		}
	}
	for _, input := range g.inputs("pre") {
		if id, ok := input["session_id"]; ok && id != "" {
			t.Errorf("an ID that no client sent: %v", id)
		}
	}
}

func TestRunningCallKeepsItsSessionID(t *testing.T) {
	g := hosted(t)
	handle, folder := g.stored(sessions.Session{ID: "spring"})
	c := g.client(handle)
	g.does("pre", `while [ ! -f "$HOME/release" ]; do sleep 0.01; done`)
	g.forget("post")
	done := make(chan string)
	go func() {
		result, err := c.session.CallTool(context.Background(),
			&mcp.CallToolParams{Name: callRead, Arguments: map[string]any{"tool": "beds__look"}})
		if err != nil {
			done <- err.Error()
			return
		}
		done <- said(result)
	}()
	waitFor(t, "the hook before the call", func() bool { return len(g.inputs("pre")) == 1 })
	g.change(folder, func(s *sessions.Session) { s.ID = "summer" })
	testrepo.Write(t, g.home, map[string]string{"release": ""})
	contains(t, await(t, done), "beds ran look")
	after := g.inputs("post")
	if len(after) != 1 || after[0]["session_id"] != "spring" {
		t.Errorf("the hook after the call: %v", after)
	}
	g.forget("post")
	c.use(callRead, "beds__look")
	if after = g.inputs("post"); len(after) != 1 || after[0]["session_id"] != "summer" {
		t.Errorf("the next call: %v", after)
	}
}

func TestToolsThatASessionTurnsOff(t *testing.T) {
	g := hosted(t)
	handle, folder := g.stored(sessions.Session{Off: []string{
		"beds@shed/server/beds/look", "beds@shed/server/beds/dig", "beds@shed/program/who",
	}})
	c := g.client(handle)
	names := func() []string {
		var result []string
		for _, found := range c.find(map[string]any{"limit": 100}).Matches {
			result = append(result, found.Name)
		}
		return result
	}
	c.load(map[string]any{"name": "beds"}) // lists the tools once
	got := names()
	for _, off := range []string{"beds__look", "beds__dig", "program_who"} {
		if slices.Contains(got, off) {
			t.Errorf("%s is listed: %q", off, got)
		}
	}
	if !slices.Contains(got, "beds__count") {
		t.Errorf("%q", got)
	}
	c.refuse(callRead, "beds__look")
	c.refuse("write_beds", "beds__dig")
	c.refuse("write_beds", "dig")
	if len(g.logged("call beds look"))+len(g.logged("call beds dig")) != 0 {
		t.Error("a tool that is off ran")
	}
	g.change(folder, func(s *sessions.Session) { s.Off = nil })
	c.use(callRead, "beds__look")
}

func TestHandleThatDoesNotWork(t *testing.T) {
	g := hosted(t)
	c := g.client("bs_unknown")
	g.does("pre", "")
	got := c.invoke("search", map[string]any{})
	if out := c.find(map[string]any{}); out.Total != 0 || !strings.Contains(said(got)+strings.Join(out.Problems, " "), "no session") {
		t.Errorf("%+v", out)
	}
	for _, arguments := range []map[string]any{{"tool": "beds__look"}, {"tool": "program_who"}} {
		// The tool is not even listed.
		result, err := c.session.CallTool(context.Background(), &mcp.CallToolParams{Name: callRead, Arguments: arguments})
		if err == nil && !result.IsError {
			t.Errorf("%v ran: %s", arguments, said(result))
		}
	}
}
