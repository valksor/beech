package main

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	sessions "github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// toolShed installs a package "tools" with a program and a hook before a tool call, and turns it on in dir.
func toolShed(t *testing.T) (dir string) {
	t.Helper()
	beech := testrepo.Isolate(t)
	noRole(t)
	// Nothing of the shell of the person counts here.
	t.Setenv("CLAUDE_CODE_SESSION_ID", "of-the-client")
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"tools","source":"./tools"}]}`,
		"tools/skills/s/SKILL.md":         "---\ndescription: one\n---\nText.\n",
		"tools/hooks/hooks.json": `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command",
			"command":"sh \"${CLAUDE_PLUGIN_ROOT}/guard.sh\""}]}]}}`,
		"tools/guard.sh": `cat >/dev/null
echo x >>"$HOME/guard.count"
echo $$ >"$HOME/pid"
while [ ! -f "$HOME/release" ]; do sleep 0.01; done
printf '%s' '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny",' \
	'"permissionDecisionReason":"no"}}'
`,
	})
	testrepo.Write(t, repo, map[string]string{"tools/bin/who": "#!/bin/sh\nprintf 'id=%s handle=%s' " +
		"\"$CLAUDE_CODE_SESSION_ID\" \"$BEECH_SESSION\"\n"})
	if err := os.Chmod(filepath.Join(repo, "tools/bin/who"), 0o755); err != nil {
		t.Fatal(err)
	}
	testrepo.Commit(t, repo)
	install(t, repo)
	dir = testrepo.Dir(t)
	testrepo.Write(t, beech, map[string]string{"config.json": fmt.Sprintf(
		`{"version":1,"rules":[{"name":"beds","directory":%q,"packages":["tools@garden"]}],`+
			`"roles":{"default":{"all":true,"write":true}}}`, dir)})
	return dir
}

func madeSession(t *testing.T, content sessions.Session) (handle, folder string) {
	t.Helper()
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	handle, _, folder, err = sessions.New(home, content)
	if err != nil {
		t.Fatal(err)
	}
	return handle, folder
}

func TestRunWithASession(t *testing.T) {
	dir := toolShed(t)
	handle, _ := madeSession(t, sessions.Session{Directory: dir, ID: "spring"})
	other, _ := madeSession(t, sessions.Session{Directory: dir})
	// A program of a package gets the ID of the session, and never the handle.
	for name, test := range map[string]struct {
		variable, flag, want string
		fails                bool
	}{
		"no session":           {want: "id= handle="},
		"none":                 {variable: "none", want: "id= handle="},
		"the variable":         {variable: handle, want: "id=spring handle="},
		"the flag":             {flag: handle, want: "id=spring handle="},
		"a session with no ID": {flag: other, want: "id= handle="},
		"two values":           {variable: handle, flag: other, want: "differ: use one value", fails: true},
		"unknown":              {variable: "bs_unknown", want: "no session has this handle", fails: true},
	} {
		args := []string{"run", "--project", dir}
		if test.flag != "" {
			args = append(args, "--session", test.flag)
		}
		run := command(t, append(args, "tools", "--", "who")...)
		if test.variable != "" {
			run.Env = append(run.Env, sessions.Env+"="+test.variable)
		}
		output, err := run.CombinedOutput()
		if (err != nil) != test.fails || !strings.Contains(string(output), test.want) {
			t.Errorf("%s: %v: %s", name, err, output)
		}
		if test.fails && (strings.Contains(string(output), handle) || strings.Contains(string(output), other)) {
			t.Errorf("%s: a handle is in the error: %s", name, output)
		}
	}
}

func TestMCPWithASession(t *testing.T) {
	dir := toolShed(t)
	handle, _ := madeSession(t, sessions.Session{Directory: dir})
	for name, test := range map[string]struct {
		args []string
		want string
	}{
		"the handle":  {[]string{"mcp", "--session", handle}, "tools:s"},
		"unknown":     {[]string{"mcp", "--session", "bs_unknown"}, "no session has this handle"},
		"two values":  {[]string{"mcp", "--session", "none"}, "differ: use one value"},
		"empty value": {[]string{"mcp", "--session", ""}, "the session handle is empty"},
	} {
		run := command(t, test.args...)
		run.Dir = dir
		if name == "two values" {
			run.Env = append(run.Env, sessions.Env+"="+handle)
		}
		client := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil)
		connected, err := client.Connect(context.Background(), &mcp.CommandTransport{Command: run}, nil)
		if err != nil {
			t.Fatal(err)
		}
		result, err := connected.CallTool(context.Background(), &mcp.CallToolParams{Name: "search", Arguments: map[string]any{}})
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), test.want) || strings.Contains(string(data), handle) {
			t.Errorf("%s: %s", name, data)
		}
		if err := connected.Close(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// waited waits for a line in the file.
func waited(t *testing.T, file string) string {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(time.Millisecond) {
		if text := testrepo.Read(t, file); strings.HasSuffix(text, "\n") {
			return strings.TrimSpace(text)
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %s", file)
		}
	}
}

func TestKilledFirstSender(t *testing.T) {
	dir := toolShed(t)
	home := os.Getenv("HOME")
	handle, _ := madeSession(t, sessions.Session{Directory: dir})
	event := fmt.Sprintf(`{"hook_event_name":"PreToolUse","session_id":"s","cwd":%q,"tool_name":"Bash",`+
		`"tool_input":{"command":"ls"},"tool_use_id":"t"}`, dir)
	hook := []string{"hook", "claude-code", "--session", handle}

	first := command(t, hook...)
	first.Dir, first.Stdin = dir, strings.NewReader(event)
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(waited(t, filepath.Join(home, "pid")))
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = first.Wait() // reason: the kill is its error
	testrepo.Write(t, home, map[string]string{"release": ""})
	// The hook of the killed sender ends by itself, because the test released it.
	for deadline := time.Now().Add(30 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the hook %d still runs", pid)
		}
	}

	second := command(t, hook...)
	second.Dir, second.Stdin = dir, strings.NewReader(event)
	output, err := second.CombinedOutput()
	if err != nil || !strings.Contains(string(output), `"deny"`) {
		t.Errorf("%v: %s", err, output)
	}
	if got := strings.Count(testrepo.Read(t, filepath.Join(home, "guard.count")), "x"); got != 2 {
		t.Errorf("the hook ran %d times", got)
	}
}

func TestHostProcess(t *testing.T) {
	dir := toolShed(t)
	handle, _ := madeSession(t, sessions.Session{Directory: dir})
	for name, end := range map[string]func(run func() error, stop func() error) error{
		"the end of the input": func(closed, _ func() error) error { return closed() },
		"a stop signal":        func(_, stop func() error) error { return stop() },
	} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		host := command(t, "host")
		in, err := host.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out := &screen{}
		host.Stdout = out
		if err := host.Start(); err != nil {
			t.Fatal(err)
		}
		_, err = fmt.Fprintf(in, `{"id":1,"method":"hello","params":{"version":1}}`+"\n"+
			`{"id":2,"method":"hook","params":{"handle":%q,"key":"bk_no","event":"SessionEnd"}}`+"\n", handle)
		if err != nil {
			t.Fatal(err)
		}
		for !strings.Contains(out.String(), "wrong_key") {
			if ctx.Err() != nil {
				t.Fatal(out.String())
			}
			time.Sleep(time.Millisecond)
		}
		if err := end(in.Close, func() error { return host.Process.Signal(syscall.SIGTERM) }); err != nil {
			t.Fatal(err)
		}
		if err := host.Wait(); err != nil {
			t.Errorf("%s: %v: %s", name, err, out.String())
		}
		cancel()
	}

	for _, args := range [][]string{{"host", "x"}, {"host", "--session", "y"}} {
		if output, err := plain(t, "", args...); exitCodeOf(err) != 1 || !strings.Contains(output, "usage:") {
			t.Errorf("%q: %v: %s", args, err, output)
		}
	}
}

func TestShowCountsOpenSessions(t *testing.T) {
	dir := toolShed(t)
	handle, folder := madeSession(t, sessions.Session{Directory: dir})
	madeSession(t, sessions.Session{Directory: dir})
	count := func(want int) {
		t.Helper()
		output, err := plain(t, "", "show", dir, "--json")
		var got shown
		if err != nil || json.Unmarshal([]byte(output), &got) != nil || got.OpenSessions != want {
			t.Errorf("%v: %d: %s", err, got.OpenSessions, output)
		}
		if strings.Contains(output, handle) {
			t.Error("a handle is shown")
		}
		output, err = plain(t, "", "show", dir)
		if err != nil || !strings.Contains(output, fmt.Sprintf("open sessions of hosts: %d", want)) {
			t.Errorf("%v: %s", err, output)
		}
	}
	count(2)
	if err := sessions.End(context.Background(), folder); err != nil {
		t.Fatal(err)
	}
	count(1)
}
