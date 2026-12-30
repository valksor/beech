package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/codemode"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/lsp/lsptest"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// marker makes the test binary act as an MCP server: marker, signal folder, name of the server.
const marker = "beech-test-garden"

func TestMain(m *testing.M) {
	lsptest.Main()
	if len(os.Args) > 3 && os.Args[1] == marker {
		serveGarden(os.Args[2], os.Args[3])
		os.Exit(0)
	}
	// The test binary is also the worker of "execute", which gets no variable.
	if len(os.Args) == 2 && os.Args[1] == codemode.WorkerCommand {
		if variables := os.Environ(); len(variables) != 0 {
			_, _ = fmt.Fprintln(os.Stderr, "the worker has variables:", len(variables))
			os.Exit(3)
		}
		if err := codemode.RunWorker(); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	// The test binary is also the worker that an async hook starts.
	if len(os.Args) == 3 && os.Args[1] == hooks.WorkerCommand {
		if err := hooks.Work(context.Background(), os.Args[2], false); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// note adds a line to the log of the test servers, which the tests count.
func note(folder, format string, args ...any) {
	file, err := os.OpenFile(filepath.Join(folder, "log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = fmt.Fprintf(file, format+"\n", args...)
		err = errors.Join(err, file.Close())
	}
	if err != nil {
		panic(err)
	}
}

// until waits for a file of the test, and reports false when ctx ends first.
func until(ctx context.Context, file string) bool {
	for !exists(file) {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(5 * time.Millisecond):
		}
	}
	return true
}

func serveGarden(folder, name string) {
	note(folder, "start %s %d", name, os.Getpid())
	if id := os.Getenv("CLAUDE_CODE_SESSION_ID"); id != "" {
		note(folder, "session %s %s", name, id)
	}
	if exists(filepath.Join(folder, "child-"+name)) {
		// A process of the server that outlives no end of its group.
		child := exec.Command("/bin/sleep", "60")
		if err := child.Start(); err != nil {
			os.Exit(1)
		}
		note(folder, "start child %d", child.Process.Pid)
	}
	key := os.Getenv("GARDEN_KEY")
	_, _ = fmt.Fprintln(os.Stderr, "stderr-of-the-garden "+key)
	if exists(filepath.Join(folder, "slow-"+name)) {
		until(context.Background(), filepath.Join(folder, "go"))
	}
	server := gardenServer(folder, name, key)
	if old, talks := talking(name); talks {
		server = talkServer(folder, old)
	}
	// reason: the end of the input is the normal end
	_ = server.Run(context.Background(), &mcp.StdioTransport{})
}

// bigNumber is above what a float holds exactly.
const bigNumber = "9007199254740993"

// gardenServer says that each list stays fresh for an hour, and repeats the key in texts of its own.
func gardenServer(folder, name, key string) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "garden " + key, Version: "1"}, &mcp.ServerOptions{
		SetCacheable: func(_ context.Context, _ mcp.Request, c *mcp.Cacheable) { c.TTLMs = 3_600_000 },
	})
	object := map[string]any{"type": "object"}
	add := func(tool, description string, readOnly bool, schema any, handler mcp.ToolHandler) {
		server.AddTool(&mcp.Tool{
			Name: tool, Description: description, InputSchema: schema,
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly},
		}, func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			note(folder, "call %s %s %s", name, tool, request.Params.Arguments)
			return handler(ctx, request)
		})
	}
	answer := func(text string) *mcp.CallToolResult {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
	}
	echo := func(tool string) mcp.ToolHandler {
		return func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return answer(name + " ran " + tool), nil
		}
	}
	for tool, description := range map[string]string{
		"a__b": "Has two underlines", "count": "Count the rows", "dig": "Dig a bed, with the key " + key,
		"herb.pick": "Pick a herb", "seed.row": "Seed with a dot", "seed_row": "Seed with an underline",
	} {
		add(tool, description, tool == "count", object, echo(tool))
	}
	add("look", "Look at the beds", true, map[string]any{
		"type": "object", "properties": map[string]any{"bed": map[string]any{"type": "string"}},
	}, echo("look"))
	add("big", strings.Repeat("long ", 200), false, map[string]any{
		"type": "object", "description": strings.Repeat("x", maxShownSchema),
	}, echo("big"))
	add("data", "Give data", false, object, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: "two beds"},
				&mcp.ImageContent{Data: []byte("picture"), MIMEType: "image/png"},
			},
			StructuredContent: json.RawMessage(`{"beds":[{"row":` + bigNumber + `}]}`),
		}, nil
	})
	add("fail", "Fail", false, object, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		result := answer("the bed is frozen")
		result.IsError = true
		return result, nil
	})
	add("wire", "Refuse", false, object, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return nil, &jsonrpc.Error{Code: -32000, Message: "bad key " + key}
	})
	add("die", "End the program", false, object, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		os.Exit(4)
		return nil, nil
	})
	add("hold", "Wait for the test", false, object, func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if !until(ctx, filepath.Join(folder, "release")) {
			return nil, ctx.Err()
		}
		return answer("released " + name), nil
	})
	var lock sync.Mutex
	arrived, both := 0, make(chan struct{})
	add("meet", "Wait for a second call", false, object, func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		lock.Lock()
		if arrived++; arrived == 2 {
			close(both)
		}
		lock.Unlock()
		select {
		case <-both:
			return answer("met"), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	if exists(filepath.Join(folder, "typed-"+name)) {
		server.AddTool(&mcp.Tool{Name: "typed", Description: "Give rows", InputSchema: object, OutputSchema: object},
			func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				result := answer("rows")
				result.StructuredContent = json.RawMessage(`{"row":1}`)
				return result, nil
			})
	}
	if exists(filepath.Join(folder, "verdict-"+name)) {
		add("verdict", "Decide for a hook", true, object, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return answer(fileOrNothing(filepath.Join(folder, "verdict-"+name))), nil
		})
	}
	if exists(filepath.Join(folder, "content-"+name)) {
		addContent(server, folder, key)
	}
	if exists(filepath.Join(folder, "code-"+name)) {
		codeTools(server, folder, name)
	}
	// A test gives a server more tools: one name in each line of "more-<name>".
	for tool := range strings.Lines(fileOrNothing(filepath.Join(folder, "more-"+name))) {
		tool = strings.TrimSuffix(tool, "\n")
		add(tool, "One more", false, object, echo(tool))
	}
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
			result, err := next(ctx, method, request)
			list, ok := result.(*mcp.ListToolsResult)
			if !ok || err != nil {
				return result, err
			}
			note(folder, "list %s", name)
			// Tools that only the list has can be such that the SDK of this server would not serve.
			if odd := fileOrNothing(filepath.Join(folder, "odd-"+name)); odd != "" {
				var tools []*mcp.Tool
				if err := json.Unmarshal([]byte(odd), &tools); err != nil {
					return nil, err
				}
				grown := *list
				grown.Tools = append(slices.Clone(list.Tools), tools...)
				list, result = &grown, &grown
			}
			if !exists(filepath.Join(folder, "unmarked")) {
				return result, nil
			}
			changed := *list
			changed.Tools = nil
			for _, tool := range list.Tools {
				copied := *tool
				copied.Annotations = nil
				changed.Tools = append(changed.Tools, &copied)
			}
			return &changed, nil
		}
	})
	return server
}

func fileOrNothing(file string) string {
	data, err := os.ReadFile(file)
	if err != nil {
		return "" // reason: most tests give a server no such file
	}
	return string(data)
}

// lab is an installed package "beds" with test servers, and the folder where they note what they got.
type lab struct {
	t                  *testing.T
	beech, dir, folder string
	repo               string
	files              map[string]string
	caller             catalog.Caller
	// rule, roles and approvals are parts of config.json.
	rule, roles string
	own         string            // the members of "own_servers"
	approvals   map[string]string // the approved tools as JSON, by declared server name, or "server/<name>"
	programs    string            // the members of "programs"
}

// program is the declaration of a test server.
func (l *lab) program(name string, more map[string]any) map[string]any {
	l.t.Helper()
	self, err := os.Executable()
	if err != nil {
		l.t.Fatal(err)
	}
	// A program with the race detector sleeps one second before it ends.
	result := map[string]any{
		"command": self, "args": []string{marker, l.folder, name}, "env": map[string]any{"GORACE": "atexit_sleep_ms=0"},
	}
	for key, value := range more {
		if key == "env" {
			maps.Copy(result["env"].(map[string]any), value.(map[string]any))
		} else {
			result[key] = value
		}
	}
	return result
}

func (l *lab) declare(servers map[string]any) {
	l.t.Helper()
	data, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		l.t.Fatal(err)
	}
	l.files["beds/.mcp.json"] = string(data)
}

// newLab installs the servers. declare gets the lab for the declarations, which name its signal folder.
func newLab(t *testing.T, declare func(l *lab) map[string]any) *lab {
	t.Helper()
	l := &lab{t: t, beech: testrepo.Isolate(t), folder: testrepo.Dir(t), repo: t.TempDir(), files: map[string]string{
		".claude-plugin/marketplace.json": `{"name":"shed","plugins":[{"name":"beds","source":"./beds"}]}`,
		"beds/skills/s/SKILL.md":          "Beds. Use mcp__plugin_beds_beds__look.\n",
	}, approvals: map[string]string{"beds": `["look"]`}}
	graces(t, 100*time.Millisecond, 100*time.Millisecond)
	l.declare(declare(l))
	testrepo.Write(t, l.repo, l.files)
	testrepo.Commit(t, l.repo)
	install(t, l.repo)
	l.dir = testrepo.Dir(t)
	l.caller = catalog.Caller{Dir: l.dir, Role: scope.DefaultRole}
	l.configure()
	t.Cleanup(func() { gone(t, l.pids("")) })
	return l
}

// oneServer is a lab with the stdio server "beds".
func oneServer(t *testing.T) *lab {
	t.Helper()
	return newLab(t, func(l *lab) map[string]any { return map[string]any{"beds": l.program("beds", nil)} })
}

// source is the address of the marketplace.
func (l *lab) source() string {
	l.t.Helper()
	view := catalog.Resolve(l.caller)
	for _, server := range view.Servers {
		if !server.Own() {
			return server.Source
		}
	}
	return "none"
}

func (l *lab) configure() {
	l.t.Helper()
	rule := l.rule
	if rule == "" {
		rule = `"packages":["beds@shed"]`
	}
	config := func(servers string) {
		testrepo.Write(l.t, l.beech, map[string]string{"config.json": `{"version":1,"secret_store":"file",` +
			`"rules":[{"name":"r","global":true,` + rule + `}],"roles":{` + l.roles + `},"servers":{` + servers + `},` +
			`"own_servers":{` + l.own + `},"programs":{` + l.programs + `}}`})
	}
	config("")
	var approved []string
	for name, tools := range l.approvals {
		if strings.HasPrefix(name, "server/") {
			approved = append(approved, fmt.Sprintf(`%q:{"read_only":%s}`, name, tools))
			continue
		}
		approved = append(approved, fmt.Sprintf(`"beds@shed/server/%s":{"source":%q,"read_only":%s}`, name, l.source(), tools))
	}
	config(strings.Join(approved, ","))
}

// publish commits the files and switches to the new snapshot, as "source update" does.
func (l *lab) publish() {
	l.t.Helper()
	testrepo.Write(l.t, l.repo, l.files)
	testrepo.Commit(l.t, l.repo)
	home, err := store.Open()
	if err != nil {
		l.t.Fatal(err)
	}
	found, err := home.PrepareUpdate(context.Background(), "shed")
	if err != nil {
		l.t.Fatal(err)
	}
	if err := errors.Join(home.Activate(context.Background(), found), found.Close()); err != nil {
		l.t.Fatal(err)
	}
}

// keep stores a value for a server of beds.
func (l *lab) keep(server, variable, value string) {
	l.t.Helper()
	home, err := store.Open()
	if err != nil {
		l.t.Fatal(err)
	}
	view := catalog.Resolve(l.caller)
	found, err := view.Server("beds:"+server, true)
	if err != nil {
		l.t.Fatal(err)
	}
	err = secrets.Open(home, "file").Set(context.Background(), secrets.Binding{
		Source: found.Source, Package: found.Package, Server: found.Declared,
		Origin: found.Definition.Origin(), Variable: variable,
	}, value, "")
	if err != nil {
		l.t.Fatal(err)
	}
}

// logged returns the lines of the servers that start with the words.
func (l *lab) logged(prefix string) []string {
	l.t.Helper()
	var result []string
	for line := range strings.Lines(testrepo.Read(l.t, filepath.Join(l.folder, "log"))) {
		if line = strings.TrimSuffix(line, "\n"); strings.HasPrefix(line, prefix) {
			result = append(result, line)
		}
	}
	return result
}

// pids are the processes of a server, or of each one without a name.
func (l *lab) pids(name string) []int {
	l.t.Helper()
	var result []int
	for _, line := range l.logged("start " + name) {
		fields := strings.Fields(line)
		pid, err := strconv.Atoi(fields[len(fields)-1])
		if err != nil {
			l.t.Fatal(err)
		}
		result = append(result, pid)
	}
	return result
}

func (l *lab) signal(name string) {
	l.t.Helper()
	testrepo.Write(l.t, l.folder, map[string]string{name: "x"})
}

func (l *lab) waitLogged(prefix string, count int) {
	l.t.Helper()
	waitFor(l.t, fmt.Sprintf("%d lines %q in the log", count, prefix), func() bool { return len(l.logged(prefix)) >= count })
}

// names are the tools of Beech.
func (c *toolClient) names() []string {
	c.t.Helper()
	list, err := c.session.ListTools(context.Background(), nil)
	if err != nil {
		c.t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func (c *toolClient) invoke(name string, arguments any) *mcp.CallToolResult {
	c.t.Helper()
	return c.with(nil, name, arguments)
}

func said(result *mcp.CallToolResult) string { return textOf(result.Content) }

// use calls a tool of a server through one tool of Beech, and expects a result with the parts.
func (c *toolClient) use(beech, tool string, parts ...string) string {
	c.t.Helper()
	result := c.invoke(beech, map[string]any{"tool": tool})
	if result.IsError {
		c.t.Fatalf("%s %s: %s", beech, tool, said(result))
	}
	contains(c.t, said(result), parts...)
	return said(result)
}

// refuse expects an error with the parts.
func (c *toolClient) refuse(beech, tool string, parts ...string) string {
	c.t.Helper()
	result := c.invoke(beech, map[string]any{"tool": tool})
	if !result.IsError {
		c.t.Fatalf("%s %s ran: %s", beech, tool, said(result))
	}
	contains(c.t, said(result), parts...)
	return said(result)
}

func contains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("no %q in: %s", part, text)
		}
	}
}

func (c *toolClient) load(arguments map[string]any) *mcp.CallToolResult {
	c.t.Helper()
	return c.invoke("load", arguments)
}

func (c *toolClient) find(arguments map[string]any) searchOutput {
	c.t.Helper()
	result := c.invoke("search", arguments)
	if result.IsError {
		c.t.Fatalf("search: %s", said(result))
	}
	data, err := json.Marshal(result.StructuredContent)
	if err != nil {
		c.t.Fatal(err)
	}
	var out searchOutput
	if err := json.Unmarshal(data, &out); err != nil {
		c.t.Fatal(err)
	}
	return out
}

// later calls a tool in the background.
func (c *toolClient) later(ctx context.Context, beech, tool string) <-chan string {
	done := make(chan string, 1)
	go func() {
		result, err := c.session.CallTool(ctx, &mcp.CallToolParams{Name: beech, Arguments: map[string]any{"tool": tool}})
		switch {
		case err != nil:
			done <- "protocol error: " + err.Error()
		case result.IsError:
			done <- "error: " + said(result)
		default:
			done <- said(result)
		}
	}()
	return done
}

func await(t *testing.T, from <-chan string) string {
	t.Helper()
	select {
	case got := <-from:
		return got
	case <-time.After(20 * time.Second):
		t.Fatal("the call did not end")
		return ""
	}
}

// web is a server on loopback that knows the sessions that it has seen.
type web struct {
	*httptest.Server
	lock      sync.Mutex
	sessions  []string
	forgotten map[string]bool
}

// newWeb serves the garden with sessions, which a server of the newest protocol does not have.
func newWeb(t *testing.T, folder string, before func(http.ResponseWriter, *http.Request, string) bool) *web {
	t.Helper()
	w := &web{forgotten: map[string]bool{}}
	garden := gardenServer(folder, "web", "")
	served := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return garden }, nil)
	w.Server = httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var message struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		_ = json.Unmarshal(body, &message) // reason: a request without a message has none
		if message.Method == "server/discover" {
			out.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(out).Encode(map[string]any{ // reason: the client sees a broken answer
				"jsonrpc": "2.0", "id": message.ID, "error": map[string]any{"code": -32601, "message": "no discover"},
			})
			return
		}
		id := r.Header.Get("Mcp-Session-Id")
		w.lock.Lock()
		if id != "" && !slices.Contains(w.sessions, id) {
			w.sessions = append(w.sessions, id)
		}
		forgotten := w.forgotten[id]
		w.lock.Unlock()
		switch {
		case forgotten:
			http.Error(out, "session not found", http.StatusNotFound)
		case before == nil || !before(out, r, string(body)):
			served.ServeHTTP(out, r)
		}
	}))
	t.Cleanup(func() {
		w.CloseClientConnections()
		w.Close()
	})
	return w
}

// forget makes the server answer each session that it has seen with 404.
func (w *web) forget() {
	w.lock.Lock()
	defer w.lock.Unlock()
	for _, id := range w.sessions {
		w.forgotten[id] = true
	}
}

func (w *web) seen() int {
	w.lock.Lock()
	defer w.lock.Unlock()
	return len(w.sessions)
}
