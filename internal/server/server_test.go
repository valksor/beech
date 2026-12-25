package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

type request struct {
	ID     any    `json:"id"`
	Method string `json:"method"`
	raw    json.RawMessage
}

// recorded returns the startup messages of the first MCP server start in a client recording.
func recorded(t *testing.T, file string) []request {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "clients", file))
	if err != nil {
		t.Fatal(err)
	}
	var requests []request
	seen := map[string]bool{}
	for line := range bytes.Lines(data) {
		var record struct {
			Kind  string          `json:"kind"`
			Value json.RawMessage `json:"value"`
		}
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		if record.Kind != "mcp-in" {
			continue
		}
		next := request{raw: record.Value}
		if err := json.Unmarshal(record.Value, &next); err != nil {
			t.Fatal(err)
		}
		if next.Method == "tools/call" {
			break
		}
		seen[next.Method] = true
		requests = append(requests, next)
	}
	if !seen["server/discover"] || !seen["tools/list"] {
		t.Fatalf("%s has no complete startup: %v", file, seen)
	}
	return requests
}

type content struct {
	Text string `json:"text"`
}

type response struct {
	ID     any    `json:"id"`
	Method string `json:"method"`
	Result struct {
		Instructions      string       `json:"instructions"`
		Tools             []mcp.Tool   `json:"tools"`
		Prompts           []mcp.Prompt `json:"prompts"`
		StructuredContent searchOutput `json:"structuredContent"`
		Content           []content    `json:"content"`
		IsError           bool         `json:"isError"`
		Messages          []struct {
			Content content `json:"content"`
		} `json:"messages"`
	} `json:"result"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (r response) text() string {
	var texts []string
	for _, block := range r.Result.Content {
		texts = append(texts, block.Text)
	}
	for _, message := range r.Result.Messages {
		texts = append(texts, message.Content.Text)
	}
	if r.Error != nil {
		texts = append(texts, r.Error.Message)
	}
	return strings.Join(texts, "\n")
}

type client struct {
	t    *testing.T
	in   io.Writer
	out  <-chan response
	seen []string // the notifications
	next int
}

// serve starts the server, as a client does with the program.
func serve(t *testing.T, caller catalog.Caller) *client {
	t.Helper()
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- Run(context.Background(), caller, inRead, outWrite)
		_ = outWrite.Close() // reason: a pipe never fails to close
	}()
	out := make(chan response, 100)
	go func() {
		defer close(out)
		lines := bufio.NewScanner(outRead)
		lines.Buffer(nil, 4<<20)
		for lines.Scan() {
			var got response
			if err := json.Unmarshal(lines.Bytes(), &got); err != nil {
				t.Errorf("not a message: %v: %s", err, lines.Text())
				return
			}
			out <- got
		}
	}()
	t.Cleanup(func() {
		_ = inWrite.Close() // reason: a pipe never fails to close
		for range out {     // the server must not wait for a reader while it ends
		}
		if err := <-done; err != nil {
			t.Errorf("server ended with an error: %v", err)
		}
	})
	return &client{t: t, in: inWrite, out: out}
}

func (c *client) write(raw []byte) {
	c.t.Helper()
	if _, err := c.in.Write(append(bytes.TrimSpace(raw), '\n')); err != nil {
		c.t.Fatal(err)
	}
}

// read returns the next message and remembers each notification.
func (c *client) read() response {
	c.t.Helper()
	select {
	case got, ok := <-c.out:
		if !ok {
			c.t.Fatal("the server ended")
		}
		if got.ID == nil {
			c.seen = append(c.seen, got.Method)
		}
		return got
	case <-time.After(5 * time.Second):
		c.t.Fatalf("no message after 5 seconds; notifications: %v", c.seen)
		return response{}
	}
}

func (c *client) send(raw []byte, id any) response {
	c.t.Helper()
	c.write(raw)
	for {
		if got := c.read(); got.ID == id {
			return got
		}
	}
}

// await reads until each notification arrived.
func (c *client) await(methods ...string) {
	c.t.Helper()
	for slices.ContainsFunc(methods, func(m string) bool { return !slices.Contains(c.seen, m) }) {
		c.read()
	}
}

func (c *client) call(method string, params map[string]any) response {
	c.t.Helper()
	c.next++
	id := "t" + strconv.Itoa(c.next)
	params["_meta"] = map[string]any{
		"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "t", "version": "0"},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}
	raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		c.t.Fatal(err)
	}
	return c.send(raw, id)
}

func (c *client) tool(name string, arguments map[string]any) response {
	c.t.Helper()
	got := c.call("tools/call", map[string]any{"name": name, "arguments": arguments})
	if got.Error != nil {
		c.t.Fatalf("%s: %s", name, got.Error.Message)
	}
	return got
}

// search returns the names of all offered items that the query finds.
func (c *client) search(query string) []string {
	c.t.Helper()
	got := c.tool("search", map[string]any{"query": query, "limit": maxLimit})
	if got.Result.IsError {
		c.t.Fatalf("search: %s", got.text())
	}
	var names []string
	for _, found := range got.Result.StructuredContent.Matches {
		names = append(names, found.Name)
	}
	slices.Sort(names)
	return names
}

func (c *client) load(arguments map[string]any) response {
	c.t.Helper()
	return c.tool("load", arguments)
}

func (c *client) prompts() []string {
	c.t.Helper()
	var names []string
	for _, prompt := range c.call("prompts/list", map[string]any{}).Result.Prompts {
		names = append(names, prompt.Name)
	}
	return names
}

func (c *client) description() string {
	c.t.Helper()
	for _, tool := range c.call("tools/list", map[string]any{}).Result.Tools {
		if tool.Name == "search" {
			return tool.Description
		}
	}
	c.t.Fatal("no search tool")
	return ""
}

func install(t *testing.T, repo string) {
	t.Helper()
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	found, err := home.Prepare(context.Background(), repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(home.Activate(context.Background(), found), found.Close()); err != nil {
		t.Fatal(err)
	}
}

const roles = `"roles":{"full":{"all":true},"limited":{"packages":["seeds@garden"]},"helper":{"all":true}}`

// gardenConfig turns on seeds, and with it its dependency tools, in dir.
func gardenConfig(t *testing.T, beech, dir, roles string) {
	t.Helper()
	testrepo.Write(t, beech, map[string]string{"config.json": fmt.Sprintf(
		`{"version":1,"rules":[{"name":"garden","directory":%q,"packages":["seeds@garden"]}],%s}`, dir, roles)})
}

// garden installs the example and returns the Beech home and the directory of the rule.
func garden(t *testing.T) (beech, dir string) {
	t.Helper()
	beech = testrepo.Isolate(t)
	install(t, testrepo.Example(t))
	dir = testrepo.Dir(t)
	gardenConfig(t, beech, dir, roles)
	return beech, dir
}

// everything has the items, and the server "almanac" of seeds.
var everything = []string{
	"almanac", "seeds:harvest", "seeds:sower", "tools:beds:plan", "tools:compost", "tools:pruning", "tools:water",
}

var everyPrompt = []string{"seeds:harvest", "tools:beds:plan", "tools:compost", "tools:pruning", "tools:water"}

func shortWatch(t *testing.T) {
	t.Helper()
	old := watchInterval
	watchInterval = 20 * time.Millisecond
	// Registered before the server, so it runs after the server ended.
	t.Cleanup(func() { watchInterval = old })
}

// Real client startups must complete for every caller, because a host may refuse the whole turn otherwise.
func TestRecordedStartup(t *testing.T) {
	callers := map[string]func(t *testing.T) catalog.Caller{
		"valid": func(t *testing.T) catalog.Caller {
			_, dir := garden(t)
			return catalog.Caller{Dir: dir, Role: "full"}
		},
		"bad role": func(t *testing.T) catalog.Caller {
			testrepo.Isolate(t)
			return catalog.Caller{Dir: t.TempDir(), RoleErr: errors.New("bad role")}
		},
		"no directory": func(t *testing.T) catalog.Caller {
			testrepo.Isolate(t)
			return catalog.Caller{DirErr: errors.New("no directory"), Role: "full"}
		},
		"broken config.json": func(t *testing.T) catalog.Caller {
			beech := testrepo.Isolate(t)
			testrepo.Write(t, beech, map[string]string{"config.json": "{"})
			return catalog.Caller{Dir: t.TempDir(), Role: "full"}
		},
		"broken state.json": func(t *testing.T) catalog.Caller {
			beech := testrepo.Isolate(t)
			testrepo.Write(t, beech, map[string]string{"state.json": "{"})
			return catalog.Caller{Dir: t.TempDir(), Role: "full"}
		},
	}
	for _, file := range []string{"claude-code-2.1.357.jsonl", "codex-0.180.0.jsonl"} {
		for name, caller := range callers {
			t.Run(file+"/"+name, func(t *testing.T) {
				send := serve(t, caller(t))
				tools := []string{"execute", "load", "search"}
				if name == "valid" {
					tools = []string{"call_read", "execute", "load", "search"}
				}
				for _, req := range recorded(t, file) {
					if req.Method == "subscriptions/listen" {
						continue // its response comes only when the client ends the subscription
					}
					checkStartup(t, req.Method, send.send(req.raw, req.ID), tools)
				}
			})
		}
	}
}

func checkStartup(t *testing.T, method string, got response, tools []string) {
	t.Helper()
	switch {
	case got.Error != nil:
		t.Fatalf("%s: %s", method, got.Error.Message)
	case method == "server/discover" && !strings.HasPrefix(got.Result.Instructions, basicIntro):
		t.Errorf("instructions: %q", got.Result.Instructions)
	case method == "tools/list":
		checkTools(t, got.Result.Tools, tools)
	}
}

func checkTools(t *testing.T, tools []mcp.Tool, want []string) {
	t.Helper()
	var names []string
	for _, tool := range tools {
		names = append(names, tool.Name)
		if !tool.Annotations.ReadOnlyHint || tool.Meta["anthropic/alwaysLoad"] != true {
			t.Errorf("%s: %+v %v", tool.Name, tool.Annotations, tool.Meta)
		}
	}
	if !slices.Equal(names, want) {
		t.Errorf("tools: %v", names)
	}
}

func TestProblemsAreInEachAnswer(t *testing.T) {
	beech, dir := garden(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	send := serve(t, catalog.Caller{Dir: link, Role: "full"})
	if got := send.tool("search", map[string]any{}); len(got.Result.StructuredContent.Problems) != 0 ||
		got.Result.StructuredContent.Total != len(everything) {
		t.Errorf("a good caller: %+v", got.Result.StructuredContent)
	}
	if got := send.load(map[string]any{"name": "tools:water"}); len(got.Result.Content) != 1 {
		t.Errorf("a good caller gets one block: %+v", got.Result.Content)
	}

	// The last valid copy still applies, and each answer says that the file is broken.
	testrepo.Write(t, beech, map[string]string{"config.json": "{"})
	found := send.tool("search", map[string]any{}).Result.StructuredContent
	if found.Total != len(everything) || len(found.Problems) != 1 || !strings.Contains(found.Problems[0], "config.json") {
		t.Errorf("search: %+v", found)
	}
	for _, name := range []string{"tools:water", "tools:nothing"} {
		if got := send.load(map[string]any{"name": name}); !strings.Contains(got.text(), "last valid copy") {
			t.Errorf("load %s: %s", name, got.text())
		}
	}
	if got := send.call("prompts/get", map[string]any{"name": "tools:water"}); got.Error != nil {
		t.Errorf("prompt: %s", got.text())
	}

	_, roleErr := scope.Role(new(string), nil)
	bad := serve(t, catalog.Caller{Dir: dir, RoleErr: roleErr})
	if got := bad.tool("search", map[string]any{}).Result.StructuredContent; got.Total != 0 ||
		!slices.Contains(got.Problems, roleErr.Error()) {
		t.Errorf("a bad role: %+v", got)
	}

	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if got := send.tool("search", map[string]any{}).Result.StructuredContent; got.Total != 0 || len(got.Problems) == 0 {
		t.Errorf("a removed directory: %+v", got)
	}
}

// A sandbox can make the home folder read-only.
func TestReadOnlyHome(t *testing.T) {
	beech, dir := garden(t)
	if err := os.Chmod(beech, 0o500); err != nil {
		t.Fatal(err)
	}
	send := serve(t, catalog.Caller{Dir: dir, Role: "full"})
	if got := send.search(""); !slices.Equal(got, everything) {
		t.Errorf("search: %v", got)
	}
	if got := send.load(map[string]any{"name": "tools:water"}); got.Result.IsError || len(got.Result.Content) != 1 {
		t.Errorf("load: %s", got.text())
	}
	if _, err := os.Lstat(filepath.Join(beech, "config.valid.json")); !os.IsNotExist(err) {
		t.Errorf("the test needs a folder that cannot be written: %v", err)
	}
}

func TestSearchAndLoad(t *testing.T) {
	_, dir := garden(t)
	send := serve(t, catalog.Caller{Dir: dir, Role: "full"})
	if got := send.search(""); !slices.Equal(got, everything) {
		t.Fatalf("all: %v", got)
	}
	if got := send.prompts(); !slices.Equal(got, everyPrompt) {
		t.Errorf("prompts: %v", got)
	}
	if got := send.search("BED plan"); !slices.Equal(got, []string{"seeds:sower", "tools:beds:plan"}) {
		t.Errorf("each word, without case: %v", got)
	}
	if got := send.search("bed nothing"); len(got) != 0 {
		t.Errorf("each word must appear: %v", got)
	}

	// The name match comes first, then the match in a description.
	first := send.tool("search", map[string]any{"query": "water", "limit": 1}).Result.StructuredContent
	if first.Total != 1 || first.Matches[0].Name != "tools:water" || first.Matches[0].ArgumentHint != "<bed> [minutes]" ||
		first.Matches[0].Package != "tools@garden" {
		t.Errorf("water: %+v", first)
	}
	ranked := send.tool("search", map[string]any{"query": "bed"}).Result.StructuredContent.Matches
	if len(ranked) != 3 || ranked[0].Name != "tools:beds:plan" || ranked[1].Name != "seeds:sower" {
		t.Errorf("a name match comes first: %+v", ranked)
	}
	commands := send.tool("search", map[string]any{"kind": "agent"}).Result.StructuredContent.Matches
	if len(commands) != 1 || commands[0].Name != "seeds:sower" || !slices.Equal(commands[0].AllowedTools, []string{"Read", "Grep"}) {
		t.Errorf("agents: %+v", commands)
	}
	if got := send.tool("search", map[string]any{"kind": "plugin"}); !got.Result.IsError {
		t.Errorf("an unknown kind: %+v", got.Result)
	}

	water := send.load(map[string]any{"name": "water", "arguments": `"north bed" 5`})
	if water.Result.IsError || !strings.HasPrefix(water.text(), "Folder of this command: ") ||
		!strings.HasSuffix(water.text(), "Water the bed \"north bed\" for 5 minutes. Without minutes, use ten. "+
			"All arguments: \"north bed\" 5\n") {
		t.Errorf("water: %s", water.text())
	}
	prompt := send.call("prompts/get", map[string]any{"name": "tools:water", "arguments": map[string]any{"arguments": `"north bed" 5`}})
	if prompt.text() != water.text() {
		t.Errorf("the prompt differs from load:\n%s\n%s", prompt.text(), water.text())
	}
	sower := send.load(map[string]any{"name": "seeds:sower"}).text()
	if !strings.Contains(sower, "Model: inherit\nTools: Read, Grep\n\nYou plan when to sow.") {
		t.Errorf("sower: %s", sower)
	}
	if got := send.load(map[string]any{"name": "seeds:harvest"}).text(); !strings.Contains(got, "Beech did not run them.") ||
		!strings.Contains(got, "!`date +%j`") {
		t.Errorf("harvest: %s", got)
	}
	seasons := send.load(map[string]any{"name": "tools:pruning", "file": "seasons.md"})
	if seasons.Result.IsError || !strings.HasPrefix(seasons.text(), "| Season | Cut |") {
		t.Errorf("seasons: %s", seasons.text())
	}
	if got := send.load(map[string]any{"name": "tools:pruning", "kind": "command"}); !got.Result.IsError {
		t.Errorf("the kind limits the name: %s", got.text())
	}

	frost := send.load(map[string]any{"name": "tools:frost"})
	if !frost.Result.IsError || !strings.Contains(frost.text(), "only a person may run it") {
		t.Errorf("frost: %s", frost.text())
	}
	if got := send.call("prompts/get", map[string]any{"name": "tools:frost"}); got.Error == nil {
		t.Errorf("a person-only item is no prompt: %s", got.text())
	}
}

func TestPromptNames(t *testing.T) {
	beech := testrepo.Isolate(t)
	for market, files := range map[string]map[string]string{
		"one": {"a/commands/c.md": "C.\n", "a/skills/quiet/SKILL.md": "---\nuser-invocable: false\n---\nQ.\n"},
		"two": {"a/commands/c.md": "C.\n"},
	} {
		files[".claude-plugin/marketplace.json"] = `{"name":"` + market + `","plugins":[{"name":"a","source":"./a"}]}`
		install(t, testrepo.New(t, files))
	}
	testrepo.Write(t, beech, map[string]string{
		"config.json": `{"version":1,"rules":[{"name":"r","global":true,"packages":["a@one","a@two"]}]}`,
	})
	send := serve(t, catalog.Caller{Dir: testrepo.Dir(t), Role: scope.DefaultRole})
	if got := send.search(""); !slices.Equal(got, []string{"a@one:c", "a@one:quiet", "a@two:c"}) {
		t.Errorf("search: %v", got)
	}
	if got := send.prompts(); !slices.Equal(got, []string{"a@one:c", "a@two:c"}) {
		t.Errorf("prompts: %v", got)
	}
	if got := send.call("prompts/get", map[string]any{"name": "a@two:c"}); got.Error != nil ||
		!strings.Contains(got.text(), "/two/") {
		t.Errorf("get: %s", got.text())
	}
}

// same checks that the answer for a hidden item is the answer for an item that does not exist.
func same(t *testing.T, how string, answer func(name string) string, hidden, missing string) {
	t.Helper()
	got, want := answer(hidden), answer(missing)
	if strings.ReplaceAll(got, hidden, "X") != strings.ReplaceAll(want, missing, "X") {
		t.Errorf("%s: a hidden item can be told from a missing one:\n%s\n%s", how, got, want)
	}
}

func TestTwoRolesInOneDirectory(t *testing.T) {
	_, dir := garden(t)
	full := serve(t, catalog.Caller{Dir: dir, Role: "full"})
	limited := serve(t, catalog.Caller{Dir: dir, Role: "limited"})
	if got := full.search(""); !slices.Equal(got, everything) {
		t.Errorf("full: %v", got)
	}
	if got := limited.search(""); !slices.Equal(got, []string{"almanac", "seeds:harvest", "seeds:sower"}) {
		t.Errorf("limited: %v", got)
	}
	if got := limited.search("water"); len(got) != 0 {
		t.Errorf("search: %v", got)
	}
	if got := limited.prompts(); !slices.Equal(got, []string{"seeds:harvest"}) {
		t.Errorf("prompts: %v", got)
	}
	if got := limited.description(); strings.Contains(got, "tools:") || strings.Contains(got, "Packages: seeds, tools") {
		t.Errorf("description: %s", got)
	}
	load := func(extra map[string]any) func(string) string {
		return func(name string) string {
			arguments := map[string]any{"name": name}
			maps.Copy(arguments, extra)
			got := limited.load(arguments)
			if !got.Result.IsError || !strings.Contains(got.text(), "beech show "+dir+" --role limited") {
				t.Errorf("load %v: %s", arguments, got.text())
			}
			return got.text()
		}
	}
	same(t, "exact name", load(nil), "tools:water", "tools:nothing")
	same(t, "bare name", load(nil), "water", "nothing")
	same(t, "person only", load(nil), "tools:frost", "tools:nothing")
	same(t, "file", load(map[string]any{"file": "seasons.md"}), "tools:pruning", "tools:nothing")
	same(t, "kind", load(map[string]any{"kind": "command"}), "tools:water", "tools:nothing")
	same(t, "prompt", func(name string) string {
		got := limited.call("prompts/get", map[string]any{"name": name})
		if got.Error == nil {
			t.Errorf("prompt %s: %s", name, got.text())
		}
		return got.text()
	}, "tools:water", "tools:nothing")
	// The other direction: the same calls work with the other role.
	for _, arguments := range []map[string]any{
		{"name": "tools:water"}, {"name": "water"}, {"name": "tools:pruning", "file": "seasons.md"},
	} {
		if got := full.load(arguments); got.Result.IsError {
			t.Errorf("full %v: %s", arguments, got.text())
		}
	}
}

// listen sends the subscription of the recorded client, so that the server tells it about changes.
func listen(t *testing.T, send *client) {
	t.Helper()
	for _, req := range recorded(t, "claude-code-2.1.357.jsonl") {
		if req.Method == "subscriptions/listen" {
			send.write(req.raw)
			send.await("notifications/subscriptions/acknowledged")
			return
		}
	}
	t.Fatal("the recording has no subscription")
}

const (
	toolsChanged   = "notifications/tools/list_changed"
	promptsChanged = "notifications/prompts/list_changed"
)

func TestNarrowedRoleWhileRunning(t *testing.T) {
	beech, dir := garden(t)
	shortWatch(t)
	send := serve(t, catalog.Caller{Dir: dir, Role: "helper"})
	listen(t, send)
	if got := send.search(""); !slices.Equal(got, everything) {
		t.Fatalf("before: %v", got)
	}
	before := send.description()
	// The watcher looked several times by now, and nothing changed.
	time.Sleep(100 * time.Millisecond)
	send.description()
	if slices.Contains(send.seen, toolsChanged) || slices.Contains(send.seen, promptsChanged) {
		t.Fatalf("a change without a change: %v", send.seen)
	}

	gardenConfig(t, beech, dir, `"roles":{"helper":{"items":["seeds@garden/command/harvest"]}}`)
	if got := send.search(""); !slices.Equal(got, []string{"seeds:harvest"}) {
		t.Errorf("the next search: %v", got)
	}
	if got := send.load(map[string]any{"name": "tools:water"}); !got.Result.IsError {
		t.Errorf("the next load: %s", got.text())
	}
	send.await(toolsChanged, promptsChanged)
	if got := send.description(); got == before || strings.Contains(got, "tools:") {
		t.Errorf("description: %s", got)
	}
	if got := send.prompts(); !slices.Equal(got, []string{"seeds:harvest"}) {
		t.Errorf("prompts: %v", got)
	}

	// Widened again, the prompts come back.
	send.seen = nil
	gardenConfig(t, beech, dir, roles)
	send.await(toolsChanged, promptsChanged)
	if got := send.prompts(); !slices.Equal(got, everyPrompt) {
		t.Errorf("prompts: %v", got)
	}
}

// A call sees a change before the watcher does. The watcher must also see that the change is taken back.
func TestAChangeThatIsTakenBackBeforeTheWatcherLooks(t *testing.T) {
	beech, dir := garden(t)
	old := watchInterval
	watchInterval = time.Second
	t.Cleanup(func() { watchInterval = old })
	send := serve(t, catalog.Caller{Dir: dir, Role: "helper"})
	listen(t, send)
	before := send.description()

	gardenConfig(t, beech, dir, `"roles":{"helper":{"items":["seeds@garden/command/harvest"]}}`)
	if got := send.search(""); !slices.Equal(got, []string{"seeds:harvest"}) {
		t.Fatalf("the next search: %v", got)
	}
	send.await(toolsChanged, promptsChanged)
	send.seen = nil
	gardenConfig(t, beech, dir, roles)
	send.await(toolsChanged, promptsChanged)
	if got := send.description(); got != before {
		t.Errorf("description: %s", got)
	}
}

// repository makes a repository with one commit and a linked worktree of it.
func repository(t *testing.T, main, worktree string) {
	t.Helper()
	testrepo.Write(t, main, map[string]string{"file": "x"})
	testrepo.Commit(t, main)
	testrepo.Git(t, main, "", "worktree", "add", "--quiet", "--detach", worktree)
}

func TestWorktreeWhileRunning(t *testing.T) {
	beech := testrepo.Isolate(t)
	install(t, testrepo.Example(t))
	rule := testrepo.Dir(t)
	gardenConfig(t, beech, rule, roles)
	shortWatch(t)

	changes := map[string]func(t *testing.T, main, worktree, entry string){
		"the entry names another directory": func(t *testing.T, _, _, entry string) {
			testrepo.Write(t, entry, map[string]string{"gitdir": filepath.Join(t.TempDir(), ".git") + "\n"})
		},
		"the entry is removed": func(t *testing.T, _, _, entry string) {
			if err := os.RemoveAll(entry); err != nil {
				t.Fatal(err)
			}
		},
		"the .git file names another repository": func(t *testing.T, _, worktree, _ string) {
			other, otherTree := testrepo.Dir(t), filepath.Join(testrepo.Dir(t), "tree")
			repository(t, other, otherTree)
			testrepo.Write(t, worktree, map[string]string{".git": "gitdir: " + filepath.Join(other, ".git", "worktrees", "tree") + "\n"})
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			main := filepath.Join(rule, strconv.Itoa(len(name)), "project")
			worktree := filepath.Join(testrepo.Dir(t), "linked")
			repository(t, main, worktree)

			send := serve(t, catalog.Caller{Dir: worktree, Role: "full"})
			listen(t, send)
			if got := send.search(""); !slices.Equal(got, everything) {
				t.Fatalf("before: %v", got)
			}
			if got := send.load(map[string]any{"name": "tools:water"}); got.Result.IsError {
				t.Fatalf("before: %s", got.text())
			}
			if got := send.prompts(); !slices.Equal(got, everyPrompt) {
				t.Fatalf("before: %v", got)
			}

			change(t, main, worktree, filepath.Join(main, ".git", "worktrees", "linked"))
			if got := send.search(""); len(got) != 0 {
				t.Errorf("search: %v", got)
			}
			got := send.load(map[string]any{"name": "tools:water"})
			if !got.Result.IsError || !strings.Contains(got.text(), `"tools:water" is not available`) {
				t.Errorf("load: %s", got.text())
			}
			send.await(toolsChanged, promptsChanged)
			if got := send.prompts(); len(got) != 0 {
				t.Errorf("prompts: %v", got)
			}
		})
	}

	t.Run("a forged .git file", func(t *testing.T) {
		main := filepath.Join(rule, "forged", "project")
		worktree := filepath.Join(testrepo.Dir(t), "linked")
		repository(t, main, worktree)
		forged := testrepo.Dir(t)
		testrepo.Write(t, forged, map[string]string{".git": "gitdir: " + filepath.Join(main, ".git", "worktrees", "linked") + "\n"})

		send := serve(t, catalog.Caller{Dir: forged, Role: "full"})
		if got := send.search(""); len(got) != 0 {
			t.Errorf("search: %v", got)
		}
		if got := send.load(map[string]any{"name": "tools:water"}); !got.Result.IsError {
			t.Errorf("load: %s", got.text())
		}
		if got := send.prompts(); len(got) != 0 {
			t.Errorf("prompts: %v", got)
		}
		if got := serve(t, catalog.Caller{Dir: worktree, Role: "full"}).search(""); !slices.Equal(got, everything) {
			t.Errorf("the real worktree: %v", got)
		}
	})
}

func TestLargeCatalog(t *testing.T) {
	beech := testrepo.Isolate(t)
	files := map[string]string{}
	var plugins []string
	for pkg := range 20 {
		name := fmt.Sprintf("bed%02d", pkg)
		plugins = append(plugins, fmt.Sprintf(`{"name":%q,"source":"./%s"}`, name, name))
		for i := range 10 {
			files[fmt.Sprintf("%s/skills/plant%d/SKILL.md", name, i)] = "---\ndescription: " + strings.Repeat("Grün wächst ", 20) + "\n---\nText.\n"
		}
		for i := range 5 {
			files[fmt.Sprintf("%s/commands/pick%d.md", name, i)] = "---\ndescription: pick\n---\nPick.\n"
		}
	}
	files[".claude-plugin/marketplace.json"] = `{"name":"big","plugins":[` + strings.Join(plugins, ",") + `]}`
	install(t, testrepo.New(t, files))
	var all []string
	for pkg := range 20 {
		all = append(all, fmt.Sprintf(`"bed%02d@big"`, pkg))
	}
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"rules":[{"name":"all","global":true,"packages":[` +
		strings.Join(all, ",") + `]}]}`})
	caller := catalog.Caller{Dir: testrepo.Dir(t), Role: scope.DefaultRole}

	start := time.Now()
	view := catalog.Resolve(caller)
	t.Logf("one catalog call with %d items took %s", len(view.Items), time.Since(start))
	if len(view.Items) != 300 || len(view.Problems) != 0 {
		t.Fatalf("%d items, %v", len(view.Items), view.Problems)
	}

	send := serve(t, caller)
	got := send.description()
	if len(got) > maxDescription || !utf8.ValidString(got) {
		t.Errorf("%d bytes, valid %v", len(got), utf8.ValidString(got))
	}
	listed := strings.Count(got, "\n- ")
	if want := fmt.Sprintf("Not listed here: %d items.", 300-listed); listed == 0 || !strings.Contains(got, want) {
		t.Errorf("%d listed, want %q:\n%s", listed, want, got)
	}
	last := "bed19:plant9"
	if strings.Contains(got, last) {
		t.Fatalf("%s must be hidden", last)
	}
	if found := send.search(last); !slices.Equal(found, []string{last}) {
		t.Errorf("search: %v", found)
	}
	if found := send.tool("search", map[string]any{}).Result.StructuredContent; found.Total != 300 || len(found.Matches) != defaultLimit {
		t.Errorf("default limit: %d of %d", len(found.Matches), found.Total)
	}
	if found := send.tool("search", map[string]any{"limit": 1000}).Result.StructuredContent; len(found.Matches) != maxLimit {
		t.Errorf("maximum limit: %d", len(found.Matches))
	}
}

// Commands and agents are counts, and they are hidden items too when the list is cut there.
func TestDescribeCounts(t *testing.T) {
	item := func(pkg, kind, name string) catalog.Item {
		found := catalog.Item{Name: pkg + ":" + name, Package: pkg}
		found.Info.Name, found.Info.Kind, found.Info.Description = name, kind, "about\nit"
		return found
	}
	view := catalog.View{Items: []catalog.Item{
		item("a", "skill", "s"), item("a", "command", "c"), item("a", "command", "d"), item("a", "agent", "g"),
	}}
	hidden := item("b", "command", "c")
	hidden.Reason = "no"
	view.Items = append(view.Items, hidden)
	want := basicIntro + " Packages: a.\nSkills:\n- a:s: about it\nCommands and agents per package:\n- a: 2 commands, 1 agent"
	if got := describe(view); got != want {
		t.Errorf("got:\n%s", got)
	}

	view.Items = nil
	for i := range 150 {
		view.Items = append(view.Items, item(fmt.Sprintf("package-with-a-long-name-%03d", i), "command", "c"))
	}
	got := describe(view)
	listed := strings.Count(got, "\n- ")
	if len(got) > maxDescription || listed == 0 || !strings.Contains(got, fmt.Sprintf("Not listed here: %d items.", 150-listed)) {
		t.Errorf("%d bytes, %d listed:\n%s", len(got), listed, got)
	}
}

// snapshotOf returns each file below dir with its mode and content.
func snapshotOf(t *testing.T, dir string) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(dir, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		found[name] = info.Mode().String()
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			found[name] += info.ModTime().String() + string(data)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestNoToolChangesAFile(t *testing.T) {
	beech, dir := garden(t)
	before := snapshotOf(t, os.Getenv("HOME"))
	send := serve(t, catalog.Caller{Dir: dir, Role: "full"})
	send.search("")
	for _, arguments := range []map[string]any{
		{"name": "tools:pruning"}, {"name": "tools:water", "arguments": "a"}, {"name": "seeds:sower"},
		{"name": "tools:pruning", "file": "scripts/count.sh"}, {"name": "tools:frost"}, {"name": "nothing"},
	} {
		send.load(arguments)
	}
	send.call("prompts/get", map[string]any{"name": "tools:water"})
	after := snapshotOf(t, os.Getenv("HOME"))

	valid := filepath.Join(beech, "config.valid.json")
	if _, ok := after[valid]; !ok {
		t.Error("no copy of the configuration")
	}
	delete(after, valid)
	delete(before, valid)
	for name, content := range after {
		if before[name] != content {
			t.Errorf("%s changed", name)
		}
	}
	if len(after) != len(before) {
		t.Errorf("%d files before, %d after", len(before), len(after))
	}
}

func TestTypedText(t *testing.T) {
	for want, values := range map[string]map[string]string{
		"":                  nil,
		`"north bed" 5`:     {"arguments": "north bed", "2": "5"},
		`north "" 5`:        {"arguments": "north", "2": "", "3": "5"},
		`'say "x y"' last`:  {"arguments": `say "x y"`, "2": "last"},
		`"it's cold" don't`: {"arguments": "it's cold", "2": "don't"},
		"north bed 5":       {"arguments": "north bed 5"}, // the whole text in one value
	} {
		if got := typedText(values); got != want {
			t.Errorf("%v: got %s, want %s", values, got, want)
		}
	}
}

func TestFirstLine(t *testing.T) {
	if got, want := firstLine([]string{"tools", "seeds", "tools"}), basicIntro+" Packages: seeds, tools."; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	var many []string
	for i := range 60 {
		many = append(many, fmt.Sprintf("package-%02d", i))
	}
	got := firstLine(many)
	if len(got) > maxFirstLine || !strings.Contains(got, "package-00, ") || !strings.HasSuffix(got, " more.") {
		t.Errorf("got %d bytes: %q", len(got), got)
	}
	if got := firstLine([]string{strings.Repeat("x", 300)}); got != basicIntro {
		t.Errorf("a name that does not fit: %q", got)
	}
}

// Real packages have long descriptions, and a skill that is not named is hard to find.
func TestDescribeShortensBeforeItHides(t *testing.T) {
	var view catalog.View
	for i := range 30 {
		view.Items = append(view.Items, catalog.Item{
			Name: fmt.Sprintf("tools:skill-%02d", i), Package: "tools", Marketplace: "garden",
			Info: pkgformat.Item{Kind: "skill", Name: fmt.Sprintf("skill-%02d", i), Description: strings.Repeat("grow ", 40)},
		})
	}
	got := describe(view)
	if len(got) > maxDescription || !strings.Contains(got, "tools:skill-29: grow") || strings.Contains(got, "Not listed") {
		t.Errorf("%d bytes:\n%s", len(got), got)
	}
}
