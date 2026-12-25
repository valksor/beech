package server

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// declaredShed is the shed with declared programs. The role "reader" may not write.
type declaredShed struct {
	t                  *testing.T
	beech, dir, source string
	settings           config.Config
}

// declaredFiles are those of the shed, with programs that show what they got, and a package that lacks a dependency.
func declaredFiles() map[string]string {
	files := maps.Clone(shedFiles)
	files[".claude-plugin/marketplace.json"] = strings.Replace(files[".claude-plugin/marketplace.json"], `]}`,
		`,{"name":"lone","source":"./lone"}]}`, 1)
	files["lone/.claude-plugin/plugin.json"] = `{"name":"lone","dependencies":["nothing"]}`
	files["lone/bin/alone"] = "#!/bin/sh\necho alone\n"
	files["beds/scripts/words.sh"] = "#!/bin/sh\nfor word in \"$@\"; do printf '[%s]\\n' \"$word\"; done\n"
	files["beds/scripts/given.sh"] = "#!/bin/sh\n/usr/bin/env | /usr/bin/sort\n"
	return files
}

func declaring(t *testing.T) *declaredShed {
	t.Helper()
	d := &declaredShed{t: t, beech: testrepo.Isolate(t)}
	installPrograms(t, declaredFiles())
	d.dir = testrepo.Dir(t)
	d.settings = config.Config{
		Version: 1, SecretStore: "file",
		Rules:    []config.Rule{{Name: "shed", Directory: d.dir, Packages: []string{"beds@shed"}}},
		Roles:    map[string]config.Role{"reader": {All: true}},
		Programs: map[string]config.Program{},
	}
	d.write()
	found, err := catalog.Resolve(d.caller("default")).Package("beds")
	if err != nil {
		t.Fatal(err)
	}
	d.source = found.Source
	return d
}

func (d *declaredShed) caller(role string) catalog.Caller {
	return catalog.Caller{Dir: d.dir, Role: role}
}

func (d *declaredShed) write() {
	d.t.Helper()
	data, err := json.Marshal(d.settings)
	if err != nil {
		d.t.Fatal(err)
	}
	testrepo.Write(d.t, d.beech, map[string]string{"config.json": string(data)})
}

// declare declares a program of beds. change can make it another one.
func (d *declaredShed) declare(name string, command []string, change ...func(*config.Program)) {
	d.t.Helper()
	program := config.Program{Source: d.source, Package: "beds@shed", Command: command}
	for _, apply := range change {
		apply(&program)
	}
	d.settings.Programs[name] = program
	d.write()
}

func withArguments(p *config.Program) { p.Arguments = true }

// found is the declared program as the caller of the role sees it.
func (d *declaredShed) found(role, name string) (catalog.Program, catalog.View) {
	d.t.Helper()
	view := catalog.Resolve(d.caller(role))
	i := slices.IndexFunc(view.Programs, func(p catalog.Program) bool { return p.Name == name })
	if i < 0 {
		d.t.Fatalf("no program %s: %+v %v", name, view.Programs, view.Problems)
	}
	return view.Programs[i], view
}

// program calls a declared program with call_read, or with its own tool when direct is set.
func (c *toolClient) program(direct bool, name string, arguments map[string]any) ran {
	c.t.Helper()
	if arguments == nil {
		arguments = map[string]any{} // a nil map would be sent as null
	}
	params := &mcp.CallToolParams{Name: "call_read", Arguments: map[string]any{"tool": name, "arguments": arguments}}
	if direct {
		params = &mcp.CallToolParams{Name: name, Arguments: arguments}
	}
	result, err := c.session.CallTool(context.Background(), params)
	if err != nil {
		c.t.Fatalf("%s: %v", name, err)
	}
	got := ran{failed: result.IsError, started: result.StructuredContent != nil, text: said(result)}
	if got.started {
		data, err := json.Marshal(result.StructuredContent)
		if err != nil {
			c.t.Fatal(err)
		}
		if err := json.Unmarshal(data, &got.out); err != nil {
			c.t.Fatal(err)
		}
	}
	return got
}

func TestADeclaredProgramRuns(t *testing.T) {
	d := declaring(t)
	noWatch(t)
	reader := connect(t, d.caller("reader"))
	listed(t, reader, "execute", "load", "search")
	if got := reader.find(map[string]any{"kind": "program"}); got.Total != 0 {
		t.Errorf("without a declaration: %+v", got.Matches)
	}

	d.declare("hello", []string{"hello", "fixed"}, func(p *config.Program) { p.Description = "Greet the beds" })
	d.declare("drip", []string{"drip"})
	found := reader.find(map[string]any{"kind": "program", "query": "greet"})
	if len(found.Matches) != 1 || found.Matches[0].Name != "program_hello" || found.Matches[0].CallWith != "call_read" ||
		found.Matches[0].Package != "beds@shed" || found.Matches[0].InputSchema == nil || found.Matches[0].Kind != "program" {
		t.Errorf("search: %+v", found.Matches)
	}
	listed(t, reader, "call_read", "execute", "load", "search")
	contains(t, reader.toolList()["search"].Description, "Programs:\n- program_drip: A program of the package beds@shed",
		"\n- program_hello: Greet the beds")
	for _, arguments := range []map[string]any{{"name": "program_hello"}, {"name": "program_hello", "kind": "program"}} {
		contains(t, said(reader.load(arguments)), `Call it with call_read: {"tool": "program_hello"`, "It runs: hello fixed",
			`"additionalProperties":false`, "Greet the beds")
	}
	if got := reader.program(false, "program_hello", nil); got.failed || got.out.Stdout != "hello from beds fixed\n" {
		t.Errorf("call_read: %+v", got)
	}
	// A program of a package that it needs counts, as in run.
	if got := reader.program(false, "program_drip", nil); got.failed || got.out.Stdout != "drip\n" {
		t.Errorf("a program of a dependency: %+v", got)
	}
	// The role gets no other program of the package.
	for _, name := range []string{"program_both", "both", "beds__hello"} {
		if got := reader.program(false, name, nil); !got.failed || got.started || !strings.Contains(got.text, "is not available") {
			t.Errorf("%s: %+v", name, got)
		}
	}
	for name, arguments := range map[string]map[string]any{
		"a file of an item": {"name": "program_hello", "file": "x"}, "another kind": {"name": "program_hello", "kind": "tool"},
		"an unknown program": {"name": "program_both", "kind": "program"},
	} {
		if got := reader.load(arguments); !got.IsError {
			t.Errorf("load %s: %s", name, said(got))
		}
	}

	caller := d.caller("reader")
	caller.Direct = true
	each := connect(t, caller)
	tools := each.toolList()
	if names := slices.Sorted(maps.Keys(tools)); !slices.Equal(names, []string{"load", "program_drip", "program_hello", "search"}) {
		t.Errorf("direct: %v", names)
	}
	if hello := tools["program_hello"]; hello == nil || !hello.Annotations.ReadOnlyHint || hello.Description != "Greet the beds" {
		t.Errorf("the tool: %+v", hello)
	}
	if got := each.find(map[string]any{"kind": "program", "query": "hello"}); len(got.Matches) != 1 ||
		got.Matches[0].CallWith != "program_hello" {
		t.Errorf("direct search: %+v", got.Matches)
	}
	contains(t, said(each.load(map[string]any{"name": "program_hello"})), "Call it by its name")
	if got := each.program(true, "program_hello", nil); got.failed || got.out.Stdout != "hello from beds fixed\n" {
		t.Errorf("the direct call: %+v", got)
	}

	// A declaration that changes or goes applies at the next call.
	d.declare("hello", []string{"hello", "changed"})
	for client, direct := range map[*toolClient]bool{reader: false, each: true} {
		if got := client.program(direct, "program_hello", nil); got.out.Stdout != "hello from beds changed\n" {
			t.Errorf("changed, direct %v: %+v", direct, got)
		}
	}
	delete(d.settings.Programs, "hello")
	d.write()
	for client, direct := range map[*toolClient]bool{reader: false, each: true} {
		if got := client.program(direct, "program_drip", nil); got.failed {
			t.Errorf("the other one, direct %v: %+v", direct, got)
		}
	}
	if got := reader.program(false, "program_hello", nil); !got.failed || got.started {
		t.Errorf("removed: %+v", got)
	}
}

func TestDeclaredProgramRulesAndRoles(t *testing.T) {
	d := declaring(t)
	d.declare("hello", []string{"hello"})
	const ref = "beds@shed/program/hello"
	rule := config.Rule{Name: "shed", Directory: d.dir}
	with := func(change func(*config.Rule)) []config.Rule {
		next := rule
		change(&next)
		return []config.Rule{next}
	}
	packaged := with(func(r *config.Rule) { r.Packages = []string{"beds@shed"} })
	for name, test := range map[string]struct {
		rules  []config.Rule
		role   config.Role
		reason string // empty when the program is offered
	}{
		"the package":        {packaged, config.Role{All: true}, ""},
		"only the reference": {with(func(r *config.Rule) { r.Items = []string{ref} }), config.Role{All: true}, ""},
		"off": {with(func(r *config.Rule) { r.Packages, r.Off = []string{"beds@shed"}, []string{ref} }),
			config.Role{All: true}, `the rule "shed" turns it off`},
		"the package off": {with(func(r *config.Rule) { r.Items, r.Off = []string{ref}, []string{"beds@shed"} }),
			config.Role{All: true}, `the rule "shed" turns its package off`},
		"no rule":               {nil, config.Role{All: true}, "no matching rule turns it on"},
		"a role with another":   {packaged, config.Role{Items: []string{"beds@shed/skill/s"}}, `the role "r" does not allow it`},
		"a role with the item":  {packaged, config.Role{Items: []string{ref}}, ""},
		"a role with the whole": {packaged, config.Role{Packages: []string{"beds@shed"}}, ""},
	} {
		d.settings.Rules, d.settings.Roles["r"] = test.rules, test.role
		d.write()
		got, view := d.found("r", "hello")
		if got.Reason != test.reason || got.Problem != "" {
			t.Errorf("%s: %q, %q", name, got.Reason, got.Problem)
		}
		if _, offered := view.Program("program_hello"); offered != (test.reason == "") {
			t.Errorf("%s: offered %v", name, offered)
		}
	}

	// The reference alone turns on no item of the package, and lets the role run nothing else.
	d.settings.Rules = with(func(r *config.Rule) { r.Items = []string{ref} })
	d.settings.Roles["r"] = config.Role{All: true, Write: true}
	d.write()
	view := catalog.Resolve(d.caller("r"))
	if _, err := view.Package("beds"); err == nil {
		t.Error("run must not get the package")
	}
	if slices.ContainsFunc(view.Items, func(i catalog.Item) bool { return i.Offered() && i.Package == "beds" }) {
		t.Errorf("items: %+v", view.Items)
	}

	d.settings.Rules = packaged
	d.write()
	other := d.caller("default")
	other.Dir = testrepo.Dir(t)
	if view := catalog.Resolve(other); view.Programs[0].Reason != "no matching rule turns it on" {
		t.Errorf("another directory: %+v", view.Programs[0])
	}

	d.settings.Rules = with(func(r *config.Rule) { r.Items = []string{"beds@shed/program/none"} })
	d.write()
	if notes := strings.Join(catalog.Resolve(d.caller("default")).Notes, "\n"); !strings.Contains(notes,
		`names beds@shed/program/none, which is not a program that you declared`) {
		t.Errorf("notes: %s", notes)
	}

	// A package that lacks a dependency has no program, and nothing of the working folder stands in for one.
	d.settings.Rules = with(func(r *config.Rule) { r.Packages = []string{"lone@shed"} })
	d.declare("alone", []string{"alone"}, func(p *config.Program) { p.Package = "lone@shed" })
	if got, _ := d.found("default", "alone"); !strings.HasPrefix(got.Problem, "the package is off: its dependency") ||
		got.Offered() {
		t.Errorf("a missing dependency: %+v", got)
	}
}

func TestDeclaredProgramOfAnotherSource(t *testing.T) {
	d := declaring(t)
	d.declare("hello", []string{"hello"})
	if got, _ := d.found("default", "hello"); !got.Offered() {
		t.Fatalf("before: %+v", got)
	}
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	old, err := home.Source("shed")
	if err != nil {
		t.Fatal(err)
	}
	if err := home.RemoveSource(context.Background(), "shed", old); err != nil {
		t.Fatal(err)
	}
	if got, _ := d.found("default", "hello"); got.Problem != "the package beds@shed is not installed" {
		t.Errorf("removed: %+v", got)
	}
	installPrograms(t, declaredFiles())
	if got, view := d.found("default", "hello"); !strings.HasPrefix(got.Problem,
		"it is declared for another source of the marketplace: ") {
		t.Errorf("a second source: %+v %v", got, view.Problems)
	}
}

func TestDeclaredProgramCommands(t *testing.T) {
	d := declaring(t)
	for name, test := range map[string]struct {
		command []string
		offered bool
	}{
		"a name in bin":            {[]string{"hello"}, true},
		"a name of a dependency":   {[]string{"drip"}, true},
		"a path":                   {[]string{"scripts/mark.sh"}, true},
		"a script with arguments":  {[]string{"sh", "scripts/plain.sh", "x"}, true},
		"an interpreter alone":     {[]string{"sh"}, false},
		"another program":          {[]string{"/bin/ls"}, false},
		"a program of another one": {[]string{"stray"}, false},
		"inline shell":             {[]string{"sh", "-c", "echo"}, false},
		"bun":                      {[]string{"scripts/bun.ts"}, false},
		"bun as the interpreter":   {[]string{"bun", "scripts/bun.ts"}, false},
		"not there":                {[]string{"bin/none"}, false},
	} {
		d.declare("p", test.command)
		got, _ := d.found("default", "p")
		if got.Offered() != test.offered || (got.Problem == "") != test.offered {
			t.Errorf("%s: %q", name, got.Problem)
		}
	}
}

func TestDeclaredProgramThatAnUpdateRemoves(t *testing.T) {
	d := declaring(t)
	noWatch(t)
	d.declare("hello", []string{"hello"})
	c := connect(t, d.caller("reader"))
	if got := c.program(false, "program_hello", nil); got.failed {
		t.Fatalf("before: %+v", got)
	}
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	source, err := home.Source("shed")
	if err != nil {
		t.Fatal(err)
	}
	testrepo.Git(t, source.Address, "", "rm", "--quiet", "beds/bin/hello")
	testrepo.Git(t, source.Address, "", "commit", "--quiet", "--message", "without hello")
	next, err := home.PrepareUpdate(context.Background(), "shed")
	if err != nil {
		t.Fatal(err)
	}
	if err := home.Activate(context.Background(), next); err != nil {
		t.Fatal(err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
	if got := c.program(false, "program_hello", nil); !got.failed || got.started {
		t.Errorf("after: %+v", got)
	}
	if got, _ := d.found("reader", "hello"); !strings.HasPrefix(got.Reason, "its command cannot start: ") {
		t.Errorf("the reason: %+v", got)
	}
}

func TestDeclaredProgramArguments(t *testing.T) {
	d := declaring(t)
	d.declare("words", []string{"sh", "scripts/words.sh", "fixed"}, withArguments)
	d.declare("fixed", []string{"hello"})
	d.declare("where", []string{"scripts/where.sh"})
	if err := os.Mkdir(filepath.Join(d.dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	c := connect(t, d.caller("reader"))
	// Each word arrives as it is, and none of them is an option of the interpreter.
	got := c.program(false, "program_words", map[string]any{"args": []string{"-c", "echo no", "--", "$HOME", ""}})
	if got.failed || got.out.Stdout != "[fixed]\n[-c]\n[echo no]\n[--]\n[$HOME]\n[]\n" {
		t.Errorf("arguments: %+v", got)
	}
	for _, arguments := range []map[string]any{nil, {"args": []string{}}, {"args": nil}} {
		if got := c.program(false, "program_words", arguments); got.out.Stdout != "[fixed]\n" {
			t.Errorf("%v: %+v", arguments, got)
		}
	}
	refused := func(name string, arguments map[string]any, want string) {
		t.Helper()
		if got := c.program(false, name, arguments); !got.failed || got.started || !strings.Contains(got.text, want) {
			t.Errorf("%s %v: %+v", name, arguments, got)
		}
	}
	refused("program_fixed", map[string]any{"args": []string{"x"}}, `takes no "args"`)
	refused("program_fixed", map[string]any{"args": []string{}}, `takes no "args"`)
	if got := c.program(false, "program_fixed", map[string]any{}); got.failed {
		t.Errorf("no arguments: %+v", got)
	}
	for name, arguments := range map[string]map[string]any{
		"an unknown key": {"input": "x"}, "a key in other case": {"Args": []string{"x"}}, "a text as args": {"args": "x"},
		"a number in args": {"args": []any{1}}, "a text as time": {"timeout_seconds": "1"},
		"a part of a second": {"timeout_seconds": 1.5}, "a number as directory": {"directory": 1},
	} {
		if got := c.program(false, "program_words", arguments); !got.failed || got.started ||
			!strings.Contains(got.text, `the arguments of program_words are "args", "directory" and "timeout_seconds"`) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	for seconds, want := range map[int]bool{0: false, 1: true, 600: true, 601: false} {
		got := c.program(false, "program_fixed", map[string]any{"timeout_seconds": seconds})
		if got.failed == want || got.started != want {
			t.Errorf("timeout %d: %+v", seconds, got)
		}
	}
	got = c.program(false, "program_where", map[string]any{"directory": "sub"})
	if want := filepath.Join(d.dir, "sub") + "\n" + d.dir + "\n"; got.out.Stdout != want {
		t.Errorf("a folder below: %+v", got)
	}
	for _, directory := range []string{"..", "missing", filepath.Dir(d.dir)} {
		refused("program_where", map[string]any{"directory": directory}, "the directory")
	}
}

func TestDeclaredProgramGetsWhatRunGets(t *testing.T) {
	d := declaring(t)
	t.Setenv("GARDEN_OF_THE_CLIENT", "not for a program")
	const stored = "stored-value-of-the-scripts"
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := secrets.Open(home, "file").Set(context.Background(),
		secrets.Binding{Source: d.source, Package: "beds", Variable: "TOKEN"}, stored, ""); err != nil {
		t.Fatal(err)
	}
	// The rule names only the program, and its value still arrives.
	d.settings.Rules = append(d.settings.Rules, config.Rule{
		Name: "zone", Directory: d.dir, Items: []string{"beds@shed/program/given"}, Env: map[string]string{"ZONE": "7"},
	})
	d.declare("given", []string{"scripts/given.sh"})
	caller := d.caller("default")
	caller.RunTool = true
	c := connect(t, caller)
	run := c.run("beds", "scripts/given.sh")
	declared := c.program(false, "program_given", nil)
	if run.failed || declared.failed || declared.out.Stdout != run.out.Stdout {
		t.Errorf("run got:\n%s\nthe program got:\n%s %s", run.out.Stdout, declared.out.Stdout, declared.text)
	}
	contains(t, declared.out.Stdout, "\nTOKEN="+stored+"\n", "\nZONE=7\n", "CLAUDE_PLUGIN_ROOT=")
	if strings.Contains(declared.out.Stdout, "GARDEN_OF_THE_CLIENT") {
		t.Errorf("the client's environment passed: %s", declared.out.Stdout)
	}
}

func TestDeclaredProgramEnds(t *testing.T) {
	d := declaring(t)
	graces(t, 100*time.Millisecond, 100*time.Millisecond)
	d.declare("hold", []string{"scripts/hold.sh"}, withArguments)
	for name, end := range map[string]func(c *toolClient, cancel context.CancelFunc){
		"a cancelled call":   func(_ *toolClient, cancel context.CancelFunc) { cancel() },
		"the end of Beech":   func(c *toolClient, _ context.CancelFunc) { c.stop() },
		"a client that left": func(c *toolClient, _ context.CancelFunc) { _ = c.input.Close() },
	} {
		c := connect(t, d.caller("reader"))
		folder := signalFolder(t)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			// reason: the call ends without an answer, and the processes are what is checked
			_, _ = c.session.CallTool(ctx, &mcp.CallToolParams{Name: "call_read", Arguments: map[string]any{
				"tool": "program_hold", "arguments": map[string]any{"args": []string{folder, "a", "ignore"}},
			}})
		}()
		pids := started(t, folder, "a")
		end(c, cancel)
		gone(t, pids)
		<-done
		cancel()
		if t.Failed() {
			t.Fatal(name)
		}
	}
}

func TestCallReadWithPrograms(t *testing.T) {
	// A server with the public name "program" has a tool with the name of a declared program.
	l := newLab(t, func(l *lab) map[string]any {
		l.files["beds/look.sh"] = "echo the program looks\n"
		return map[string]any{"program": l.program("beds", nil)}
	})
	l.approvals = map[string]string{"program": `["look"]`}
	l.programs = fmt.Sprintf(`"look":{"source":%q,"package":"beds@shed","command":["sh","look.sh"]}`, l.source())
	l.configure()
	shortWatch(t)

	c, notified := counted(t, l.caller)
	listed(t, c, "call_read", "execute", "load", "search", "write_program")
	contains(t, said(c.invoke("call_read", map[string]any{"tool": "program_look"})), "the program looks")
	c.use("call_read", "program__look", "beds ran look")
	// write_<server> knows no programs.
	c.refuse("write_program", "program_look", "is not available")
	// The calls saved the list of the server, which changed the catalog.
	c.find(map[string]any{})
	notified(true)

	caller := l.caller
	caller.Direct = true
	each := connect(t, caller)
	l.check("program")
	waitFor(t, "the tools of the server", func() bool { return each.toolList()["program__look"] != nil })
	contains(t, said(each.invoke("program_look", map[string]any{})), "the program looks")
	each.ran("program__look", "beds ran look")
	notified(false)

	l.rule = `"items":["beds@shed/program/look"]`
	l.configure()
	waitFor(t, "only the program", func() bool { return slices.Equal(c.names(), []string{"call_read", "execute", "load", "search"}) })
	notified(true)

	l.rule = `"items":["beds@shed/skill/s"]`
	l.configure()
	waitFor(t, "neither", func() bool { return slices.Equal(c.names(), []string{"execute", "load", "search"}) })
	notified(true)

	l.rule = `"items":["beds@shed/program/look"]`
	l.configure()
	waitFor(t, "the program again", func() bool { return slices.Equal(c.names(), []string{"call_read", "execute", "load", "search"}) })
	notified(true)
	notified(false)
}
