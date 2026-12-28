package server

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/testrepo"
)

// noWatch keeps the watcher away, so that only the calls can see a change.
func noWatch(t *testing.T) {
	t.Helper()
	old := watchInterval
	watchInterval = time.Hour
	// Registered before the server, so it runs after the server ended.
	t.Cleanup(func() { watchInterval = old })
}

func listed(t *testing.T, c *toolClient, want ...string) {
	t.Helper()
	if got := c.names(); !slices.Equal(got, want) {
		t.Errorf("the tools are %v and not %v", got, want)
	}
}

const off = `"packages":["beds@shed"],"off":["beds@shed/server/beds"]`

func TestAgentToolsAreListed(t *testing.T) {
	t.Run("no server", func(t *testing.T) {
		l := newLab(t, func(*lab) map[string]any { return map[string]any{} })
		listed(t, connect(t, l.caller), "execute", "load", "search")
	})
	t.Run("one server, and a role without write access", func(t *testing.T) {
		l := oneServer(t)
		c := connect(t, l.caller)
		listed(t, c, "call_read", "execute", "load", "search", "write_beds")
		list, err := c.session.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range list.Tools {
			readOnly := tool.Annotations != nil && tool.Annotations.ReadOnlyHint
			always := tool.Meta["anthropic/alwaysLoad"] == true
			if want := tool.Name != "write_beds"; readOnly != want || always != want {
				t.Errorf("%s: read-only %v, always loaded %v", tool.Name, readOnly, always)
			}
			if tool.Name == "write_beds" && (!strings.Contains(tool.Description, "beds@shed") ||
				strings.Contains(tool.Description, "Dig")) {
				t.Errorf("write_beds: %s", tool.Description)
			}
		}
		l.roles = `"reader":{"all":true}`
		l.configure()
		reader := l.caller
		reader.Role = "reader"
		listed(t, connect(t, reader), "call_read", "execute", "load", "search")
		if len(l.logged("start")) != 0 {
			t.Errorf("a list starts no server: %v", l.logged("start"))
		}
	})
}

// Each call follows a change at once, also while the tool list is as it was.
func TestAgentToolsFollowAChange(t *testing.T) {
	l := oneServer(t)
	noWatch(t)
	c := connect(t, l.caller)
	turn := func(rule string) {
		l.rule = rule
		l.configure()
	}
	turnedOn := func() {
		t.Helper()
		turn("")
		if got := c.find(map[string]any{"kind": "server"}); got.Total != 1 {
			t.Fatalf("turned on again: %+v", got)
		}
		listed(t, c, "call_read", "execute", "load", "search", "write_beds")
		c.use("write_beds", "dig", "beds ran dig")
	}
	c.use("write_beds", "dig", "beds ran dig")

	turn(off)
	c.refuse("write_beds", "dig", `"dig" is not available`, "beech show "+l.dir+" --role default")
	listed(t, c, "execute", "load", "search")
	turnedOn()
	turn(off)
	c.refuse("call_read", "beds__look", `"beds__look" is not available`)
	turnedOn()
	turn(off)
	if got := c.find(map[string]any{}); got.Total != 1 || got.Matches[0].Name != "beds:s" {
		t.Errorf("search: %+v", got)
	}
	turnedOn()
	turn(off)
	if got := c.load(map[string]any{"name": "beds__look"}); !got.IsError {
		t.Errorf("load: %s", said(got))
	}
	turnedOn()

	// Narrowed to a role without write access, and wider again.
	calls := len(l.logged("call"))
	l.roles = `"default":{"all":true}`
	l.configure()
	c.refuse("write_beds", "dig", `"dig" is not available`)
	listed(t, c, "call_read", "execute", "load", "search")
	c.use("call_read", "beds__look", "beds ran look")
	c.refuse("call_read", "beds__dig", `"beds__dig" is not available`)
	if got := c.find(map[string]any{"kind": "tool"}); got.Total != 1 || got.Matches[0].Name != "beds__look" {
		t.Errorf("search: %+v", got)
	}
	l.roles = ""
	l.configure()
	c.use("call_read", "beds__look", "beds ran look")
	c.use("write_beds", "dig", "beds ran dig")
	if got := len(l.logged("call")) - calls; got != 3 {
		t.Errorf("the server got %d calls: %v", got, l.logged("call"))
	}
}

// A server that no rule gives any more loses its connection at the next look.
func TestConnectionClosesWithItsRule(t *testing.T) {
	l := oneServer(t)
	shortWatch(t)
	c := connect(t, l.caller)
	c.use("write_beds", "dig")
	pids := l.pids("beds")

	l.rule = off
	l.configure()
	waitFor(t, "the tool list", func() bool { return slices.Equal(c.names(), []string{"execute", "load", "search"}) })
	gone(t, pids)
}

func TestToolNames(t *testing.T) {
	l := newLab(t, func(l *lab) map[string]any {
		return map[string]any{
			"beds":    l.program("beds", map[string]any{"disabled_tools": []string{"count"}}),
			"my.beds": l.program("mybeds", nil),
			"a.b":     l.program("dot", nil),
			"a_b":     l.program("underline", nil),
			"hidden":  l.program("hidden", nil),
		}
	})
	l.rule = `"packages":["beds@shed"],"off":["beds@shed/server/hidden"]`
	l.approvals["my.beds"] = `["look"]`
	l.configure()
	// The two servers that Claude names the same, by their public names.
	view := catalog.Resolve(l.caller)
	public := map[string]string{}
	for _, server := range view.Servers {
		public[server.Declared] = server.Name
	}
	dot, underline := public["a.b"], public["a_b"]
	c := connect(t, l.caller)

	c.use("call_read", "beds__look", "beds ran look")
	c.use("call_read", "mcp__plugin_beds_beds__look", "beds ran look")
	c.use("call_read", "my_beds__look", "mybeds ran look")
	c.use("call_read", "mcp__plugin_beds_my_beds__look", "mybeds ran look")
	c.use("write_beds", "dig", "beds ran dig")
	c.use("write_beds", "beds__dig", "beds ran dig")
	c.use("write_beds", "mcp__plugin_beds_beds__dig", "beds ran dig")
	c.refuse("call_read", "look", `"look" is not available`)

	got := c.refuse("call_read", "mcp__plugin_beds_a_b__look", "fits more than one server")
	contains(t, got, dot+"__look", underline+"__look")
	if got := c.load(map[string]any{"name": "mcp__plugin_beds_a_b__look"}); !got.IsError ||
		!strings.Contains(said(got), "fits more than one server") {
		t.Errorf("load: %s", said(got))
	}
	if len(l.logged("start dot"))+len(l.logged("start underline")) != 0 {
		t.Errorf("an unclear name starts nothing: %v", l.logged("start"))
	}
	// write_<server> names the server already.
	c.use("write_"+dot, "mcp__plugin_beds_a_b__dig", "dot ran dig")

	c.use("write_beds", "seed.row", "beds ran seed.row")
	c.use("write_beds", "seed_row", "beds ran seed_row")
	c.refuse("write_beds", "seed row", "fits more than one tool", "beds__seed.row", "beds__seed_row")
	c.use("write_beds", "herb_pick", "beds ran herb.pick")
	c.use("write_beds", "mcp__plugin_beds_beds__herb_pick", "beds ran herb.pick")
	c.use("write_beds", "a__b", "beds ran a__b")
	c.use("write_beds", "beds__a__b", "beds ran a__b")

	// Hidden, filtered and absent give the same text.
	calls := len(l.logged("call"))
	same := func(how string, answer func(name string) string, names ...string) {
		t.Helper()
		var texts []string
		for _, name := range names {
			text := answer(name)
			contains(t, text, "is not available", "beech show "+l.dir+" --role default")
			texts = append(texts, strings.ReplaceAll(text, name, "X"))
		}
		if len(slices.Compact(texts)) != 1 {
			t.Errorf("%s: the answers can be told apart:\n%s", how, strings.Join(texts, "\n"))
		}
	}
	names := []string{"hidden__look", "beds__count", "beds__nothing", "nothing__look", "mcp__plugin_beds_hidden__look"}
	same("call_read", func(name string) string { return c.refuse("call_read", name) }, names...)
	same("write_beds", func(name string) string { return c.refuse("write_beds", name) },
		"hidden__look", "count", "nothing", "beds__count")
	for _, kind := range []string{"", "tool"} {
		same("load "+kind, func(name string) string {
			got := c.load(map[string]any{"name": name, "kind": kind})
			if !got.IsError {
				t.Errorf("load %s: %s", name, said(got))
			}
			return said(got)
		}, names...)
	}
	same("load of a server", func(name string) string {
		return said(c.load(map[string]any{"name": name, "kind": "server"}))
	}, "hidden", "nothing")
	if len(l.logged("call")) != calls || len(l.logged("start hidden")) != 0 {
		t.Errorf("a refused name reaches a server: %v", l.logged("call")[calls:])
	}
}

func TestCallReadRunsOnlyApprovedReadOnlyTools(t *testing.T) {
	l := oneServer(t)
	noWatch(t)
	c := connect(t, l.caller)
	c.use("call_read", "beds__look", "beds ran look")
	refused := c.refuse("call_read", "beds__dig", "not a read-only tool", "write_beds")
	if strings.Contains(refused, "approve") {
		t.Errorf("a tool without a mark: %s", refused)
	}
	c.refuse("call_read", "beds__count", "write_beds", "beech server approve beds")
	if got := l.logged("call"); len(got) != 1 {
		t.Errorf("the server got: %v", got)
	}

	// The server takes the mark back. Its list said that it stays fresh for an hour.
	lists := len(l.logged("list"))
	l.signal("unmarked")
	c.refuse("call_read", "beds__look", "not a read-only tool")
	if got := l.logged("call"); len(got) != 1 || len(l.logged("list")) <= lists {
		t.Errorf("the server got: %v, and %d lists", got, len(l.logged("list"))-lists)
	}
	if err := os.Remove(filepath.Join(l.folder, "unmarked")); err != nil {
		t.Fatal(err)
	}
	c.use("call_read", "beds__look", "beds ran look")

	// An approval for another source does not count.
	source := l.source()
	testrepo.Write(t, l.beech, map[string]string{"config.json": strings.Replace(
		testrepo.Read(t, filepath.Join(l.beech, "config.json")), `"source":"`+source+`"`, `"source":"elsewhere"`, 1)})
	c.refuse("call_read", "beds__look", "not a read-only tool")
	if got := l.logged("call"); len(got) != 2 {
		t.Errorf("the server got: %v", got)
	}
}

func TestWriteRunsOnlyItsServer(t *testing.T) {
	l := newLab(t, func(l *lab) map[string]any {
		return map[string]any{"beds": l.program("beds", nil), "pots": l.program("pots", nil)}
	})
	c := connect(t, l.caller)
	for _, tool := range []string{"a__b", "big", "count", "dig", "herb.pick", "look", "seed.row", "seed_row"} {
		c.use("write_beds", tool, "beds ran "+tool)
	}
	// The names are known from the connect, so no call asks for the list again.
	if got := l.logged("list beds"); len(got) != 1 {
		t.Errorf("lists: %v", got)
	}
	c.refuse("write_beds", "pots__dig", "is not available")
	c.refuse("write_beds", "mcp__plugin_beds_pots__dig", "is not available")
	if got := l.logged("call pots"); len(got) != 0 || len(l.logged("start pots")) != 0 {
		t.Errorf("the other server got: %v", got)
	}
}

func TestArgumentsArriveAsSent(t *testing.T) {
	l := oneServer(t)
	c := connect(t, l.caller)
	sent := `{"n":` + bigNumber + `,"nested":{"a":[1,{"b":null}]},"unknown_key":1.50}`
	for beech, tool := range map[string]string{"call_read": "look", "write_beds": "dig"} {
		for _, test := range []struct{ input, got string }{
			{`{"tool":"beds__` + tool + `","arguments":` + sent + `}`, sent},
			{`{"tool":"beds__` + tool + `"}`, `{}`},
		} {
			result := c.invoke(beech, json.RawMessage(test.input))
			calls := l.logged("call beds " + tool)
			if result.IsError || len(calls) == 0 || calls[len(calls)-1] != "call beds "+tool+" "+test.got {
				t.Errorf("%s %s: %s %v", beech, test.input, said(result), calls)
			}
		}
		before := len(l.logged("call"))
		for input, want := range map[string]string{
			`{"tool":"beds__look","arguments":"north"}`: `"arguments" must be an object`,
			`{"tool":"beds__look","arguments":null}`:    `"arguments" must be an object`,
			`{"tool":"beds__look","arguments":[1]}`:     `"arguments" must be an object`,
			`{"tool":"beds__look","args":{}}`:           `not ["args"]`,
			`{"arguments":{}}`:                          `"tool" must be the name`,
		} {
			result := c.invoke(beech, json.RawMessage(input))
			if !result.IsError || !strings.Contains(said(result), want) {
				t.Errorf("%s %s: %s", beech, input, said(result))
			}
		}
		if got := len(l.logged("call")); got != before {
			t.Errorf("%s: a refused input reaches the server", beech)
		}
	}
}

func TestResultsArriveAsSent(t *testing.T) {
	l := oneServer(t)
	c := connect(t, l.caller)
	result := c.invoke("write_beds", map[string]any{"tool": "data"})
	if result.IsError || len(result.Content) != 2 || said(result) != "two beds" {
		t.Fatalf("data: %+v %s", result, said(result))
	}
	image, ok := result.Content[1].(*mcp.ImageContent)
	if !ok || string(image.Data) != "picture" || image.MIMEType != "image/png" {
		t.Errorf("image: %+v", result.Content[1])
	}
	structured, err := json.Marshal(result.StructuredContent)
	if err != nil || string(structured) != `{"beds":[{"row":`+bigNumber+`}]}` {
		t.Errorf("structured: %s %v", structured, err)
	}
	if name, ok := result.Meta[mcp.MetaKeyServerInfo].(map[string]any); !ok || name["name"] != "beech" {
		t.Errorf("the client talks to Beech: %v", result.Meta)
	}
	failed := c.invoke("write_beds", map[string]any{"tool": "fail"})
	if !failed.IsError || said(failed) != "the bed is frozen" || failed.StructuredContent != nil {
		t.Errorf("fail: %v %s", failed.IsError, said(failed))
	}
	c.refuse("write_beds", "wire", "answered with an error: bad key", `role "default"`, l.dir)
}

func TestFirstCallsStartOneServer(t *testing.T) {
	l := oneServer(t)
	l.signal("slow-beds")
	c := connect(t, l.caller)
	var calls []<-chan string
	for range 10 {
		calls = append(calls, c.later(context.Background(), "call_read", "beds__look"))
	}
	l.waitLogged("start beds", 1)

	// The end of one waiting call does not stop the start for the others.
	ctx, cancel := context.WithCancel(context.Background())
	cancelled := c.later(ctx, "write_beds", "dig")
	cancel()
	await(t, cancelled)
	l.signal("go")
	for _, call := range calls {
		contains(t, await(t, call), "beds ran look")
	}
	if got := l.logged("start"); len(got) != 1 {
		t.Errorf("starts: %v", got)
	}
}

func TestCallsRunAtTheSameTime(t *testing.T) {
	l := oneServer(t)
	c := connect(t, l.caller)
	first := c.later(context.Background(), "write_beds", "meet")
	second := c.later(context.Background(), "write_beds", "meet")
	contains(t, await(t, first), "met")
	contains(t, await(t, second), "met")

	ctx, cancel := context.WithCancel(context.Background())
	cancelled := c.later(ctx, "write_beds", "hold")
	held := c.later(context.Background(), "write_beds", "hold")
	l.waitLogged("call beds hold", 2)
	cancel()
	await(t, cancelled)
	l.signal("release")
	contains(t, await(t, held), "released beds")
	c.use("write_beds", "dig")
	if got := l.logged("start"); len(got) != 1 {
		t.Errorf("starts: %v", got)
	}
}

func TestAChangeOpensANewConnection(t *testing.T) {
	declared := func(l *lab, more string) map[string]any {
		return map[string]any{
			"beds": l.program("beds", map[string]any{"env": map[string]any{"GARDEN_KEY": "${GARDEN_KEY:-none}", "ZONE": more}}),
			"pots": l.program("pots", nil),
		}
	}
	changes := map[string]func(l *lab){
		"a value": func(l *lab) { l.keep("beds", "GARDEN_KEY", "another-value") },
		"the snapshot": func(l *lab) {
			l.files["beds/notes.md"] = "New notes.\n"
			l.publish()
		},
		"the declaration": func(l *lab) {
			l.declare(declared(l, "7"))
			l.publish()
			l.configure()
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			l := newLab(t, func(l *lab) map[string]any { return declared(l, "6") })
			l.keep("beds", "GARDEN_KEY", "first-value")
			noWatch(t)
			c := connect(t, l.caller)
			held := c.later(context.Background(), "write_beds", "hold")
			l.waitLogged("call beds hold", 1)
			old := l.pids("beds")

			change(l)
			c.use("write_beds", "dig", "beds ran dig")
			now := l.pids("beds")
			if len(now) != 2 || !alive(old[0]) {
				t.Fatalf("processes: %v, the old one runs: %v", now, alive(old[0]))
			}
			l.signal("release")
			contains(t, await(t, held), "released beds")
			gone(t, old)
			if !alive(now[1]) {
				t.Error("the new connection is gone")
			}
		})
	}
	t.Run("an unrelated change", func(t *testing.T) {
		l := newLab(t, func(l *lab) map[string]any { return declared(l, "6") })
		noWatch(t)
		c := connect(t, l.caller)
		c.use("write_beds", "dig")
		l.keep("pots", "GARDEN_KEY", "pot-value")
		l.roles = `"other":{"all":true}`
		l.approvals["beds"] = `[]`
		l.configure()
		c.use("write_beds", "dig")
		if got := l.logged("start beds"); len(got) != 1 {
			t.Errorf("starts: %v", got)
		}
	})
}

func TestAnEndedProgramIsStartedAgain(t *testing.T) {
	l := oneServer(t)
	c := connect(t, l.caller)
	c.refuse("write_beds", "die", "ended:", "beech server check beds")
	if got := l.logged("call beds die"); len(got) != 1 || len(l.logged("start")) != 1 {
		t.Errorf("a write is sent once: %v", got)
	}
	c.use("write_beds", "dig", "beds ran dig")

	pids := l.pids("beds")
	if err := syscall.Kill(pids[1], syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	gone(t, pids[1:])
	c.use("write_beds", "dig", "beds ran dig")
	if got := l.logged("start"); len(got) != 3 {
		t.Errorf("starts: %v", got)
	}
}

// webLab is a lab with the HTTP server "beds" on loopback.
func webLab(t *testing.T, before func(http.ResponseWriter, *http.Request, string) bool) (*lab, *web) {
	t.Helper()
	var server *web
	l := newLab(t, func(l *lab) map[string]any {
		server = newWeb(t, l.folder, before)
		return map[string]any{"beds": map[string]any{"type": "http", "url": server.URL}}
	})
	return l, server
}

func TestAForgottenSessionIsOpenedAgain(t *testing.T) {
	l, server := webLab(t, nil)
	c := connect(t, l.caller)
	c.use("call_read", "beds__look", "web ran look")
	if server.seen() != 1 {
		t.Fatalf("the test needs a server with sessions: %d", server.seen())
	}
	server.forget()
	c.use("call_read", "beds__look", "web ran look")
	server.forget()
	// The name is known, so the call is the first request that meets the forgotten session.
	c.use("write_beds", "dig", "web ran dig")
	if got := l.logged("call"); len(got) != 3 || server.seen() != 3 {
		t.Errorf("calls %v, sessions %d", got, server.seen())
	}

	// A call that the server has is not sent again when another one finds the session gone.
	held := c.later(context.Background(), "write_beds", "hold")
	l.waitLogged("call web hold", 1)
	server.forget()
	c.use("call_read", "beds__look", "web ran look")
	l.signal("release")
	await(t, held)
	if got := l.logged("call web hold"); len(got) != 1 {
		t.Errorf("the server got the call %d times", len(got))
	}
}

func TestABrokenWriteIsNotSentTwice(t *testing.T) {
	var folder string
	l, _ := webLab(t, func(_ http.ResponseWriter, _ *http.Request, body string) bool {
		if strings.Contains(body, `"tools/call"`) {
			note(folder, "broke")
			panic(http.ErrAbortHandler)
		}
		return false
	})
	folder = l.folder
	c := connect(t, l.caller)
	c.refuse("write_beds", "dig", "not reachable")
	if got := l.logged("broke"); len(got) != 1 {
		t.Errorf("the server got the call %d times", len(got))
	}
}

func TestNoProcessStaysAfterTheClient(t *testing.T) {
	for name, end := range map[string]func(c *toolClient){
		"the input closes": func(c *toolClient) { _ = c.input.Close() },
		"the context ends": func(c *toolClient) { c.stop() },
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t, func(l *lab) map[string]any {
				return map[string]any{"beds": l.program("beds", nil), "pots": l.program("pots", nil)}
			})
			l.signal("slow-pots") // one call runs and one still connects
			c := connect(t, l.caller)
			c.later(context.Background(), "write_beds", "hold")
			c.later(context.Background(), "write_pots", "dig")
			l.waitLogged("call beds hold", 1)
			l.waitLogged("start pots", 1)
			end(c)
			select {
			case <-c.done:
			case <-time.After(20 * time.Second):
				t.Fatal("the server did not end")
			}
			for _, pid := range l.pids("") {
				if alive(pid) {
					t.Errorf("the process %d runs", pid)
				}
			}
		})
	}
}

func TestSearchToolsAndServers(t *testing.T) {
	l := newLab(t, func(l *lab) map[string]any {
		return map[string]any{
			"beds": l.program("beds", nil),
			"pots": l.program("pots", map[string]any{"env": map[string]any{"T": "${GARDEN_TOKEN}"}}),
		}
	})
	noWatch(t)
	c := connect(t, l.caller)
	before := c.find(map[string]any{"kind": "server"})
	if before.Total != 2 || before.Matches[0].Name != "beds" || before.Matches[0].Note != "load it to list its tools" ||
		before.Matches[0].Tools != nil || before.Matches[0].Package != "beds@shed" ||
		!strings.Contains(before.Matches[1].Note, "beech secret set 'beds@shed:pots' GARDEN_TOKEN") {
		t.Errorf("without a saved list: %+v", before)
	}
	if got := c.find(map[string]any{"kind": "tool"}); got.Total != 0 || len(l.logged("start")) != 0 {
		t.Errorf("search contacts nothing: %+v %v", got, l.logged("start"))
	}

	c.load(map[string]any{"name": "beds"})
	starts := len(l.logged("start"))
	got := c.find(map[string]any{"kind": "tool", "limit": 100})
	if got.Total != 14 {
		t.Fatalf("tools: %d", got.Total)
	}
	for i, found := range got.Matches {
		want := "write_beds"
		if found.Name == "beds__look" {
			want = "call_read"
		}
		// The first five are a__b, big with its large schema, count, data and die.
		if found.Kind != "tool" || found.CallWith != want || len(found.Description) > maxToolDescription ||
			(found.InputSchema != nil) != (i < schemasShown && found.Name != "beds__big") {
			t.Errorf("%d: %+v", i, found)
		}
	}
	if got.Matches[1].Name != "beds__big" || len(got.Matches[1].Description) < maxToolDescription-10 {
		t.Errorf("big: %+v", got.Matches[1])
	}
	all := c.find(map[string]any{})
	var kinds []string
	for _, found := range all.Matches {
		kinds = append(kinds, found.Kind)
	}
	if !slices.Equal(slices.Compact(kinds), []string{"skill", "tool", "server"}) {
		t.Errorf("the order: %v", kinds)
	}
	if server := all.Matches[len(all.Matches)-2]; server.Tools == nil || *server.Tools != 14 || server.Note != "" {
		t.Errorf("beds: %+v", server)
	}
	if got := c.find(map[string]any{"kind": "skill"}); got.Total != 1 || got.Matches[0].Name != "beds:s" {
		t.Errorf("skills: %+v", got)
	}
	if got := c.find(map[string]any{"query": "herb"}); got.Total != 1 || got.Matches[0].Name != "beds__herb.pick" {
		t.Errorf("herb: %+v", got)
	}
	if len(l.logged("start")) != starts {
		t.Errorf("search contacts nothing: %v", l.logged("start"))
	}

	l.roles = `"default":{"all":true}`
	l.configure()
	if got := c.find(map[string]any{"kind": "tool"}); got.Total != 1 || got.Matches[0].Name != "beds__look" {
		t.Errorf("a role without write access: %+v", got)
	}
	if got := c.find(map[string]any{"kind": "server", "query": "beds__"}); got.Total != 0 {
		t.Errorf("a query that no server has: %+v", got)
	}
}

func TestLoadToolsAndServers(t *testing.T) {
	l := oneServer(t)
	c := connect(t, l.caller)
	item := c.load(map[string]any{"name": "beds:s"})
	contains(t, said(item), "The Beech tools call_read and write_<server> take the names mcp__plugin_... of this text.\n")

	// A tool without a saved list comes from the server.
	tool := said(c.load(map[string]any{"name": "mcp__plugin_beds_beds__look"}))
	contains(t, tool, "Tool beds__look of the MCP server", `Call it with call_read: {"tool": "beds__look"`,
		`Input schema: {"properties":{"bed":{"type":"string"}},"type":"object"}`, `"readOnlyHint":true`,
		"\nLook at the beds\n")
	if got := l.logged("start"); len(got) != 1 || len(l.logged("call")) != 0 {
		t.Errorf("starts: %v", got)
	}

	// With a saved list, nothing is contacted.
	other := connect(t, l.caller)
	contains(t, said(other.load(map[string]any{"name": "beds__dig", "kind": "tool"})), "Call it with write_beds")
	if got := l.logged("start"); len(got) != 1 {
		t.Errorf("starts: %v", got)
	}

	for _, kind := range []string{"", "server"} {
		server := c.load(map[string]any{"name": "beds", "kind": kind})
		if server.IsError {
			t.Fatalf("load: %s", said(server))
		}
		contains(t, said(server), `MCP server "beds" of beds@shed: 14 tools.`, "- beds__look (call_read): Look at the beds\n",
			"- beds__dig (write_beds): Dig a bed")
	}
	for _, name := range []string{"beds", "beds__look"} {
		for _, extra := range []string{"file", "arguments"} {
			got := c.load(map[string]any{"name": name, extra: "x"})
			if !got.IsError || !strings.Contains(said(got), "only for a skill, command or agent") {
				t.Errorf("%s with %s: %s", name, extra, said(got))
			}
		}
	}
	if got := c.load(map[string]any{"name": "beds", "kind": "plugin"}); !got.IsError ||
		!strings.Contains(said(got), "use skill, command, agent, tool, server, program, resource or prompt") {
		t.Errorf("kind: %s", said(got))
	}

	l.rule = off
	l.configure()
	if got := said(c.load(map[string]any{"name": "beds:s"})); strings.Contains(got, "mcp__plugin_... of this text") {
		t.Errorf("without a server: %s", got)
	}
}

func TestCatalogWithManyServers(t *testing.T) {
	l := newLab(t, func(*lab) map[string]any {
		servers := map[string]any{}
		for i := range 150 {
			servers["a-server-with-a-long-name-"+string(rune('a'+i/26))+string(rune('a'+i%26))] =
				map[string]any{"command": "no-such-garden-program"}
		}
		return servers
	})
	c := connect(t, l.caller)
	list, err := c.session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list.Tools, func(tool *mcp.Tool) bool { return tool.Name == "search" })
	got := list.Tools[i].Description
	first, _, _ := strings.Cut(got, "\n")
	if len(got) > maxDescription || !utf8.ValidString(got) || len(first) > maxFirstLine ||
		!strings.Contains(first, "tools") || !strings.Contains(first, "Packages: beds.") {
		t.Errorf("%d bytes, first line %q", len(got), first)
	}
	shown := strings.Count(got, "\n- ")
	contains(t, got, "\nMCP servers:\n", ": tools not listed yet", "Not listed here: "+catalog.Plural(151-shown, "item"))
}

// A stored value is in no text of Beech and in no file apart from credentials.json.
func TestAStoredValueStaysHidden(t *testing.T) {
	const planted = "compost-heap-value"
	l := newLab(t, func(l *lab) map[string]any {
		return map[string]any{"beds": l.program("beds", map[string]any{"env": map[string]any{"GARDEN_KEY": "${GARDEN_KEY}"}})}
	})
	l.keep("beds", "GARDEN_KEY", planted)
	c := connect(t, l.caller)
	var answers []string
	for _, arguments := range []map[string]any{{"name": "beds"}, {"name": "beds__dig"}} {
		answers = append(answers, said(c.load(arguments)))
	}
	found, err := json.Marshal(c.find(map[string]any{"limit": 100}))
	if err != nil {
		t.Fatal(err)
	}
	list, err := c.session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	described, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	answers = append(answers, string(found), string(described), c.refuse("write_beds", "wire", "bad key [redacted]"),
		c.refuse("write_beds", "die", "ended:"), c.refuse("call_read", "beds__dig"))
	for _, answer := range answers {
		if strings.Contains(answer, planted) || strings.Contains(answer, "stderr-of-the-garden") {
			t.Errorf("an answer shows what it must not: %s", answer)
		}
	}
	if !strings.Contains(answers[1], "[redacted]") {
		t.Errorf("the test needs a server that repeats the value: %s", answers[1])
	}
	err = filepath.WalkDir(os.Getenv("HOME"), func(name string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() || entry.Name() == "credentials.json" {
			return err
		}
		if strings.Contains(testrepo.Read(t, name), planted) {
			t.Errorf("a stored value is in %s", name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestABadServerDelaysNoOther(t *testing.T) {
	l := newLab(t, func(l *lab) map[string]any {
		return map[string]any{
			"beds":    l.program("beds", nil),
			"silent":  l.program("silent", nil),
			"missing": l.program("missing", map[string]any{"env": map[string]any{"T": "${GARDEN_TOKEN}"}}),
			"broken":  map[string]any{"command": "no-such-garden-program"},
		}
	})
	l.signal("slow-silent") // it answers nothing while the test runs
	c := connect(t, l.caller)
	silent := c.later(context.Background(), "write_silent", "dig")
	l.waitLogged("start silent", 1)
	if got := c.find(map[string]any{"kind": "server"}); got.Total != 4 {
		t.Errorf("search: %+v", got)
	}
	c.use("call_read", "beds__look", "beds ran look")
	c.refuse("write_missing", "dig", "credential missing", "beech secret set 'beds@shed:missing' GARDEN_TOKEN",
		`role "default"`)
	c.refuse("write_broken", "dig", "not reachable", `role "default"`)
	if got := c.load(map[string]any{"name": "broken"}); !got.IsError || !strings.Contains(said(got), "not reachable") {
		t.Errorf("load: %s", said(got))
	}
	select {
	case got := <-silent:
		t.Errorf("the silent server answered: %s", got)
	default:
	}
}

func TestAProblemIsToldOnce(t *testing.T) {
	l := oneServer(t)
	c := connect(t, l.caller)
	testrepo.Write(t, l.beech, map[string]string{"config.json": "{"})
	for _, arguments := range []any{map[string]any{}, map[string]any{"tool": "beds__absent"}} {
		text := said(c.invoke("write_beds", arguments))
		if count := strings.Count(text, "Problems of Beech"); count != 1 {
			t.Errorf("%d times: %s", count, text)
		}
	}
}
