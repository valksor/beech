package main

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/testrepo"
)

// ownMarker makes the test binary act as an MCP server: marker, folder for its facts, name, more arguments.
const ownMarker = "beech-test-own"

// facts is what a test server saw at its start.
type facts struct {
	Dir  string
	Env  map[string]string
	Args []string
}

func serveOwn(folder, name string, args []string) error {
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	seen := facts{Dir: dir, Env: map[string]string{}, Args: args}
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		seen.Env[key] = value
	}
	data, err := json.Marshal(seen)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(folder, name), data, 0o600); err != nil {
		return err
	}
	server := mcp.NewServer(&mcp.Implementation{Name: name, Version: "1"}, nil)
	for tool, readOnly := range map[string]bool{"report": true, "seed.row": false} {
		server.AddTool(&mcp.Tool{
			Name: tool, InputSchema: map[string]any{"type": "object"},
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly},
		}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: name + " ran " + tool}}}, nil
		})
	}
	if slices.Contains(args, "content") {
		server.AddPrompt(&mcp.Prompt{Name: "plan", Arguments: []*mcp.PromptArgument{{Name: "bed"}}},
			func(_ context.Context, request *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
				return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{
					{Role: "user", Content: &mcp.TextContent{Text: "plan for " + request.Params.Arguments["bed"]}},
				}}, nil
			})
	}
	if slices.Contains(args, "asks") {
		addAsking(server, folder)
	}
	// reason: the end of the input is the normal end
	_ = server.Run(context.Background(), &mcp.StdioTransport{})
	return nil
}

// addAsking adds a tool that asks a person, and one that waits for the end of the call.
func addAsking(server *mcp.Server, folder string) {
	object := map[string]any{"type": "object"}
	server.AddTool(&mcp.Tool{Name: "ask", InputSchema: object},
		func(_ context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if answer, ok := request.Params.InputResponses["q"].(*mcp.ElicitResult); ok {
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "answer " + answer.Action}}}, nil
			}
			return &mcp.CallToolResult{RequestState: "s", InputRequests: mcp.InputRequestMap{
				"q": &mcp.ElicitParams{Message: "Which bed?", RequestedSchema: object},
			}}, nil
		})
	server.AddTool(&mcp.Tool{Name: "wait", InputSchema: object},
		func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if err := os.WriteFile(filepath.Join(folder, "waits"), []byte(strconv.Itoa(os.Getpid())+"."), 0o600); err != nil {
				return nil, err
			}
			<-ctx.Done()
			return nil, ctx.Err()
		})
}

func factsOf(t *testing.T, folder, name string) facts {
	t.Helper()
	var seen facts
	if err := json.Unmarshal([]byte(testrepo.Read(t, filepath.Join(folder, name))), &seen); err != nil {
		t.Fatalf("no facts of %s: %v", name, err)
	}
	return seen
}

func self(t *testing.T) string {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return program
}

// standIn is the declaration of a test server, as JSON. more are further keys, each after a comma.
func standIn(t *testing.T, folder, name, more string) string {
	t.Helper()
	data, err := json.Marshal(declaration{
		Command: self(t), Args: []string{ownMarker, folder, name}, Env: map[string]string{"GORACE": "atexit_sleep_ms=0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(string(data), "}") + more + "}"
}

// addStandIn adds a test server in the form with a command.
func addStandIn(t *testing.T, folder, name string, args ...string) string {
	t.Helper()
	words := []string{"server", "add", name, "--env", "GORACE=atexit_sleep_ms=0", "--", self(t), ownMarker, folder, name}
	return yes(t, append(words, args...)...)
}

// bare is a home without any package, and a project directory.
func bare(t *testing.T) (beech, dir string) {
	t.Helper()
	beech = testrepo.Isolate(t)
	noRole(t)
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"secret_store":"file"}`})
	return beech, testrepo.Dir(t)
}

// configure changes config.json as a person can by hand.
func configure(t *testing.T, beech string, edit func(*config.Config)) {
	t.Helper()
	read, before, err := config.Read(beech)
	if err != nil {
		t.Fatal(err)
	}
	edit(&read)
	if err := config.Write(context.Background(), opened(t), before, read); err != nil {
		t.Fatal(err)
	}
}

// unwritten fails when a file below the folder has the stored value. The "file" store keeps it in credentials.json.
func unwritten(t *testing.T, dir string) {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	err = fs.WalkDir(root.FS(), ".", func(file string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() || file == "credentials.json" {
			return err
		}
		data, err := root.ReadFile(file)
		if strings.Contains(string(data), stored) {
			t.Errorf("%s has the stored value", file)
		}
		return err
	})
	if err := errors.Join(err, root.Close()); err != nil {
		t.Fatal(err)
	}
}

// agent is the client of "beech mcp" in a directory.
type agent struct {
	t       *testing.T
	session *mcp.ClientSession
}

func connectAgent(t *testing.T, dir string, args ...string) agent {
	t.Helper()
	run := command(t, append([]string{"mcp"}, args...)...)
	run.Dir = dir
	client := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil)
	session, err := client.Connect(context.Background(), &mcp.CommandTransport{Command: run}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	})
	return agent{t, session}
}

func (a agent) call(name string, arguments map[string]any) (text string, failed bool) {
	a.t.Helper()
	result, err := a.session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		a.t.Fatalf("%s: %v", name, err)
	}
	var texts []string
	for _, content := range result.Content {
		if block, ok := content.(*mcp.TextContent); ok {
			texts = append(texts, block.Text)
		}
	}
	return strings.Join(texts, "\n"), result.IsError
}

func (a agent) gets(name, key, value string, wants ...string) {
	a.t.Helper()
	text, failed := a.call(name, map[string]any{key: value})
	if failed {
		a.t.Errorf("%s %s: %s", name, value, text)
	}
	contains(a.t, text, wants...)
}

func (a agent) refused(name, key, value string, wants ...string) {
	a.t.Helper()
	text, failed := a.call(name, map[string]any{key: value})
	if !failed {
		a.t.Errorf("%s %s ran: %s", name, value, text)
	}
	contains(a.t, text, wants...)
}

func (a agent) tools() (names, descriptions []string) {
	a.t.Helper()
	list, err := a.session.ListTools(context.Background(), nil)
	if err != nil {
		a.t.Fatal(err)
	}
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
		descriptions = append(descriptions, tool.Description)
	}
	return names, descriptions
}

func TestAnAddedServerIsCalled(t *testing.T) {
	beech, dir := bare(t)
	folder := testrepo.Dir(t)
	site := newGardenSite(t)

	// Each form of "server add".
	added := addStandIn(t, folder, "garden")
	contains(t, added, "server garden that you added", "old: (none)", "It starts: ", "No rule names it",
		"beech rule set <rule> (--dir <path> | --global) --item server/garden")
	web := yes(t, "server", "add", "shed", "--url", site.url+"/mcp", "--header", "Authorization: Bearer ${SHED_TOKEN}")
	contains(t, web, "It contacts: "+site.url, "credential missing", "beech secret set shed SHED_TOKEN",
		`"Authorization":"Bearer ${SHED_TOKEN}"`)
	whole := yes(t, "server", "add", "pond", "--json", standIn(t, folder, "pond", `,"tool_timeout_sec":30,"odd":1`))
	contains(t, whole, "Beech does not read these keys: odd")

	// Without a rule that names it, it is not there.
	before := connectAgent(t, dir)
	if names, _ := before.tools(); !slices.Equal(names, []string{"execute", "load", "search"}) {
		t.Errorf("%v", names)
	}
	before.refused("load", "name", "garden", `"garden" is not available`)
	if output, err := plain(t, "", "server", "check", "garden"); err == nil {
		t.Error(output)
	}

	yes(t, "rule", "set", "r", "--global", "--item", "server/garden", "--item", "server/shed", "--item", "server/pond")
	output, err := typed(t, stored+"\r", "shed", "SHED_TOKEN")
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "server: shed that you added, at "+site.url)
	lacks(t, output, "source:", "package:", stored)
	checked := yes(t, "server", "approve", "garden")
	contains(t, checked, "server garden (that you added)", "New read-only marks: report.")

	a := connectAgent(t, dir)
	names, descriptions := a.tools()
	if want := []string{"call_read", "execute", "load", "search", "write_garden", "write_pond", "write_shed"}; !slices.Equal(names, want) {
		t.Fatalf("%v", names)
	}
	contains(t, descriptions[4], "Run a tool of the MCP server garden that you added")
	a.gets("search", "kind", "server", `"name":"garden"`, `"name":"shed"`, `"name":"pond"`,
		`MCP server \"garden\" that you added`)
	a.gets("load", "name", "garden", `MCP server "garden" that you added: 2 tools`)
	a.gets("load", "name", "garden__report", `Tool garden__report of the MCP server "garden" that you added.`)
	a.gets("call_read", "tool", "garden__report", "garden ran report")
	a.gets("call_read", "tool", "mcp__garden__report", "garden ran report")
	a.gets("write_garden", "tool", "mcp__garden__seed_row", "garden ran seed.row")
	a.gets("write_pond", "tool", "report", "pond ran report")
	// The HTTP one answers only with the token.
	a.gets("load", "name", "shed", `MCP server "shed" that you added: 3 tools`, "shed__dig")
	if text, failed := a.call("write_shed", map[string]any{"tool": "shed__dig"}); failed {
		t.Error(text)
	}

	// A role without it, and a rule that turns it off.
	configure(t, beech, func(c *config.Config) {
		c.Roles = map[string]config.Role{
			"one": {Items: []string{"server/pond"}, Write: true}, "every": {All: true, Write: true},
		}
	})
	if names, _ = connectAgent(t, dir, "--role", "every").tools(); !slices.Equal(names,
		[]string{"call_read", "execute", "load", "search", "write_garden", "write_pond", "write_shed"}) {
		t.Errorf("%v", names)
	}
	one := connectAgent(t, dir, "--role", "one")
	if names, _ = one.tools(); !slices.Equal(names, []string{"call_read", "execute", "load", "search", "write_pond"}) {
		t.Errorf("%v", names)
	}
	one.refused("call_read", "tool", "garden__report", `"garden__report" is not available`)
	configure(t, beech, func(c *config.Config) { c.Rules[0].Off = []string{"server/garden"} })
	a.refused("write_garden", "tool", "garden__report", "is not available")
	a.gets("write_pond", "tool", "report", "pond ran report")

	shown, err := plain(t, "", "show", dir)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, shown, "shed (that you added, http)", "garden (that you added, stdio), not offered: the rule \"r\" turns it off")
	list := listOfServers(t)
	if len(list.Servers) != 3 || list.Servers[0].Name != "garden" || list.Servers[0].Package != "" ||
		list.Servers[0].Server != "garden" || list.Servers[0].Tools != 2 {
		t.Errorf("%+v", list)
	}
	text, err := plain(t, "", "server", "list")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, text, "shed (that you added, http)")
	hidden(t, added, web, whole, checked, shown, text)
}

func TestDirectToolsOfTheProgram(t *testing.T) {
	_, dir := bare(t)
	addStandIn(t, testrepo.Dir(t), "garden")
	yes(t, "rule", "set", "r", "--global", "--item", "server/garden")
	yes(t, "server", "check", "garden")
	direct := connectAgent(t, dir, "--tools", "direct")
	if names, _ := direct.tools(); !slices.Contains(names, "garden__report") || slices.Contains(names, "call_read") {
		t.Errorf("%v", names)
	}
	direct.gets("garden__report", "bed", "north", "garden ran report")
	for _, args := range [][]string{nil, {"--tools", "search"}} {
		if names, _ := connectAgent(t, dir, args...).tools(); !slices.Equal(names,
			[]string{"call_read", "execute", "load", "search", "write_garden"}) {
			t.Errorf("%q: %v", args, names)
		}
	}
}

// plot is a marketplace "shed" with the package beds, whose servers have these names.
func plot(t *testing.T, names ...string) (repo string) {
	t.Helper()
	var declared []string
	for _, name := range names {
		declared = append(declared, `"`+name+`":{"command":"absent-`+name+`"}`)
	}
	return testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"shed","plugins":[{"name":"beds","source":"./beds"}]}`,
		"beds/.mcp.json":                  `{"mcpServers":{` + strings.Join(declared, ",") + `}}`,
		"beds/skills/s/SKILL.md":          "Beds.\n",
	})
}

func publicNames(t *testing.T) []string {
	t.Helper()
	var result []string
	for _, server := range listOfServers(t).Servers {
		result = append(result, server.Name+"="+server.Server+"@"+server.Package)
	}
	return result
}

func TestNamesOfAddedServers(t *testing.T) {
	beech, _ := bare(t)
	refused := func(name string, wants ...string) {
		t.Helper()
		before := testrepo.Read(t, filepath.Join(beech, "config.json"))
		output, err := startTalk(t, "server", "add", name, "--", "x").end()
		if err == nil || strings.Contains(output, "Type yes") {
			t.Errorf("%q: %v: %s", name, err, output)
		}
		contains(t, output, wants...)
		if testrepo.Read(t, filepath.Join(beech, "config.json")) != before {
			t.Errorf("%q changed config.json", name)
		}
	}
	for _, name := range []string{"", "a b", "a.b", "a/b", "..", "_a", "a_", "a__b", strings.Repeat("a", 41), "ā"} {
		refused(name, "cannot be the name of a server")
	}
	yes(t, "server", "add", strings.Repeat("a", 40), "--", "x")

	repo := plot(t, "almanac")
	install(t, repo)
	refused("almanac", `the name "almanac" is taken`, "beds@shed/server/almanac")
	refused("Almanac", `the name "Almanac" is taken`, "beds@shed/server/almanac")
	yes(t, "source", "remove", "shed")
	refused("almanac", "beds@shed/server/almanac")

	addStandIn(t, beech, "garden")
	refused("Garden", `the name "Garden" is taken`, "server/garden")
	yes(t, "server", "remove", "garden")
	refused("GARDEN", `"garden" is the name of server/garden`)
	// A package that comes later gets another public name, also with other letter case.
	install(t, plot(t, "Garden"))
	if got := publicNames(t); !slices.Contains(got, "beds_Garden=Garden@beds@shed") {
		t.Errorf("%v", got)
	}
	addStandIn(t, beech, "garden")
	if got := publicNames(t); !slices.Contains(got, "garden=garden@") || !slices.Contains(got, "beds_Garden=Garden@beds@shed") {
		t.Errorf("%v", got)
	}

	// A name that config.json got by hand, which another server has, makes the own one broken.
	configure(t, beech, func(c *config.Config) { c.OwnServers["almanac"] = []byte(`{"command":"x"}`) })
	list := listOfServers(t)
	broken := slices.IndexFunc(list.Servers, func(s listedServer) bool { return s.Name == "almanac" })
	if broken < 0 || !strings.Contains(list.Servers[broken].Problem, "is taken") {
		t.Errorf("%+v", list)
	}
}

func TestProgramOfAnAddedServer(t *testing.T) {
	beech, dir := bare(t)
	folder, elsewhere := testrepo.Dir(t), testrepo.Dir(t)
	t.Chdir(dir)
	for _, name := range []string{"CLAUDE_PLUGIN_ROOT", "CLAUDE_PLUGIN_DATA", "PLUGIN_ROOT", "PLUGIN_DATA"} {
		t.Setenv(name, "of-the-client")
	}
	declared := map[string]string{
		"plain":   standIn(t, folder, "plain", ""),
		"project": standIn(t, folder, "project", `,"cwd":"${CLAUDE_PROJECT_DIR}"`),
		"other":   standIn(t, folder, "other", `,"cwd":"`+elsewhere+`"`),
	}
	for name, text := range declared {
		yes(t, "server", "add", name, "--json", text)
		configure(t, beech, func(c *config.Config) {
			c.Rules = append(c.Rules, config.Rule{Name: name, Global: true, Items: []string{"server/" + name}})
		})
		if output, err := plain(t, "", "server", "check", name); err != nil {
			t.Fatalf("%s: %v: %s", name, err, output)
		}
	}
	data, err := filepath.EvalSymlinks(filepath.Join(beech, "servers", "plain"))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"plain": data, "project": dir, "other": elsewhere} {
		if got := factsOf(t, folder, name); got.Dir != want {
			t.Errorf("%s started in %s, not in %s", name, got.Dir, want)
		}
	}
	env := factsOf(t, folder, "plain").Env
	for _, name := range []string{"CLAUDE_PLUGIN_ROOT", "CLAUDE_PLUGIN_DATA", "PLUGIN_ROOT", "PLUGIN_DATA"} {
		if value, ok := env[name]; ok {
			t.Errorf("%s=%q", name, value)
		}
	}
	if env["CLAUDE_PROJECT_DIR"] != dir || env["CLAUDE_CONFIG_DIR"] == "" {
		t.Errorf("%v", env)
	}
	for _, part := range filepath.SplitList(env["PATH"]) {
		if !filepath.IsAbs(part) {
			t.Errorf("PATH has %q", part)
		}
	}

	for text, want := range map[string]string{
		`{"command":"./almanac"}`:                                    "is a relative path",
		`{"command":"bin/almanac"}`:                                  "is a relative path",
		`{"command":"x","cwd":"sub"}`:                                "is not an absolute folder or ${CLAUDE_PROJECT_DIR}",
		`{"command":"x","cwd":"${CLAUDE_PROJECT_DIR}/sub"}`:          "is not an absolute folder",
		`{"command":"x","args":["${CLAUDE_PLUGIN_ROOT}/a"]}`:         "CLAUDE_PLUGIN_ROOT is for packages",
		`{"command":"x","env":{"PLUGIN_DATA":"1"}}`:                  "PLUGIN_DATA is for packages",
		`{"command":"x","env_vars":["PLUGIN_ROOT"]}`:                 "PLUGIN_ROOT is for packages",
		`{"url":"https://a.invalid","headersHelper":"$PLUGIN_ROOT"}`: "PLUGIN_ROOT is for packages",
		`{"command":"x","url":"https://a.invalid"}`:                  `both "command" and "url"`,
		`{"args":[]}`: `no "command"`,
		`[1]`:         "is not a JSON object",
		`{`:           "not valid JSON",
	} {
		output, err := startTalk(t, "server", "add", "bad", "--json", text).end()
		if err == nil || strings.Contains(output, "Type yes") || !strings.Contains(output, want) {
			t.Errorf("%s: %v: %s, want %q", text, err, output, want)
		}
	}
	for _, args := range [][]string{
		{"bad"}, {"bad", "--url", "https://a.invalid", "--", "x"}, {"bad", "--header", "A: b", "--", "x"},
		{"bad", "--url", "https://a.invalid", "--env", "A=b"}, {"bad", "--json", "{}", "--url", "https://a.invalid"},
		{"bad", "--"}, {"--", "x"}, {"bad", "--env", "A", "--", "x"}, {"bad", "--env", "A=1", "--env", "A=2", "--", "x"},
		{"bad", "--url", "https://a.invalid", "--header", "A: 1", "--header", "a: 2"},
		{"bad", "--url", "https://a.invalid", "--header", "no-value"},
	} {
		if output, err := plain(t, "", append([]string{"server", "add"}, args...)...); err == nil ||
			strings.Contains(output, "needs an interactive terminal") {
			t.Errorf("%q: %v: %s", args, err, output)
		}
	}

	// A program that only the project has is not started, and neither is a relative one that a rule gives.
	ran := filepath.Join(folder, "planted-ran")
	testrepo.Write(t, dir, map[string]string{"planted": "#!/bin/sh\n: > '" + ran + "'\n"})
	mode(t, filepath.Join(dir, "planted"), 0o755)
	t.Setenv("PATH", dir+string(filepath.ListSeparator)+os.Getenv("PATH"))
	configure(t, beech, func(c *config.Config) {
		c.OwnServers["planted"] = []byte(`{"command":"planted"}`)
		c.OwnServers["ruled"] = []byte(`{"command":"${TOOL}"}`)
		c.Rules = append(c.Rules, config.Rule{
			Name: "more", Global: true, Items: []string{"server/planted", "server/ruled"},
			Env: map[string]string{"TOOL": "./planted"},
		})
	})
	for name, want := range map[string]string{"planted": "not on PATH", "ruled": "is a relative path"} {
		output, err := plain(t, "", "server", "check", name)
		if err == nil || !strings.Contains(output, want) || there(ran) {
			t.Errorf("%s: %v: %s", name, err, output)
		}
	}
}

func TestValuesOfAddedServers(t *testing.T) {
	beech, _ := bare(t)
	site, other := newGardenSite(t), newGardenSite(t)
	header := "Authorization: Bearer ${TOKEN}"
	yes(t, "server", "add", "weather", "--url", site.url+"/mcp", "--header", header)
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"shed","plugins":[{"name":"beds","source":"./beds"}]}`,
		"beds/.mcp.json": `{"mcpServers":{"weather":{"type":"http","url":"` + site.url + `/mcp",` +
			`"headers":{"Authorization":"Bearer ${TOKEN}"}}}}`,
	})
	install(t, repo)
	configure(t, beech, func(c *config.Config) {
		c.Rules = []config.Rule{{Name: "r", Global: true, Packages: []string{"beds@shed"}, Items: []string{"server/weather"}}}
	})
	missing := func(want ...string) {
		t.Helper()
		var got []string
		for _, value := range listedSecrets(t).Missing {
			got = append(got, value.Server+"@"+value.Package+": "+value.Command)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%q, want %q", got, want)
		}
	}
	const own = "weather@: beech secret set weather TOKEN"
	const packaged = "weather@beds@shed: beech secret set 'beds@shed:weather' TOKEN"
	missing(own, packaged)
	ofPackage := secrets.Binding{Source: repo, Package: "beds", Server: "weather", Origin: site.url, Variable: "TOKEN"}

	// The added server does not get the value of a server of a package with the same name.
	keep(t, ofPackage, "of-the-package")
	missing(own)
	if got, err := plain(t, "", "server", "check", "weather"); err == nil {
		t.Errorf("checked with the value of the package: %s", got)
	}
	yes(t, "secret", "remove", "beds@shed:weather", "TOKEN")
	missing(own, packaged)

	output, err := typed(t, stored+"\r", "weather", "TOKEN")
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	// The server of a package with the same name has no value, and the reverse.
	missing(packaged)
	check := func(name string, fine bool) {
		t.Helper()
		got, err := plain(t, "", "server", "check", name)
		if (err == nil) != fine {
			t.Errorf("%s: %v: %s", name, err, got)
		}
		hidden(t, got)
	}
	check("weather", true)
	check("beds:weather", false)
	keep(t, ofPackage, "of-the-package")
	missing()
	// The server repeats the token that it gets. No other file of Beech has it.
	hidden(t, yes(t, "server", "approve", "weather"))
	unwritten(t, beech)

	text, err := plain(t, "", "secret", "list")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, text, "TOKEN for the server weather that you added, at "+site.url+": set ",
		"TOKEN for beds, server weather at "+site.url+", source "+repo)
	lacks(t, text, "not used", stored)
	list := listedSecrets(t)
	if len(list.Values) != 2 || !list.Values[0].Used || !list.Values[1].Used {
		t.Errorf("%+v", list)
	}

	// A changed origin has no value.
	contains(t, yes(t, "server", "add", "weather", "--url", other.url+"/mcp", "--header", header), "credential missing")
	missing(own)
	check("weather", false)
	if text, err = plain(t, "", "secret", "list"); err != nil {
		t.Fatal(err)
	}
	contains(t, text, "not used by the active version", "beech secret set weather TOKEN")

	output = yes(t, "secret", "remove", "weather", "TOKEN")
	contains(t, output, "stored value TOKEN for the server weather that you added")
	lacks(t, output, stored)
	if got := holdings(t); !slices.Equal(got, []string{"beds:weather:TOKEN=of-the-package"}) {
		t.Errorf("%q", got)
	}
	for _, args := range [][]string{{"nothing", "TOKEN"}, {":weather", "TOKEN"}} {
		output, err := typed(t, "v\r", args...)
		if err == nil || !strings.Contains(output, "or the name of a server that you added") {
			t.Errorf("%q: %v: %s", args, err, output)
		}
	}
}

func TestReplacingAnAddedServer(t *testing.T) {
	beech, _ := bare(t)
	site := newGardenSite(t)
	form := []string{"server", "add", "shed", "--url", site.url + "/mcp"}
	yes(t, form...)
	configure(t, beech, func(c *config.Config) {
		c.Rules = []config.Rule{{Name: "r", Global: true, Items: []string{"server/shed"}}}
	})
	yes(t, "server", "approve", "shed")
	kept := func(want bool) {
		t.Helper()
		got := approvals(t, beech)["server/shed"].ReadOnly
		if slices.Equal(got, []string{"forecast", "report"}) != want || (savedLists(t, beech) == 1) != want {
			t.Errorf("approvals %v, %d saved lists, want them: %v", got, savedLists(t, beech), want)
		}
	}
	kept(true)

	output := yes(t, form...)
	lacks(t, output, "read-only marks go", "saved tool list goes")
	kept(true)

	changed := append(slices.Clone(form), "--header", "X-Zone: 7")
	output = no(t, beech, changed...)
	contains(t, output, "old: ", "new: ", "Its approved read-only marks go, because the declaration is another one: forecast, report",
		"Its saved tool list goes")
	kept(true)
	yes(t, changed...)
	kept(false)
	if _, ok := approvals(t, beech)["server/shed"]; ok || savedLists(t, beech) != 0 {
		t.Errorf("%v", approvals(t, beech))
	}
}

func TestRemoveAddedServer(t *testing.T) {
	beech, _ := bare(t)
	folder := testrepo.Dir(t)
	install(t, plot(t, "almanac"))
	addStandIn(t, folder, "garden")
	configure(t, beech, func(c *config.Config) {
		c.Rules = []config.Rule{{
			Name: "r", Global: true, Packages: []string{"beds@shed"}, Items: []string{"server/garden"},
			Off: []string{"server/garden"}, Env: map[string]string{"ZONE": "7"},
		}}
		c.Roles = map[string]config.Role{"one": {Items: []string{"server/garden"}}}
	})
	yes(t, "server", "approve", "garden")
	keep(t, secrets.Binding{Server: "garden", Variable: "KEY"}, stored)
	data := filepath.Join(beech, "servers", "garden")
	testrepo.Write(t, data, map[string]string{"notes": "seeds"})

	for _, args := range [][]string{{"server", "remove", "garden"}, {"server", "add", "garden", "--", "x"}} {
		output, err := plain(t, "yes\n", args...)
		if err == nil || !strings.Contains(output, "needs an interactive terminal") {
			t.Errorf("%q: %v: %s", args, err, output)
		}
	}
	all := []string{
		"its declaration in config.json", `the rule "r" loses server/garden, server/garden`,
		`the role "one" loses server/garden`, "the approved read-only marks of server/garden", "data folder " + data,
		"stored value KEY for the server garden that you added", "saved tool list of server/garden",
	}
	output := no(t, beech, "server", "remove", "garden")
	contains(t, output, all...)
	if !there(data, "notes") || len(kept(t)) != 1 || savedLists(t, beech) != 1 {
		t.Error("a no removed something")
	}
	removed := yes(t, "server", "remove", "garden")
	contains(t, removed, all...)
	hidden(t, output, removed)
	left := settings(t, beech)
	if len(left.OwnServers) != 0 || len(left.Servers) != 0 || len(left.Rules[0].Items) != 0 || len(left.Rules[0].Off) != 0 ||
		len(left.Roles["one"].Items) != 0 || left.Rules[0].Env["ZONE"] != "7" {
		t.Errorf("%+v", left)
	}
	if there(data) || len(kept(t)) != 0 || savedLists(t, beech) != 0 {
		t.Error("something of the server stayed")
	}

	// A broken declaration can be removed too.
	configure(t, beech, func(c *config.Config) { c.OwnServers = map[string]jsontext.Value{"bent": []byte(`{"nothing":1}`)} })
	list := listOfServers(t)
	if i := slices.IndexFunc(list.Servers, func(s listedServer) bool { return s.Name == "bent" }); i < 0 ||
		!strings.Contains(list.Servers[i].Problem, `no "command" and no "url"`) {
		t.Errorf("%+v", list)
	}
	yes(t, "server", "remove", "bent")
	if len(settings(t, beech).OwnServers) != 0 {
		t.Error("the broken one stayed")
	}

	for name, want := range map[string]string{
		"almanac":      "--off beds@shed/server/almanac",
		"beds:almanac": "is a server of beds@shed, not one that you added",
		"nothing":      "no server that you added has the name",
		"..":           "cannot be the name of a server",
	} {
		output, err := startTalk(t, "server", "remove", name).end()
		if err == nil || strings.Contains(output, "Type yes") {
			t.Errorf("%q: %v: %s", name, err, output)
		}
		contains(t, strings.ReplaceAll(output, "'", ""), want)
	}
}

func TestSourcesLeaveAddedServers(t *testing.T) {
	beech, _ := bare(t)
	repo := plot(t, "almanac")
	install(t, repo)
	addStandIn(t, beech, "garden")
	configure(t, beech, func(c *config.Config) {
		c.Rules = []config.Rule{{
			Name: "r", Global: true, Items: []string{"server/garden", "beds@shed/skill/s"}, Env: map[string]string{"ZONE": "7"},
		}}
	})
	yes(t, "server", "approve", "garden")
	keep(t, secrets.Binding{Server: "garden", Variable: "KEY"}, stored)
	want := settings(t, beech)
	untouched := func(after string) {
		t.Helper()
		got := settings(t, beech)
		if string(got.OwnServers["garden"]) != string(want.OwnServers["garden"]) || len(got.Servers) != 1 ||
			!slices.Contains(got.Rules[0].Items, "server/garden") || got.Rules[0].Env["ZONE"] != "7" {
			t.Errorf("after %s: %+v", after, got)
		}
		if values := holdings(t); !slices.Equal(values, []string{":garden:KEY=" + stored}) {
			t.Errorf("after %s: %q", after, values)
		}
		if savedLists(t, beech) != 1 {
			t.Errorf("after %s: %d saved lists", after, savedLists(t, beech))
		}
	}
	change := func(text string) {
		testrepo.Write(t, repo, map[string]string{"beds/notes.md": text})
		testrepo.Commit(t, repo)
	}
	change("One.\n")
	yes(t, "source", "update", "shed")
	untouched("an update")
	yes(t, "source", "follow", "shed")
	change("Two.\n")
	makeDue(t, beech)
	checkNow(t)
	untouched("a followed update")
	lacks(t, yes(t, "package", "remove", "beds@shed"), "garden")
	untouched("package remove")
	lacks(t, yes(t, "source", "remove", "shed"), "garden")
	untouched("source remove")
}
