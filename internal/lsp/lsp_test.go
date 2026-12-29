package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/lsp/lsptest"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

func TestMain(m *testing.M) {
	lsptest.Main()
	settle = 50 * time.Millisecond
	os.Exit(m.Run())
}

type garden struct {
	t      *testing.T
	dir    string
	log    string
	caller catalog.Caller
	pool   *Pool
	lock   sync.Mutex // servers can end at the same time
	told   []string
}

// plant installs a package with the scripted server in the mode, and with further members of its declaration.
func plant(t *testing.T, mode, more string) *garden {
	t.Helper()
	beech := testrepo.Isolate(t)
	g := &garden{t: t, dir: testrepo.Dir(t), log: filepath.Join(t.TempDir(), "log")}
	declaration := fmt.Sprintf(`{"soil":{"command":%q,"args":[%q,%q],"extensionToLanguage":{".gd":"garden"},`+
		`"env":{"LSP_LOG":%q,"SOIL":"${SOIL:-loam-from-the-hill}"}%s}}`, os.Args[0], lsptest.Marker, mode, g.log, more)
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"shed","plugins":[{"name":"beds","source":"./beds"}]}`,
		"beds/.lsp.json":                  declaration,
		"beds/.claude-plugin/plugin.json": `{"name":"beds"}`,
	})
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	found, err := home.Prepare(context.Background(), repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := home.Activate(context.Background(), found); err != nil {
		t.Fatal(err)
	}
	if err := found.Close(); err != nil {
		t.Fatal(err)
	}
	testrepo.Write(t, beech, map[string]string{
		"config.json": `{"version":1,"rules":[{"name":"r","global":true,"packages":["beds@shed"]}]}`,
	})
	g.write("a.gd", "let bed = 1\nrow\n")
	g.caller = catalog.Caller{Dir: g.dir, Role: "default"}
	g.pool = NewPool(func(err error) {
		g.lock.Lock()
		defer g.lock.Unlock()
		g.told = append(g.told, err.Error())
	})
	t.Cleanup(func() {
		if err := g.pool.Close(); err != nil {
			t.Error(err)
		}
	})
	return g
}

func (g *garden) write(name, text string) {
	g.t.Helper()
	testrepo.Write(g.t, g.dir, map[string]string{name: text})
}

func (g *garden) try(name string, q Query) (string, error) {
	g.t.Helper()
	view := catalog.Resolve(g.caller)
	found := view.LanguageServers()
	if len(found) != 1 {
		g.t.Fatalf("%+v, not run: %+v, problems: %q", found, view.NotRun(), view.Problems)
	}
	file, err := Open(view.Directory, name)
	if err != nil {
		g.t.Fatal(err)
	}
	return g.pool.Ask(context.Background(), view, found[0], file, q)
}

func (g *garden) ask(name string, q Query, want string) {
	g.t.Helper()
	if got, err := g.try(name, q); err != nil || got != want {
		g.t.Errorf("%+v: %v\n%s\nand not\n%s", q, err, got, want)
	}
}

func (g *garden) fails(name string, q Query, part string) {
	g.t.Helper()
	if got, err := g.try(name, q); err == nil || !strings.Contains(err.Error(), part) {
		g.t.Errorf("%+v: %q, %v, and not %q", q, got, err, part)
	}
}

// got are the messages of the method that the server got.
func (g *garden) got(method string) []string {
	g.t.Helper()
	var found []string
	for line := range strings.Lines(testrepo.Read(g.t, g.log)) {
		var m struct {
			Method string `json:"method"`
			ID     any    `json:"id"`
		}
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			g.t.Fatal(err)
		}
		if m.Method == method || fmt.Sprint(m.ID) == method {
			found = append(found, line)
		}
	}
	return found
}

const weed = "warning: a weed near loam-from-the-hill (garden 7)"

func TestAsk(t *testing.T) {
	g := plant(t, "push", `,"settings":{"garden":{"water":"daily"}},"initializationOptions":{"shade":true}`)
	g.write("a.gd", "let bed = 1\n\U0001F331 row\nweed\n")
	g.ask("a.gd", Query{Action: Diagnostics}, "a.gd:3:1: "+weed)
	g.ask("a.gd", Query{Action: Definition, Line: 2, Symbol: "row"}, "a.gd:1:5: let bed = 1")
	g.ask("a.gd", Query{Action: References, Line: 1, Column: 5},
		"/0lib/seeds old.gd:9:2\na.gd:1:5: let bed = 1\na.gd:2:1: \U0001F331 row")
	// The seedling counts as two.
	g.ask("a.gd", Query{Action: Hover, Line: 2, Symbol: "row"}, "```garden\nat 1:3\n```\n\nsoil loam-from-the-hill")
	g.ask("a.gd", Query{Action: Symbols}, "class bed (a.gd:1:5)\n  method row () (a.gd:2:3)")
	g.ask("a.gd", Query{Action: Symbols, Name: "bed"}, "class bed in garden (a.gd:1:5)\n1 more are outside of the project")
	g.fails("a.gd", Query{Action: Hover, Line: 9, Symbol: "row"}, "has no line 9")

	if started := g.got("initialize"); len(started) != 1 || !strings.Contains(started[0], `"shade":true`) ||
		!strings.Contains(started[0], `"processId":null`) {
		t.Errorf("%q", started)
	}
	for id, part := range map[string]string{
		"conf": `["daily",null]`, "s0": `"applied":false`, "s1": "file://", "s2": "-32601",
	} {
		if got := g.got(id); len(got) != 1 || !strings.Contains(got[0], part) {
			t.Errorf("%s: %q", id, got)
		}
	}
	if sent := g.got("workspace/didChangeConfiguration"); len(sent) != 1 || !strings.Contains(sent[0], "daily") {
		t.Errorf("%q", sent)
	}
}

// A file can change without the server, also one that the file needs.
func TestFollowsTheDisk(t *testing.T) {
	g := plant(t, "push", "")
	g.ask("a.gd", Query{Action: Diagnostics}, "No problems in a.gd.")
	g.write("a.gd", "weed\n")
	g.ask("a.gd", Query{Action: Diagnostics}, "a.gd:1:1: "+weed)
	if sent := len(g.got("textDocument/didChange")); sent != 1 {
		t.Errorf("%d changes", sent)
	}
	g.write("b.gd", "bed\n")
	g.ask("a.gd", Query{Action: Diagnostics}, "a.gd:1:1: "+weed)
	if sent := len(g.got("textDocument/didChange")); sent != 2 {
		t.Errorf("%d changes: another file is new, so the server must look again", sent)
	}
	g.ask("a.gd", Query{Action: Diagnostics}, "a.gd:1:1: "+weed)
	if sent := len(g.got("textDocument/didChange")); sent != 2 {
		t.Errorf("%d changes: nothing changed", sent)
	}
	if err := os.Remove(filepath.Join(g.dir, "a.gd")); err != nil {
		t.Fatal(err)
	}
	g.ask("b.gd", Query{Action: Diagnostics}, "No problems in b.gd.")
	if closed := g.got("textDocument/didClose"); len(closed) != 1 || !strings.Contains(closed[0], "a.gd") {
		t.Errorf("%q", closed)
	}
	watched := g.got("workspace/didChangeWatchedFiles")
	if len(watched) != 3 || !strings.Contains(watched[0], `"type":2`) || !strings.Contains(watched[1], `"type":1`) ||
		!strings.Contains(watched[2], `"type":3`) {
		t.Errorf("%q", watched)
	}
}

func TestDiagnosticsOnlyWhenAsked(t *testing.T) {
	g := plant(t, "pull", "")
	g.write("a.gd", "weed\n")
	g.ask("a.gd", Query{Action: Diagnostics}, "a.gd:1:1: "+weed)
	g.fails("a.gd", Query{Action: Symbols, Name: "bed"}, "does not support symbols")
}

func TestServersThatFail(t *testing.T) {
	hover := Query{Action: Hover, Line: 1, Symbol: "bed"}
	t.Run("exit", func(t *testing.T) {
		g := plant(t, "exit", "")
		g.fails("a.gd", hover, `the language server "soil" ended`)
		g.lock.Lock()
		defer g.lock.Unlock()
		if len(g.told) != 1 || !strings.Contains(g.told[0], "the soil is") {
			t.Errorf("%q", g.told)
		}
	})
	t.Run("silent", func(t *testing.T) {
		g := plant(t, "silent", `,"startupTimeout":100,"shutdownTimeout":50`)
		g.fails("a.gd", hover, "did not answer initialize within 100ms")
	})
	t.Run("crash", func(t *testing.T) {
		g := plant(t, "crash", "")
		g.fails("a.gd", hover, "ask again to start it once more")
		g.ask("a.gd", Query{Action: Symbols}, "class bed (a.gd:1:5)\n  method row () (a.gd:2:3)")
		if starts := len(g.got("initialize")); starts != 2 {
			t.Errorf("%d starts", starts)
		}
	})
	t.Run("mute", func(t *testing.T) {
		g := plant(t, "mute", `,"requestTimeout":200`)
		g.ask("a.gd", Query{Action: Diagnostics},
			"The server sent no diagnostics for a.gd within 200ms. It can still work on it.")
	})
	t.Run("busy", func(t *testing.T) {
		old := workLimit
		workLimit = 100 * time.Millisecond
		t.Cleanup(func() { workLimit = old })
		g := plant(t, "busy", "")
		g.ask("a.gd", Query{Action: Diagnostics},
			"No problems in a.gd.\nThe server still reads the project, so this can be incomplete: ask again later.")
	})
	// A server that reads nothing more must hold neither a cancelled call nor the end, and gets no second call.
	t.Run("deaf", func(t *testing.T) {
		g := plant(t, "deaf", `,"shutdownTimeout":100`)
		g.write("a.gd", strings.Repeat("bed\n", 300_000))
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		view := catalog.Resolve(g.caller)
		file, err := Open(view.Directory, "a.gd")
		if err != nil {
			t.Fatal(err)
		}
		started := time.Now()
		if _, err := g.pool.Ask(ctx, view, view.LanguageServers()[0], file, hover); !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
		if !g.pool.open[view.LanguageServers()[0].Ref()].over() {
			t.Error("a server that got a part of a message is still in use")
		}
		if err := g.pool.Close(); err != nil {
			t.Error(err)
		}
		if took := time.Since(started); took > 20*time.Second {
			t.Errorf("it took %s", took)
		}
	})
	t.Run("orphan", func(t *testing.T) {
		g := plant(t, "orphan", "")
		g.fails("a.gd", hover, "ask again to start it once more")
		g.fails("a.gd", hover, "ask again to start it once more")
		if starts := len(g.got("initialize")); starts != 2 {
			t.Errorf("%d starts", starts)
		}
	})
	t.Run("flood", func(t *testing.T) {
		g := plant(t, "flood", "")
		g.fails("a.gd", hover, `the language server "soil" ended`)
	})
	t.Run("value", func(t *testing.T) {
		g := plant(t, "push", `,"workspaceFolder":"${NOWHERE_SET}"`)
		g.fails("a.gd", hover, "no value is stored for NOWHERE_SET")
	})
}

// Two servers that end together report at the same time: neither waits for the report of the other.
func TestReportsAtTheSameTime(t *testing.T) {
	g := plant(t, "orphan", "")
	var calls atomic.Int32
	both := make(chan struct{})
	g.pool = NewPool(func(error) {
		if calls.Add(1) == 2 {
			close(both)
		}
		select {
		case <-both:
		case <-time.After(10 * time.Second):
			t.Error("a report waits for the end of the other")
		}
	})
	for range 2 {
		g.fails("a.gd", Query{Action: Hover, Line: 1, Symbol: "bed"}, "ask again to start it once more")
	}
	if err := g.pool.Close(); err != nil {
		t.Error(err)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("%d reports", got)
	}
}

// A server that the caller does not get any more ends, and so does a cancelled call.
func TestEnds(t *testing.T) {
	g := plant(t, "push", "")
	g.ask("a.gd", Query{Action: Diagnostics}, "No problems in a.gd.")
	g.pool.Keep(nil)
	g.pool.running.Wait()
	if got := g.got("exit"); len(got) != 1 {
		t.Errorf("%q", got)
	}
	g.ask("a.gd", Query{Action: Diagnostics}, "No problems in a.gd.")
	if starts := len(g.got("initialize")); starts != 2 {
		t.Errorf("%d starts", starts)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	view := catalog.Resolve(g.caller)
	if _, err := g.pool.Ask(ctx, view, view.LanguageServers()[0], File{}, Query{}); err == nil {
		t.Error("a cancelled call went on")
	}
}

func TestOpen(t *testing.T) {
	dir, outside := testrepo.Dir(t), testrepo.Dir(t)
	testrepo.Write(t, dir, map[string]string{"in/a.gd": "a", "big.gd": strings.Repeat("a", maxFile+1)})
	testrepo.Write(t, outside, map[string]string{"b.gd": "b"})
	for name, target := range map[string]string{
		"out.gd": filepath.Join(outside, "b.gd"), "folder": outside, "inner.gd": filepath.Join(dir, "in/a.gd"),
	} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"in/a.gd", "inner.gd", filepath.Join(dir, "in/a.gd"), "in/../in/a.gd"} {
		if file, err := Open(dir, name); err != nil || file.Name != "in/a.gd" || file.Text != "a" {
			t.Errorf("%s: %+v, %v", name, file, err)
		}
	}
	for name, part := range map[string]string{
		"": "give the file", "none.gd": "find the file", "in": "is not a file", "big.gd": "at most 8 MB",
		"out.gd": "is not in the project", "folder/b.gd": "is not in the project",
		filepath.Join(outside, "b.gd"): "is not in the project",
	} {
		if _, err := Open(dir, name); err == nil || !strings.Contains(err.Error(), part) {
			t.Errorf("%q: %v", name, err)
		}
	}
}

// The values of a person go before a cut can split one.
func TestRedaction(t *testing.T) {
	s := &session{secrets: []string{"compost-value"}}
	if text := s.cut(strings.Repeat("a", maxText-5) + "compost-value"); strings.Contains(text, "comp") {
		t.Error(text[maxText-20:])
	}
}

func TestPlace(t *testing.T) {
	file := File{Name: "a", Text: "é\U0001F331b\r\nlast"}
	for _, c := range []struct {
		q    Query
		want position
		part string
	}{
		{Query{Line: 1, Symbol: "b"}, position{0, 3}, ""},
		{Query{Line: 1, Column: 5}, position{0, 4}, ""},
		{Query{Line: 1, Column: 6}, position{}, "its column"},
		{Query{Line: 2}, position{}, "its column"},
		{Query{Line: 2, Symbol: "b"}, position{}, `has no "b"`},
		{Query{Line: 0, Column: 1}, position{}, "has no line 0"},
		{Query{Line: 3, Column: 1}, position{}, "has no line 3"},
	} {
		got, err := file.place(c.q)
		if got != c.want || (err == nil) != (c.part == "") || err != nil && !strings.Contains(err.Error(), c.part) {
			t.Errorf("%+v: %v, %v", c.q, got, err)
		}
	}
}
