package upstream

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/launch"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// planted is a stored value that no error, no saved list and no other file may have.
const planted = "compost-heap-value"

type declarations = map[string]any

// shed installs a package "beds" with the servers and some files, and returns the view of its project.
func shed(t *testing.T, servers declarations, files map[string]string) catalog.View {
	t.Helper()
	beech := testrepo.Isolate(t)
	data, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]string{
		".claude-plugin/marketplace.json": `{"name":"shed","plugins":[{"name":"beds","source":"./beds"}]}`,
		"beds/.mcp.json":                  string(data),
		"beds/skills/s/SKILL.md":          "Beds.\n",
	}
	maps.Copy(all, files)
	dir := t.TempDir()
	testrepo.Write(t, dir, all)
	for name, content := range files {
		if strings.HasPrefix(content, "#!") {
			if err := os.Chmod(filepath.Join(dir, name), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	testrepo.Commit(t, dir)
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	found, err := home.Prepare(context.Background(), dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(home.Activate(context.Background(), found), found.Close()); err != nil {
		t.Fatal(err)
	}
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"secret_store":"file",` +
		`"rules":[{"name":"r","global":true,"packages":["beds@shed"]}]}`})
	return catalog.Resolve(catalog.Caller{Dir: testrepo.Dir(t), Role: scope.DefaultRole})
}

func named(t *testing.T, view catalog.View, name string) catalog.Server {
	t.Helper()
	server, err := view.Server(name, true)
	if err != nil {
		t.Fatal(err)
	}
	return server
}

// program is the declaration of the test binary as a stdio server.
func program(t *testing.T, more map[string]any, args ...string) map[string]any {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// A program with the race detector sleeps one second before it ends.
	env := map[string]any{"GORACE": "atexit_sleep_ms=0"}
	result := map[string]any{"command": self, "args": append([]string{marker}, args...), "env": env}
	for key, value := range more {
		if key == "env" {
			maps.Copy(env, value.(map[string]any))
		} else {
			result[key] = value
		}
	}
	return result
}

// keep stores a value for one server of beds.
func keep(t *testing.T, view catalog.View, name, variable, value, expires string) {
	t.Helper()
	server := named(t, view, name)
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	err = secrets.Open(home, "file").Set(context.Background(), secrets.Binding{
		Source: server.Source, Package: server.Package, Server: server.Declared,
		Origin: server.Definition.Origin(), Variable: variable,
	}, value, expires)
	if err != nil {
		t.Fatal(err)
	}
}

// short shortens the waits of Stop.
func short(t *testing.T) {
	t.Helper()
	grace := launch.StopGrace
	launch.StopGrace = 100 * time.Millisecond
	t.Cleanup(func() { launch.StopGrace = grace })
}

func connect(t *testing.T, view catalog.View, name string) *Session {
	t.Helper()
	session, err := Connect(context.Background(), view, named(t, view, name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	return session
}

// failure connects, expects an error of the kind with each part, and without the planted value.
func failure(t *testing.T, view catalog.View, name string, kind Kind, parts ...string) *Error {
	t.Helper()
	session, err := Connect(context.Background(), view, named(t, view, name))
	if err == nil {
		t.Errorf("%s: connected", name)
		if err := session.Close(); err != nil {
			t.Error(err)
		}
		return &Error{}
	}
	return checked(t, err, kind, parts...)
}

func checked(t *testing.T, err error, kind Kind, parts ...string) *Error {
	t.Helper()
	var failed *Error
	if !errors.As(err, &failed) {
		t.Errorf("not an error of this package: %v", err)
		return &Error{}
	}
	if failed.Kind != kind {
		t.Errorf("the kind is %q and not %q: %v", failed.Kind, kind, err)
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("no %q in: %v", part, err)
		}
	}
	for _, shown := range []string{err.Error(), failed.Stderr} {
		if strings.Contains(shown, planted) {
			t.Errorf("a stored value is shown: %s", shown)
		}
	}
	return failed
}

// onlyInCredentials walks the Beech home and the home folder.
func onlyInCredentials(t *testing.T) {
	t.Helper()
	err := filepath.WalkDir(os.Getenv("HOME"), func(name string, found fs.DirEntry, err error) error {
		if err != nil || !found.Type().IsRegular() || found.Name() == "credentials.json" {
			return err
		}
		data, err := os.ReadFile(name)
		if strings.Contains(string(data), planted) {
			t.Errorf("a stored value is in %s", name)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func splitLines(text string) []string { return strings.Fields(text) }

// gone reports that no process of the numbers runs. A child of a server is not a child of Beech, so the system clears it
// away, a moment after its end.
func gone(t *testing.T, numbers []int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for _, pid := range numbers {
		err := syscall.Kill(pid, 0)
		for ; err == nil && time.Now().Before(deadline); err = syscall.Kill(pid, 0) {
			time.Sleep(time.Millisecond)
		}
		if !errors.Is(err, syscall.ESRCH) {
			t.Errorf("the process %d still runs: %v", pid, err)
		}
	}
}

func invoke(ctx context.Context, session *Session, tool string, arguments any) (*mcp.CallToolResult, error) {
	result, _, err := session.Start(Request{Tool: tool, Arguments: arguments}, nil).Next(ctx)
	return result, err
}

func call(t *testing.T, session *Session, tool string) string {
	t.Helper()
	result, err := invoke(context.Background(), session, tool, map[string]any{})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	content, ok := result.Content[0].(*mcp.TextContent)
	if !ok || result.IsError {
		t.Fatalf("%s: %+v", tool, result)
	}
	return content.Text
}

func reported(t *testing.T, session *Session) report {
	t.Helper()
	var result report
	if err := json.Unmarshal([]byte(call(t, session, "report")), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func environment(entries []string) map[string]string {
	result := map[string]string{}
	for _, entry := range entries {
		name, value, _ := strings.Cut(entry, "=")
		// macOS adds its own in each process.
		if !strings.HasPrefix(name, "__CF") {
			result[name] = value
		}
	}
	return result
}

func TestStdioEnvironment(t *testing.T) {
	view := shed(t, declarations{
		"almanac": program(t, map[string]any{"env": map[string]any{
			"DECLARED": "yes", "COMPOSED": "with-${GARDEN_KEY}", "GARDEN_KEY": "of-${GARDEN_KEY}",
			"PLUGIN_ROOT": "/elsewhere", "PLUGIN_DATA": "/elsewhere", "CLAUDE_PROJECT_DIR": "/elsewhere",
			"CLAUDE_PLUGIN_ROOT": "/elsewhere", "CLAUDE_PLUGIN_DATA": "/elsewhere", "CLAUDE_CONFIG_DIR": "/elsewhere",
		}}, "serve"),
		"path": program(t, map[string]any{"env": map[string]any{"PATH": "/replaced"}}, "serve"),
	}, nil)
	keep(t, view, "almanac", "GARDEN_KEY", planted, "")
	keep(t, view, "almanac", "UNDECLARED", "seven", "")
	listed := []string{"HOME", "USER", "LOGNAME", "SHELL", "LANG", "TERM", "TZ", "TMPDIR", "SSH_AUTH_SOCK", "LC_OWN"}
	for _, name := range listed {
		if name != "HOME" {
			t.Setenv(name, "client")
		}
	}
	t.Setenv("CLIENT_TOKEN", "of-the-client")
	t.Setenv("GIT_DIR", "/elsewhere")

	server := named(t, view, "almanac")
	session := connect(t, view, "almanac")
	found := reported(t, session)
	env := environment(found.Env)
	want := append([]string{
		"PATH", "CLAUDE_PLUGIN_ROOT", "CLAUDE_PLUGIN_DATA", "CLAUDE_PROJECT_DIR", "CLAUDE_CONFIG_DIR",
		"PLUGIN_ROOT", "PLUGIN_DATA", "GORACE", "DECLARED", "COMPOSED", "GARDEN_KEY", "UNDECLARED",
	}, listed...)
	for name := range env {
		if strings.HasPrefix(name, "LC_") && name != "LC_OWN" {
			want = append(want, name)
		}
	}
	slices.Sort(want)
	if got := slices.Sorted(maps.Keys(env)); !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	for name, value := range map[string]string{
		"DECLARED": "yes", "COMPOSED": "with-" + planted, "GARDEN_KEY": "of-" + planted, "UNDECLARED": "seven",
		"PLUGIN_ROOT": server.Folders.Root, "CLAUDE_PLUGIN_ROOT": server.Folders.Root,
		"PLUGIN_DATA": server.Folders.Data, "CLAUDE_PROJECT_DIR": view.Directory,
	} {
		if env[name] != value {
			t.Errorf("%s is %q and not %q", name, env[name], value)
		}
	}
	if session.Name != "garden" || session.Version != "1.2" {
		t.Errorf("%q %q", session.Name, session.Version)
	}
	if stderr := session.Stderr(); !strings.Contains(stderr, "the key is of-[redacted]") {
		t.Errorf("standard error: %q", stderr)
	}
	if got := environment(reported(t, connect(t, view, "path")).Env)["PATH"]; got != "/replaced" {
		t.Errorf("PATH: %q", got)
	}
	onlyInCredentials(t)
}

func TestStdioPrograms(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	view := shed(t, declarations{
		"local":   map[string]any{"command": "./tool.sh", "cwd": "sub"},
		"own":     map[string]any{"command": "./tool.sh"},
		"script":  map[string]any{"command": "sh", "args": []string{"${CLAUDE_PLUGIN_ROOT}/tool.sh"}},
		"near":    map[string]any{"command": "sh", "args": []string{"./tool.sh"}},
		"inline":  map[string]any{"command": "sh", "args": []string{"-c", "exec sh \"$PLUGIN_ROOT/tool.sh\""}},
		"foreign": program(t, nil, "serve"),
		"asks":    program(t, map[string]any{"cwd": "${CLAUDE_PROJECT_DIR}"}, "serve"),
		"planted": map[string]any{"command": "projectonly"},
		"path":    map[string]any{"command": "projectonly", "env": map[string]any{"PATH": "${CLAUDE_PROJECT_DIR}"}},
		"absent":  map[string]any{"command": "./absent-${GARDEN_KEY}"},
	}, map[string]string{
		"beds/tool.sh":  "#!/bin/sh\nGORACE=atexit_sleep_ms=0 exec '" + self + "' " + marker + " serve\n",
		"beds/sub/file": "",
	})
	testrepo.Write(t, view.Directory, map[string]string{
		"projectonly": "#!/bin/sh\n: > ran\n", "bin/projectonly": "#!/bin/sh\n: > ran\n",
		// A relative path of a declaration names the file of the package, and not this one.
		"tool.sh": "#!/bin/sh\n: > ran\n",
	})
	for _, name := range []string{"projectonly", "bin/projectonly"} {
		if err := os.Chmod(filepath.Join(view.Directory, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	sep := string(os.PathListSeparator)
	t.Setenv("PATH", view.Directory+sep+filepath.Join(view.Directory, "bin")+sep+os.Getenv("PATH"))

	found := reported(t, connect(t, view, "local"))
	want, err := filepath.EvalSymlinks(filepath.Join(named(t, view, "local").Folders.Root, "sub"))
	if err != nil || found.Cwd != want {
		t.Errorf("the working folder is %q and not %q: %v", found.Cwd, want, err)
	}
	data, err := filepath.EvalSymlinks(named(t, view, "own").Folders.Data)
	if err != nil {
		t.Fatal(err)
	}
	// Only a program of the package starts in the project without asking, because an agent can put files there that
	// a program such as npx runs.
	for name, want := range map[string]string{
		"own": view.Directory, "script": view.Directory, "near": view.Directory, "inline": data, "foreign": data, "asks": view.Directory,
	} {
		if got := reported(t, connect(t, view, name)).Cwd; got != want {
			t.Errorf("%s: the working folder is %q and not %q", name, got, want)
		}
	}
	_ = failure(t, view, "planted", NotReachable, `"projectonly"`, "not on PATH")
	_ = failure(t, view, "path", NotReachable, "not on PATH")
	if ran := testrepo.Read(t, filepath.Join(view.Directory, "ran")); ran != "" {
		t.Error("a program of the project was started")
	}
	if _, err := os.Stat(filepath.Join(view.Directory, "ran")); err == nil {
		t.Error("a program of the project was started")
	}
	keep(t, view, "absent", "GARDEN_KEY", planted, "")
	got := failure(t, view, "absent", NotReachable, `"./absent-${GARDEN_KEY}"`, "no such file")
	if strings.Contains(got.Error(), named(t, view, "absent").Folders.Root) {
		t.Errorf("the filled-in program is shown: %v", got)
	}
}

func TestStdioFailures(t *testing.T) {
	short(t)
	numbers := filepath.Join(t.TempDir(), "pids")
	limited := map[string]any{"startup_timeout_sec": 0.5, "env": map[string]any{"KEY": "${GARDEN_KEY}"}}
	view := shed(t, declarations{
		"exit":     program(t, limited, "exit", numbers),
		"garbage":  program(t, limited, "garbage", numbers),
		"silent":   program(t, limited, "silent", numbers),
		"stubborn": program(t, limited, "stubborn", numbers),
	}, nil)
	for name := range map[string]bool{"exit": true, "garbage": true, "silent": true, "stubborn": true} {
		keep(t, view, name, "GARDEN_KEY", planted, "")
	}
	for _, test := range []struct {
		name  string
		kind  Kind
		parts string
	}{
		{"exit", Ended, "ended"},
		{"garbage", Ended, "not MCP"},
		{"silent", NotReachable, "did not answer in 0.5 seconds"},
		{"stubborn", NotReachable, "did not answer in 0.5 seconds"},
	} {
		got := failure(t, view, test.name, test.kind, test.parts, "beech server check "+test.name)
		if !strings.Contains(got.Stderr, "the key is") {
			t.Errorf("%s: standard error: %q", test.name, got.Stderr)
		}
	}
	started := pids(t, numbers)
	if len(started) != 4 {
		t.Fatalf("started: %v", started)
	}
	gone(t, started)
	onlyInCredentials(t)
}

func TestStdioLeavesNoProcess(t *testing.T) {
	short(t)
	numbers := filepath.Join(t.TempDir(), "pids")
	view := shed(t, declarations{"child": program(t, nil, "child", numbers), "other": program(t, nil, "serve", numbers)}, nil)
	first, second := connect(t, view, "child"), connect(t, view, "other")
	if reported(t, first).PID == reported(t, second).PID {
		t.Error("two servers are one process")
	}
	for _, session := range []*Session{first, second, first} {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	}
	started := pids(t, numbers)
	if len(started) != 3 {
		t.Fatalf("started: %v", started)
	}
	gone(t, started)
}

func TestCall(t *testing.T) {
	view := shed(t, declarations{
		"almanac": program(t, map[string]any{"tool_timeout_sec": 0.3, "env": map[string]any{"GARDEN_KEY": "${GARDEN_KEY}"}},
			"serve"),
	}, nil)
	keep(t, view, "almanac", "GARDEN_KEY", planted, "")
	session := connect(t, view, "almanac")
	_, err := invoke(context.Background(), session, "boom", nil)
	_ = checked(t, err, Failed, "bad key [redacted]")
	_, err = invoke(context.Background(), session, "slow", nil)
	_ = checked(t, err, NotReachable, "did not answer in 0.3 seconds")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := invoke(ctx, session, "dig", nil); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	if got := call(t, session, "dig"); got != "dug" {
		t.Error(got)
	}
	_, err = invoke(context.Background(), session, "die", nil)
	_ = checked(t, err, Ended, "beech server check almanac")
}

func TestCallCompletesWhileHistoryLockIsHeld(t *testing.T) {
	view := shed(t, declarations{"almanac": program(t, nil, "serve")}, nil)
	session := connect(t, view, "almanac")
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := home.SetRecording(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	unlock, err := store.Flock(context.Background(), filepath.Join(home.Dir(), "activity", "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := unlock(); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 750*time.Millisecond)
	defer cancel()
	result, err := invoke(ctx, session, "dig", nil)
	if err != nil || len(result.Content) != 1 || result.Content[0].(*mcp.TextContent).Text != "dug" {
		t.Fatalf("history lock delayed an already connected tool: %+v %v", result, err)
	}
}

func TestToolsAndFilter(t *testing.T) {
	view := shed(t, declarations{
		"all": program(t, map[string]any{"env": map[string]any{"GARDEN_KEY": "${GARDEN_KEY}"}}, "serve"),
		"some": program(t, map[string]any{
			"enabled_tools": []string{"report", "dig"}, "disabled_tools": []string{"dig", "die"},
		}, "serve"),
		"none": program(t, map[string]any{"enabled_tools": []string{}}, "serve"),
	}, nil)
	keep(t, view, "all", "GARDEN_KEY", planted, "")
	names := func(session *Session) []string {
		var result []string
		for _, tool := range session.Tools() {
			result = append(result, tool.Name)
		}
		return result
	}
	all := connect(t, view, "all")
	// The server gives one tool in each page.
	if got := names(all); !slices.Equal(got, []string{"boom", "die", "dig", "report", "slow"}) {
		t.Errorf("%v", got)
	}
	if got := all.Tools()[2].Description; got != "Uses the key [redacted]" {
		t.Errorf("description: %q", got)
	}
	some := connect(t, view, "some")
	if got := names(some); !slices.Equal(got, []string{"report"}) {
		t.Errorf("%v", got)
	}
	reported(t, some)
	for _, tool := range []string{"dig", "die", "slow"} {
		_, err := invoke(context.Background(), some, tool, nil)
		_ = checked(t, err, Filtered, tool)
	}
	if got := names(connect(t, view, "none")); got != nil {
		t.Errorf("%v", got)
	}

	list, found, err := Saved(view.Home, named(t, view, "all"))
	if err != nil || !found || len(list.Tools) != 5 || list.Server != "beds@shed/server/all" || list.Time.IsZero() {
		t.Fatalf("%v %v %+v", err, found, list)
	}
	if list.Tools[3].InputSchema == nil || !list.Tools[3].Annotations.ReadOnlyHint {
		t.Errorf("%+v", list.Tools[3])
	}
	changed := named(t, view, "all")
	changed.Digest = "other"
	if _, found, err := Saved(view.Home, changed); err != nil || found {
		t.Errorf("a list of another declaration: %v %v", found, err)
	}
	onlyInCredentials(t)

	// A list that cannot be written is no error for the session.
	if err := os.RemoveAll(filepath.Join(view.Home, toolsFolder)); err != nil {
		t.Fatal(err)
	}
	testrepo.Write(t, view.Home, map[string]string{toolsFolder: ""})
	if warnings := connect(t, view, "none").Warnings; len(warnings) != 1 || !strings.Contains(warnings[0], "not saved") {
		t.Errorf("%v", warnings)
	}
}

func TestRefusedBeforeAStart(t *testing.T) {
	view := shed(t, declarations{
		"almanac": map[string]any{"command": "absent", "args": []string{"${GARDEN_KEY}", "${HOME}"}},
		"odd one": map[string]any{"command": "absent"},
	}, nil)
	_ = failure(t, view, "almanac", CredentialMissing, "GARDEN_KEY, HOME",
		"beech secret set 'beds@shed:almanac' GARDEN_KEY", "Beech does not fill HOME")
	_ = failure(t, view, "odd_one", Failed, "broken")
	keep(t, view, "almanac", "GARDEN_KEY", planted, "")
	testrepo.Write(t, view.Home, map[string]string{"credentials.json": `{"version":1,"values":[{}]}`})
	_ = failure(t, view, "almanac", CredentialMissing, "cannot be read")
}

func TestMarks(t *testing.T) {
	tool := func(name string, readOnly bool) *mcp.Tool {
		return &mcp.Tool{Name: name, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly}}
	}
	tools := []*mcp.Tool{tool("b", true), tool("a", true), tool("c", false), {Name: "d"}, tool("e", true), tool("", true)}
	counted, waiting, lost := Marks(tools, []string{"e", "c", "gone"})
	if !slices.Equal(counted, []string{"e"}) || !slices.Equal(waiting, []string{"a", "b"}) ||
		!slices.Equal(lost, []string{"c", "gone"}) {
		t.Errorf("%v %v %v", counted, waiting, lost)
	}
}
