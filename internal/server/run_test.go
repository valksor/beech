package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/launch"
	"github.com/valksor/beech/internal/testrepo"
)

const mark = "#!/bin/sh\n: > \"$1\"\necho ran\n"

// shedFiles are a marketplace with programs. A file that starts with "#!" is executable.
var shedFiles = map[string]string{
	".claude-plugin/marketplace.json": `{"name":"shed","plugins":[{"name":"beds","source":"./beds"},` +
		`{"name":"hoses","source":"./hoses"},{"name":"other","source":"./other"},{"name":"quiet","source":"./quiet"}]}`,
	"beds/.claude-plugin/plugin.json": `{"name":"beds","dependencies":["hoses"]}`,
	"beds/skills/s/SKILL.md":          "Beds.\n",
	"beds/bin/hello":                  "#!/bin/sh\necho hello from beds \"$@\"\n",
	"beds/bin/both":                   "#!/bin/sh\necho beds\n",
	"beds/scripts/mark.sh":            mark,
	"beds/scripts/plain.sh":           ": > \"$1\"\necho plain\n",
	"beds/scripts/io.sh":              "#!/bin/sh\ncat\necho problem >&2\nexit \"$1\"\n",
	"beds/scripts/big.sh":             "#!/bin/sh\nhead -c \"$1\" /dev/zero | tr '\\0' a\nhead -c \"$2\" /dev/zero | tr '\\0' b >&2\n",
	"beds/scripts/bytes.sh":           "#!/bin/sh\nprintf 'a\\377b'\n",
	"beds/scripts/killed.sh":          "#!/bin/sh\necho before\nkill -KILL $$\n",
	"beds/scripts/broken.sh":          "#!/nowhere/sh\n",
	"beds/scripts/bun.ts":             "#!/usr/bin/env bun\n",
	"beds/scripts/where.sh":           "#!/bin/sh\npwd -P\nprintf '%s\\n' \"$CLAUDE_PROJECT_DIR\"\n",
	// <folder> <name> [ignore]: it has a child, and can ignore SIGTERM with it.
	"beds/scripts/hold.sh": "#!/bin/sh\n[ \"$3\" = ignore ] && trap '' TERM\nsleep 30 &\necho started\n" +
		"echo \"$$ $!\" > \"$1/new-$2\" && mv \"$1/new-$2\" \"$1/pid-$2\"\nwait\n",
	"beds/scripts/term.sh": "#!/bin/sh\ntrap 'sleep 0.1; : > \"$1/cleaned\"; exit 0' TERM\nsleep 30 &\n" +
		"echo \"$$ $!\" > \"$1/new-$2\" && mv \"$1/new-$2\" \"$1/pid-$2\"\nwait\n",
	// <folder> <name> <file to wait for>
	"beds/scripts/gate.sh": "#!/bin/sh\necho $$ > \"$1/new-$2\" && mv \"$1/new-$2\" \"$1/pid-$2\"\ni=0\n" +
		"while [ ! -e \"$1/$3\" ]; do i=$((i+1)); [ $i -gt 1000 ] && exit 1; sleep 0.01; done\necho \"$2 done\"\n",
	"beds/scripts/leave.sh": "#!/bin/sh\nsleep 30 &\necho $! > \"$1/pid-$2\"\necho left\n",
	// With job control, the child gets its own process group.
	"beds/scripts/detach.sh":  "#!/bin/bash\nset -m\nsleep 30 &\necho $! > \"$1/pid-$2\"\necho left\n",
	"hoses/skills/s/SKILL.md": "Hoses.\n",
	"hoses/bin/drip":          "#!/bin/sh\necho drip\n",
	"hoses/bin/both":          "#!/bin/sh\necho hoses\n",
	"hoses/scripts/pipe.sh":   mark,
	"other/skills/s/SKILL.md": "Other.\n",
	"other/bin/stray":         mark,
	"other/scripts/mark.sh":   mark,
	"quiet/commands/q.md":     "---\ndisable-model-invocation: true\n---\nQ.\n",
	"quiet/bin/hush":          "#!/bin/sh\necho hush\n",
}

func installPrograms(t *testing.T, files map[string]string) {
	t.Helper()
	repo := t.TempDir()
	testrepo.Write(t, repo, files)
	for name, content := range files {
		if strings.HasPrefix(content, "#!") {
			if err := os.Chmod(filepath.Join(repo, name), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	testrepo.Commit(t, repo)
	install(t, repo)
}

func shedConfig(t *testing.T, beech, dir, roles string) {
	t.Helper()
	testrepo.Write(t, beech, map[string]string{"config.json": fmt.Sprintf(`{"version":1,"rules":[{"name":"shed",`+
		`"directory":%q,"packages":["beds@shed","other@shed","quiet@shed"]}],"roles":{%s}}`, dir, roles)})
}

const shedRoles = `"reader":{"all":true},"limited":{"packages":["beds@shed","hoses@shed"],"write":true}`

// shed installs the programs and returns a caller that has the tool, in the directory of the rule.
func shed(t *testing.T) (beech string, caller catalog.Caller) {
	t.Helper()
	beech = testrepo.Isolate(t)
	installPrograms(t, shedFiles)
	dir := testrepo.Dir(t)
	shedConfig(t, beech, dir, shedRoles)
	return beech, catalog.Caller{Dir: dir, Role: "default", RunTool: true}
}

func packageRoot(t *testing.T, caller catalog.Caller, name string) string {
	t.Helper()
	found, err := catalog.Resolve(caller).Package(name)
	if err != nil {
		t.Fatal(err)
	}
	return found.Root
}

// toolClient is the client of the SDK, connected to a server.
type toolClient struct {
	t       *testing.T
	session *mcp.ClientSession
	input   io.Closer     // the end of the client's side of the server's input
	stop    func()        // ends the context of the server
	done    chan struct{} // closed when the server has returned
}

func connect(t *testing.T, caller catalog.Caller) *toolClient {
	t.Helper()
	return connectAs(t, caller, nil, "")
}

// connectAs connects a client with the options, and with a version of MCP if one is given.
func connectAs(t *testing.T, caller catalog.Caller, options *mcp.ClientOptions, version string) *toolClient {
	t.Helper()
	return connectNamed(t, caller, options, version, "t")
}

// connectNamed is connectAs with the name that the client gives in the handshake.
func connectNamed(
	t *testing.T, caller catalog.Caller, options *mcp.ClientOptions, version, name string,
) *toolClient {
	t.Helper()
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	ctx, stop := context.WithCancel(context.Background())
	c := &toolClient{t: t, input: inWrite, stop: stop, done: make(chan struct{})}
	go func() {
		defer close(c.done)
		if err := Run(ctx, caller, inRead, outWrite); err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("server ended with an error: %v", err)
		}
		_ = outWrite.Close() // reason: a pipe never fails to close
	}()
	client := mcp.NewClient(&mcp.Implementation{Name: name, Version: "0"}, options)
	session, err := client.Connect(context.Background(), &mcp.IOTransport{Reader: outRead, Writer: inWrite},
		&mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		t.Fatal(err)
	}
	c.session = session
	t.Cleanup(func() {
		stop()
		<-c.done
		_ = session.Close() // reason: the server is gone already
	})
	return c
}

func (c *toolClient) tool() *mcp.Tool {
	c.t.Helper()
	list, err := c.session.ListTools(context.Background(), nil)
	if err != nil {
		c.t.Fatal(err)
	}
	for _, tool := range list.Tools {
		if tool.Name == "run" {
			return tool
		}
	}
	return nil
}

// ran is the answer of one call. started is false when the call was refused.
type ran struct {
	failed, started bool
	text            string
	out             runOutput
}

// answer calls the tool. It is safe in a second goroutine, because it never ends the test.
func (c *toolClient) answer(ctx context.Context, arguments map[string]any) (ran, error) {
	result, err := c.session.CallTool(ctx, &mcp.CallToolParams{Name: "run", Arguments: arguments})
	if err != nil {
		return ran{}, err
	}
	got := ran{failed: result.IsError, started: result.StructuredContent != nil}
	for _, content := range result.Content {
		if block, ok := content.(*mcp.TextContent); ok {
			got.text += block.Text + "\n"
		}
	}
	if got.started {
		data, err := json.Marshal(result.StructuredContent)
		if err != nil {
			return ran{}, err
		}
		if err := json.Unmarshal(data, &got.out); err != nil {
			return ran{}, err
		}
	}
	return got, nil
}

func (c *toolClient) call(arguments map[string]any) ran {
	c.t.Helper()
	got, err := c.answer(context.Background(), arguments)
	if err != nil {
		c.t.Fatal(err)
	}
	return got
}

func (c *toolClient) run(name string, command ...string) ran {
	c.t.Helper()
	return c.call(map[string]any{"package": name, "command": command})
}

type reply struct {
	ran
	err error
}

// begin calls the tool in the background.
func (c *toolClient) begin(ctx context.Context, arguments map[string]any) <-chan reply {
	result := make(chan reply, 1)
	go func() {
		got, err := c.answer(ctx, arguments)
		result <- reply{got, err}
	}()
	return result
}

func receive(t *testing.T, from <-chan reply) reply {
	t.Helper()
	select {
	case got := <-from:
		return got
	case <-time.After(20 * time.Second):
		t.Fatal("the call did not end")
		return reply{}
	}
}

func waitFor(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("still waiting for %s", what)
		}
	}
}

func exists(file string) bool {
	_, err := os.Lstat(file)
	return !errors.Is(err, fs.ErrNotExist)
}

func alive(pid int) bool { return !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }

func pidsIn(t *testing.T, file string) []int {
	t.Helper()
	var pids []int
	for _, word := range strings.Fields(testrepo.Read(t, file)) {
		pid, err := strconv.Atoi(word)
		if err != nil || pid <= 1 {
			t.Fatalf("%s: %q is no process ID", file, word)
		}
		pids = append(pids, pid)
	}
	return pids
}

// signalFolder is where test programs write. What is left of them ends with the test, also when it fails.
// Call it after connect, so that it runs before the server is stopped.
func signalFolder(t *testing.T) string {
	t.Helper()
	dir := testrepo.Dir(t)
	t.Cleanup(func() {
		files, err := filepath.Glob(filepath.Join(dir, "pid-*"))
		if err != nil {
			t.Error(err)
		}
		for _, file := range files {
			for _, pid := range pidsIn(t, file) {
				_ = syscall.Kill(pid, syscall.SIGKILL) // reason: it has mostly ended
			}
		}
	})
	return dir
}

// started waits until the program says that it runs, and returns its processes.
func started(t *testing.T, folder, name string) []int {
	t.Helper()
	file := filepath.Join(folder, "pid-"+name)
	waitFor(t, "the program "+name, func() bool { return len(testrepo.Read(t, file)) > 0 })
	return pidsIn(t, file)
}

func gone(t *testing.T, pids []int) {
	t.Helper()
	waitFor(t, fmt.Sprintf("the processes %v to end", pids), func() bool { return !slices.ContainsFunc(pids, alive) })
}

func graces(t *testing.T, stop, end time.Duration) {
	t.Helper()
	oldStop, oldEnd := launch.StopGrace, launch.EndGrace
	launch.StopGrace, launch.EndGrace = stop, end
	// Registered before the server, so it runs after the server ended.
	t.Cleanup(func() { launch.StopGrace, launch.EndGrace = oldStop, oldEnd })
}

func TestRunToolIsListed(t *testing.T) {
	_, caller := shed(t)
	for name, test := range map[string]struct {
		role   string
		option bool
		want   bool
	}{
		"with the option and write": {"default", true, true},
		"without the option":        {"default", false, false},
		"without write":             {"reader", true, false},
		"an unknown role":           {"nobody", true, false},
	} {
		c := connect(t, catalog.Caller{Dir: caller.Dir, Role: test.role, RunTool: test.option})
		tool := c.tool()
		if (tool != nil) != test.want {
			t.Errorf("%s: %+v", name, tool)
		}
		if tool != nil && (tool.Annotations != nil && tool.Annotations.ReadOnlyHint || tool.Meta["anthropic/alwaysLoad"] != nil) {
			t.Errorf("%s: it must not pass as read-only or load always: %+v %v", name, tool.Annotations, tool.Meta)
		}
		if !test.want {
			if _, err := c.answer(context.Background(), map[string]any{"package": "beds", "command": []string{"hello"}}); err == nil {
				t.Errorf("%s: a tool that is not listed answered", name)
			}
		}
	}
}

func TestRunToolFollowsTheRole(t *testing.T) {
	beech, caller := shed(t)
	caller.Role = "helper"
	role := func(write bool) {
		shedConfig(t, beech, caller.Dir, fmt.Sprintf(`"helper":{"all":true,"write":%v}`, write))
	}
	role(true)
	marker := filepath.Join(testrepo.Dir(t), "marker")
	call := func(c *client) response {
		return c.call("tools/call", map[string]any{"name": "run", "arguments": map[string]any{
			"package": "beds", "command": []string{"scripts/mark.sh", marker},
		}})
	}
	listed := func(c *client) bool {
		return slices.ContainsFunc(c.call("tools/list", map[string]any{}).Result.Tools,
			func(tool mcp.Tool) bool { return tool.Name == "run" })
	}

	t.Run("before the list changes", func(t *testing.T) {
		old := watchInterval
		watchInterval = time.Hour
		t.Cleanup(func() { watchInterval = old })
		send := serve(t, caller)
		if !listed(send) {
			t.Fatal("not listed")
		}
		role(false)
		if got := call(send); !got.Result.IsError || !strings.Contains(got.text(), "the role may not run programs") || exists(marker) {
			t.Errorf("without write: %s", got.text())
		}
		role(true)
		if got := call(send); got.Result.IsError || !exists(marker) {
			t.Errorf("with write again: %s", got.text())
		}
		if err := os.Remove(marker); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("the list changes", func(t *testing.T) {
		shortWatch(t)
		send := serve(t, caller)
		listen(t, send)
		if !listed(send) {
			t.Fatal("not listed")
		}
		role(false)
		send.await(toolsChanged)
		if listed(send) {
			t.Error("still listed")
		}
		if got := call(send); got.Error == nil || exists(marker) {
			t.Errorf("a removed tool: %s", got.text())
		}
		send.seen = nil
		role(true)
		send.await(toolsChanged)
		if !listed(send) {
			t.Error("not listed again")
		}
		if got := call(send); got.Result.IsError || !exists(marker) {
			t.Errorf("listed again: %s", got.text())
		}
	})
}

func TestRunToolAllowed(t *testing.T) {
	_, caller := shed(t)
	beds, hoses := packageRoot(t, caller, "beds"), packageRoot(t, caller, "hoses")
	fromBeds, err := filepath.Rel(beds, filepath.Join(hoses, "scripts", "pipe.sh"))
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(caller.Dir, "link")
	if err := os.Symlink(filepath.Join(beds, "bin", "hello"), link); err != nil {
		t.Fatal(err)
	}
	c := connect(t, caller)
	for name, test := range map[string]struct {
		command []string
		want    string
	}{
		"a bin name":                    {[]string{"hello", "a b", "-x"}, "hello from beds a b -x\n"},
		"a bin name of a dependency":    {[]string{"drip"}, "drip\n"},
		"the package before the needed": {[]string{"both"}, "beds\n"},
		"a relative path":               {[]string{"bin/hello"}, "hello from beds\n"},
		"an absolute path":              {[]string{filepath.Join(beds, "bin", "hello")}, "hello from beds\n"},
		"a path into a dependency":      {[]string{fromBeds, "MARK"}, "ran\n"},
		"an absolute dependency path":   {[]string{filepath.Join(hoses, "scripts", "pipe.sh"), "MARK"}, "ran\n"},
		"a link into the package":       {[]string{link}, "hello from beds\n"},
		"sh and a relative script":      {[]string{"sh", "scripts/plain.sh", "MARK"}, "plain\n"},
		"bash and an absolute script":   {[]string{"bash", filepath.Join(beds, "scripts", "plain.sh"), "MARK"}, "plain\n"},
		"sh and a dependency script":    {[]string{"sh", filepath.Join(hoses, "scripts", "pipe.sh"), "MARK"}, "ran\n"},
	} {
		marker := filepath.Join(testrepo.Dir(t), "marker")
		command := slices.Clone(test.command)
		for i := range command {
			if command[i] == "MARK" {
				command[i] = marker
			}
		}
		got := c.run("beds", command...)
		if got.failed || !got.started || got.out.ExitCode != 0 || got.out.Stdout != test.want {
			t.Errorf("%s: %+v", name, got)
		}
		if slices.Contains(test.command, "MARK") && !exists(marker) {
			t.Errorf("%s: it did not run", name)
		}
	}
	// A package with items that only a person may run is run as with beech run.
	for _, name := range []string{"quiet", "quiet@shed"} {
		if got := c.run(name, "hush"); got.failed || got.out.Stdout != "hush\n" {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// writable opens a folder of a snapshot, to put there what an install would refuse or never make.
func writable(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestRunToolRefused(t *testing.T) {
	_, caller := shed(t)
	beds, other := packageRoot(t, caller, "beds"), packageRoot(t, caller, "other")
	testrepo.Write(t, caller.Dir, map[string]string{"own.sh": mark, "bin/hello": mark})
	for _, name := range []string{"own.sh", "bin/hello"} {
		if err := os.Chmod(filepath.Join(caller.Dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A link in the project to a program of the system, and one in the package to a program of the project.
	if err := os.Symlink("/bin/sh", filepath.Join(caller.Dir, "sh-link")); err != nil {
		t.Fatal(err)
	}
	writable(t, filepath.Join(beds, "scripts"))
	if err := os.Symlink(filepath.Join(caller.Dir, "own.sh"), filepath.Join(beds, "scripts", "out.sh")); err != nil {
		t.Fatal(err)
	}
	sibling := beds + "-more"
	writable(t, filepath.Dir(beds))
	testrepo.Write(t, sibling, map[string]string{"x.sh": mark})
	if err := os.Chmod(filepath.Join(sibling, "x.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	fromBeds, err := filepath.Rel(beds, filepath.Join(caller.Dir, "own.sh"))
	if err != nil {
		t.Fatal(err)
	}

	c := connect(t, caller)
	marker := filepath.Join(testrepo.Dir(t), "marker")
	touch := ": > " + marker
	for name, command := range map[string][]string{
		"a program of the system":            {"touch", marker},
		"a path of the system":               {"/usr/bin/touch", marker},
		"a program of the project":           {filepath.Join(caller.Dir, "own.sh"), marker},
		"an inline shell command":            {"sh", "-c", touch},
		"an option before the file":          {"sh", "-e", "scripts/plain.sh", marker},
		"an interpreter with a project file": {"sh", filepath.Join(caller.Dir, "own.sh"), marker},
		"an interpreter by its path":         {"/bin/sh", "scripts/plain.sh", marker},
		"an interpreter with no file":        {"sh"},
		"a .. path that leaves":              {fromBeds, marker},
		"a link in the package that leaves":  {"scripts/out.sh", marker},
		"a link that leaves, as a script":    {"sh", "scripts/out.sh", marker},
		"a link in the project":              {filepath.Join(caller.Dir, "sh-link"), "-c", touch},
		"a package that is not needed":       {filepath.Join(other, "scripts", "mark.sh"), marker},
		"its bin name":                       {"stray", marker},
		"its script for an interpreter":      {"sh", filepath.Join(other, "scripts", "mark.sh"), marker},
		"a sibling folder":                   {filepath.Join(sibling, "x.sh"), marker},
		"a sibling folder as a script":       {"sh", filepath.Join(sibling, "x.sh"), marker},
		"a file that is not executable":      {"scripts/plain.sh", marker},
		"a folder":                           {"scripts/", marker},
		"a folder for an interpreter":        {"sh", "scripts"},
		"the bin folder":                     {".", marker},
		"an empty first word":                {""},
		"an empty command":                   {},
		"a bun script":                       {"scripts/bun.ts"},
	} {
		got := c.run("beds", command...)
		if !got.failed || got.started || exists(marker) {
			t.Errorf("%s: %+v", name, got)
		}
		reason := "is not a program of the package"
		switch name {
		case "an empty first word", "an empty command":
			reason = "the command is empty"
		case "a bun script":
			reason = "bun runs code"
		}
		if !strings.Contains(got.text, reason) {
			t.Errorf("%s: %q", name, got.text)
		}
	}
	// The same programs of the project run when the person starts them, so the refusals come from the gate.
	if got := c.run("other", "stray", marker); got.failed || !exists(marker) {
		t.Errorf("its own package: %+v", got)
	}
}

func TestRunToolIgnoresAPlantedInterpreter(t *testing.T) {
	_, caller := shed(t)
	testrepo.Write(t, caller.Dir, map[string]string{"tools/sh": "#!/bin/sh\necho planted\n"})
	if err := os.Chmod(filepath.Join(caller.Dir, "tools", "sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Join(caller.Dir, "tools")+":"+os.Getenv("PATH"))
	got := connect(t, caller).run("beds", "sh", "scripts/plain.sh", filepath.Join(testrepo.Dir(t), "marker"))
	if got.failed || got.out.Stdout != "plain\n" {
		t.Errorf("%+v", got)
	}
}

func TestRunToolRefusesThePackage(t *testing.T) {
	_, caller := shed(t)
	installPrograms(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"barn","plugins":[{"name":"beds","source":"./beds"}]}`,
		"beds/skills/s/SKILL.md":          "Barn.\n",
		"beds/bin/hello":                  "#!/bin/sh\necho hello from the barn\n",
	})
	testrepo.Write(t, os.Getenv("BEECH_HOME"), map[string]string{"config.json": fmt.Sprintf(`{"version":1,"rules":[`+
		`{"name":"r","directory":%q,"packages":["beds@shed","beds@barn","other@shed"]}],"roles":{%s}}`, caller.Dir, shedRoles)})

	c := connect(t, caller)
	if got := c.run("beds", "hello"); !got.failed || got.started || !strings.Contains(got.text, "beds@barn, beds@shed. Give the full name") {
		t.Errorf("a name that fits two packages: %+v", got)
	}
	if got := c.run("beds@barn", "hello"); got.failed || got.out.Stdout != "hello from the barn\n" {
		t.Errorf("the full name: %+v", got)
	}
	marker := filepath.Join(testrepo.Dir(t), "marker")
	if got := c.run("other", "stray", marker); got.failed {
		t.Errorf("all: %+v", got)
	}

	caller.Role = "limited"
	limited := connect(t, caller)
	hidden := limited.run("other", "stray", marker+"-limited")
	unknown := limited.run("absent", "stray", marker+"-limited")
	if !hidden.failed || hidden.started || exists(marker+"-limited") ||
		strings.ReplaceAll(hidden.text, `"other"`, "X") != strings.ReplaceAll(unknown.text, `"absent"`, "X") ||
		!strings.Contains(unknown.text, `"absent" is not available in`) {
		t.Errorf("hidden %+v, unknown %+v", hidden, unknown)
	}
}

func TestRunToolDirectory(t *testing.T) {
	_, caller := shed(t)
	testrepo.Write(t, caller.Dir, map[string]string{"sub/deep/file": "x"})
	outside := testrepo.Dir(t)
	for name, target := range map[string]string{"out": outside, "in": filepath.Join(caller.Dir, "sub")} {
		if err := os.Symlink(target, filepath.Join(caller.Dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	c := connect(t, caller)
	where := func(directory string) ran {
		return c.call(map[string]any{"package": "beds", "command": []string{"scripts/where.sh"}, "directory": directory})
	}
	sub := filepath.Join(caller.Dir, "sub")
	for directory, want := range map[string]string{
		"": caller.Dir, ".": caller.Dir, "sub": sub, "sub/deep": sub + "/deep", sub: sub, "in": sub, "sub/..": caller.Dir,
	} {
		if got := where(directory); got.failed || got.out.Stdout != want+"\n"+caller.Dir+"\n" {
			t.Errorf("%q: %+v", directory, got)
		}
	}
	for _, directory := range []string{"..", "sub/../..", outside, "out", "sub/deep/file", "missing", filepath.Dir(caller.Dir)} {
		if got := where(directory); !got.failed || got.started {
			t.Errorf("%q must be refused: %+v", directory, got)
		}
	}
}

func TestRunToolResult(t *testing.T) {
	_, caller := shed(t)
	c := connect(t, caller)
	io := func(code, input string) ran {
		return c.call(map[string]any{"package": "beds", "command": []string{"scripts/io.sh", code}, "input": input})
	}
	if got := io("0", "typed\nmore"); got.failed || got.out.ExitCode != 0 || got.out.Stdout != "typed\nmore" ||
		got.out.Stderr != "problem\n" || got.out.DroppedBytes != 0 || len(got.out.Warnings) != 0 {
		t.Errorf("success: %+v", got)
	}
	if got := io("7", ""); !got.failed || !got.started || got.out.ExitCode != 7 || got.out.Stdout != "" ||
		got.out.Stderr != "problem\n" || !strings.Contains(got.text, `"exit_code":7`) {
		t.Errorf("an exit code: %+v", got)
	}
	// More than a pipe holds, for a program that does not read it.
	large := map[string]any{"package": "beds", "command": []string{"hello"}, "input": strings.Repeat("x", 1<<20)}
	if got := c.call(large); got.failed || got.out.Stdout != "hello from beds\n" {
		t.Errorf("input that is not read: %+v", got)
	}

	big := c.run("beds", "scripts/big.sh", "50000", "40961")
	if big.failed || big.out.Stdout != strings.Repeat("a", 40<<10) || big.out.Stderr != strings.Repeat("b", 40<<10) ||
		big.out.DroppedBytes != 50000-40960+1 {
		t.Errorf("large output: %d %d, %d dropped, %v", len(big.out.Stdout), len(big.out.Stderr), big.out.DroppedBytes, big.failed)
	}
	if got := c.run("beds", "scripts/big.sh", "40960", "0"); got.out.DroppedBytes != 0 || len(got.out.Stdout) != 40<<10 {
		t.Errorf("output at the limit: %d, %d dropped", len(got.out.Stdout), got.out.DroppedBytes)
	}
	if got := c.run("beds", "scripts/bytes.sh"); got.failed || got.out.Stdout != "a\uFFFDb" {
		t.Errorf("not UTF-8: %+v", got)
	}

	if got := c.run("beds", "scripts/killed.sh"); !got.failed || got.out.ExitCode != -1 || got.out.Stdout != "before\n" ||
		!strings.Contains(got.text, "a signal ended the program: killed") {
		t.Errorf("a signal: %+v", got)
	}
	if got := c.run("beds", "scripts/broken.sh"); !got.failed || got.out.ExitCode != -1 ||
		!strings.Contains(got.text, "the program did not start") {
		t.Errorf("not started: %+v", got)
	}
	for seconds, want := range map[int]bool{-1: false, 0: false, 1: true, 600: true, 601: false} {
		got := c.call(map[string]any{"package": "beds", "command": []string{"hello"}, "timeout_seconds": seconds})
		if got.failed == want || got.started != want {
			t.Errorf("timeout %d: %+v", seconds, got)
		}
	}
}

// holding are the arguments of a program that runs with a child until something ends it.
func holding(folder, name string, ignore bool) map[string]any {
	command := []string{"scripts/hold.sh", folder, name}
	if ignore {
		command = append(command, "ignore")
	}
	return map[string]any{"package": "beds", "command": command}
}

var termination = map[string]bool{"ends at SIGTERM": false, "ignores SIGTERM": true}

func TestStopAtTheTimeLimit(t *testing.T) {
	_, caller := shed(t)
	graces(t, 100*time.Millisecond, time.Hour)
	c := connect(t, caller)
	folder := signalFolder(t)
	for name, ignore := range termination {
		arguments := holding(folder, strconv.FormatBool(ignore), ignore)
		arguments["timeout_seconds"] = 1
		got := c.call(arguments)
		if !got.failed || got.out.ExitCode != -1 || got.out.Stdout != "started\n" ||
			!strings.Contains(got.text, "did not end in 1 seconds") {
			t.Errorf("%s: %+v", name, got)
		}
		gone(t, started(t, folder, strconv.FormatBool(ignore)))
	}
}

func TestStopOfACancelledCall(t *testing.T) {
	_, caller := shed(t)
	// The long end grace shows that a cancelled call gets the other one.
	graces(t, 100*time.Millisecond, time.Hour)
	c, other := connect(t, caller), connect(t, caller)
	folder := signalFolder(t)
	parallel := other.begin(context.Background(), map[string]any{
		"package": "beds", "command": []string{"scripts/gate.sh", folder, "parallel", "release"},
	})
	running := started(t, folder, "parallel")
	for name, ignore := range termination {
		ctx, cancel := context.WithCancel(context.Background())
		call := c.begin(ctx, holding(folder, strconv.FormatBool(ignore), ignore))
		pids := started(t, folder, strconv.FormatBool(ignore))
		cancel()
		if got := receive(t, call); !errors.Is(got.err, context.Canceled) {
			t.Errorf("%s: %+v", name, got)
		}
		gone(t, pids)
	}
	if !alive(running[0]) {
		t.Fatal("the call in the other connection ended")
	}
	testrepo.Write(t, folder, map[string]string{"release": ""})
	if got := receive(t, parallel); got.err != nil || got.failed || got.out.Stdout != "parallel done\n" {
		t.Errorf("the other connection: %+v", got)
	}
}

// A program gets SIGTERM and the time to end its work before SIGKILL.
func TestStopGivesTimeToEnd(t *testing.T) {
	_, caller := shed(t)
	graces(t, 20*time.Second, time.Hour)
	c := connect(t, caller)
	folder := signalFolder(t)
	ctx, cancel := context.WithCancel(context.Background())
	call := c.begin(ctx, map[string]any{"package": "beds", "command": []string{"scripts/term.sh", folder, "term"}})
	pids := started(t, folder, "term")
	cancel()
	receive(t, call)
	gone(t, pids)
	if !exists(filepath.Join(folder, "cleaned")) {
		t.Error("the program had no time to end its work")
	}
}

// stopWithTheServer checks one way in which the server ends while a program runs.
func stopWithTheServer(t *testing.T, end func(t *testing.T, c *toolClient)) {
	for name, ignore := range termination {
		t.Run(name, func(t *testing.T) {
			_, caller := shed(t)
			// The long grace of a call shows that the end of the server gets the short one.
			graces(t, time.Hour, 50*time.Millisecond)
			c := connect(t, caller)
			folder := signalFolder(t)
			call := c.begin(context.Background(), holding(folder, "p", ignore))
			pids := started(t, folder, "p")
			end(t, c)
			select {
			case <-c.done:
			case <-time.After(10 * time.Second):
				t.Fatal("the server did not end")
			}
			// Beech waited for its program before it returned. The child is not its own, so it can take a moment.
			if alive(pids[0]) {
				t.Error("the server returned before the program ended")
			}
			gone(t, pids)
			receive(t, call)
		})
	}
}

func TestStopWhenTheClientIsGone(t *testing.T) {
	stopWithTheServer(t, func(t *testing.T, c *toolClient) {
		if err := c.input.Close(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestStopAtTheEndOfTheContext(t *testing.T) {
	stopWithTheServer(t, func(_ *testing.T, c *toolClient) { c.stop() })
}

func TestStopOfWhatAProgramLeaves(t *testing.T) {
	_, caller := shed(t)
	c := connect(t, caller)
	folder := signalFolder(t)
	got := c.run("beds", "scripts/leave.sh", folder, "leave")
	if got.failed || got.out.Stdout != "left\n" || len(got.out.Warnings) != 0 {
		t.Errorf("%+v", got)
	}
	gone(t, started(t, folder, "leave"))

	// Beech cannot end a process that left the group, but it does not wait for it and says so.
	got = c.run("beds", "scripts/detach.sh", folder, "detach")
	if got.failed || got.out.Stdout != "left\n" || len(got.out.Warnings) != 1 ||
		!strings.Contains(got.out.Warnings[0], "left the process group") {
		t.Errorf("%+v", got)
	}
}

func TestRunToolCallsRunInParallel(t *testing.T) {
	_, caller := shed(t)
	c := connect(t, caller)
	folder := signalFolder(t)
	gate := func(name, waitFor string) <-chan reply {
		return c.begin(context.Background(), map[string]any{
			"package": "beds", "command": []string{"scripts/gate.sh", folder, name, "pid-" + waitFor},
		})
	}
	first, second := gate("one", "two"), gate("two", "one")
	for name, call := range map[string]<-chan reply{"one": first, "two": second} {
		if got := receive(t, call); got.err != nil || got.failed || got.out.Stdout != name+" done\n" {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestRunToolHoldsTheSnapshot(t *testing.T) {
	_, caller := shed(t)
	view := catalog.Resolve(caller)
	found, err := view.Package("beds")
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(filepath.Join(found.Snapshots[0], "snapshot.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	})
	// What a cleanup would ask for.
	exclusive := func() error {
		if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return err
		}
		return syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	}
	c := connect(t, caller)
	folder := signalFolder(t)
	if err := exclusive(); err != nil {
		t.Fatalf("before: %v", err)
	}
	call := c.begin(context.Background(), map[string]any{
		"package": "beds", "command": []string{"scripts/gate.sh", folder, "held", "release"},
	})
	started(t, folder, "held")
	if err := exclusive(); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Errorf("while the program runs: %v", err)
	}
	testrepo.Write(t, folder, map[string]string{"release": ""})
	if got := receive(t, call); got.err != nil || got.failed {
		t.Fatalf("%+v", got)
	}
	if err := exclusive(); err != nil {
		t.Errorf("after, while the server runs: %v", err)
	}
	if c.tool() == nil {
		t.Error("the server must still run")
	}
}
