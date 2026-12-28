package host

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/server"
	"github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/testrepo"
)

func hives(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.configure(`"rules":[{"name":"beds","directory":"` + w.dir + `","packages":["beds@garden","hives@garden"]}]`)
	return w
}

// beechTool is the result of a tool of Beech for a plain client with the handle.
func (w *world) beechTool(s made, name string, arguments map[string]any) *mcp.CallToolResult {
	w.t.Helper()
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	ctx, stop := context.WithCancel(context.Background())
	caller := session.Bind(catalog.Caller{Dir: w.dir, Role: scope.DefaultRole}, &s.handle, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Run(ctx, caller, inRead, outWrite) // reason: the test ends it
		_ = outWrite.Close()                          // reason: a pipe never fails to close
	}()
	defer func() {
		stop()
		<-done
	}()
	client := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	connected, err := client.Connect(ctx, &mcp.IOTransport{Reader: outRead, Writer: inWrite}, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	result, err := connected.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		w.t.Fatal(err)
	}
	return result
}

// loaded is what "load" gives.
func (w *world) loaded(s made, name, arguments string) string {
	w.t.Helper()
	result := w.beechTool(s, "load", map[string]any{"name": name, "arguments": arguments})
	text := result.Content[0].(*mcp.TextContent).Text
	if result.IsError {
		w.t.Fatal(text)
	}
	return text
}

func TestACommandThatAPersonTyped(t *testing.T) {
	w := hives(t)
	c := dial(t)
	s := w.session(c, `,"commands":true,"session_id":"spring"`)
	typed := func(name, arguments string) map[string]any {
		t.Helper()
		return c.call("command", `{"handle":"`+s.handle+`","key":"`+s.key+`","name":"`+name+
			`","arguments":`+quoted(t, arguments)+`}`)
	}

	got := typed("hives:close", "")
	if got["status"] != "handled" || got["reply"] != "The hive stays open.\n\tCome back at noon." ||
		got["message"] != "Closed." || got["text"] != nil {
		t.Errorf("close: %v", got)
	}
	got = typed("hives:move", "")
	reason, _ := got["reason"].(string)
	if got["status"] != "failed" || got["text"] != nil || got["reply"] != nil ||
		!strings.Contains(reason, "move.sh of hives@garden failed") || !strings.Contains(reason, "no ladder") {
		t.Errorf("move: %v", got)
	}
	got = typed("hives:smoke", "slowly")
	if text, _ := got["text"].(string); got["status"] != "prompt" || !strings.Contains(text, "Smoke slowly.") {
		t.Errorf("smoke: %v", got)
	}
	got = typed("hives:label", "north 'late spring'")
	want := w.loaded(s, "hives:label", "north 'late spring'")
	if got["status"] != "prompt" || got["text"] != want || got["context"] != "The bees are calm." ||
		!strings.Contains(want, "Label north for late spring in east. Session spring.") {
		t.Errorf("label: %v\nload: %q", got, want)
	}
	event := parsed(t, testrepo.Read(t, filepath.Join(w.home, "typed"))).(map[string]any)
	if event["command_name"] != "hives:label" || event["command_args"] != "north 'late spring'" ||
		event["expansion_type"] != "slash_command" || event["session_id"] != "spring" ||
		event["prompt"] != "/hives:label north 'late spring'" {
		t.Errorf("event: %v", event)
	}

	for params, code := range map[string]string{
		s.of(`,"key":"` + s.key + `","name":"hives:absent"`): codeUnknownItem,
		s.of(`,"key":"` + s.key + `"`):                       codeBadRequest,
		s.of(`,"key":"bk_other","name":"hives:smoke"`):       codeWrongKey,
	} {
		if got := c.ask("command", params); got.code() != code {
			t.Errorf("%s: %s", params, got.raw)
		}
	}
	closed := w.session(c, "")
	refused := c.ask("command", closed.of(`,"key":"`+closed.key+`","name":"hives:smoke"`))
	if refused.code() != codeNotAllowed {
		t.Errorf("without commands: %s", refused.raw)
	}
}

// The hooks of a package with person-only commands get the session ID only where a person can start them.
func TestPrivacyOfTheSessionID(t *testing.T) {
	w := hives(t)
	c := dial(t)
	for more, want := range map[string]bool{
		`,"commands":true,"session_id":"spring"`:  true,
		`,"commands":false,"session_id":"spring"`: false,
		`,"session_id":"spring"`:                  false,
		`,"commands":true`:                        false,
	} {
		testrepo.Write(t, w.home, map[string]string{"hive.kept": ""})
		s := w.session(c, more)
		c.call("hook", s.of(`,"key":"`+s.key+`","event":"Stop","message":"done"`))
		if got := testrepo.Read(t, filepath.Join(w.home, "hive.kept")) != ""; got != want {
			t.Errorf("%s: ran %v", more, got)
		}
	}
}
