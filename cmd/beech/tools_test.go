package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/testrepo"
)

// tools has a package with a skill, a command for a person only and a hook that a test steers, and a server that the
// person added. The mark of its tool "report" is approved.
func tools(t *testing.T) (dir, folder string) {
	t.Helper()
	beech := testrepo.Isolate(t)
	noRole(t)
	install(t, testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"bed","source":"./bed"}]}`,
		"bed/skills/dig/SKILL.md":         "---\ndescription: Dig a bed\n---\nDig $ARGUMENTS.\n",
		"bed/skills/dig/notes.md":         "Notes.\n",
		"bed/commands/mine.md":            "---\ndescription: Mine\ndisable-model-invocation: true\n---\nMine.\n",
		"bed/hooks/hooks.json": `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command",` +
			`"command":"if [ -f \"$HOME/do\" ]; then . \"$HOME/do\"; fi"}]}]}}`,
	}))
	dir, folder = testrepo.Dir(t), t.TempDir()
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"secret_store":"file"}`})
	addStandIn(t, folder, "shed", "asks")
	configure(t, beech, func(c *config.Config) {
		c.Rules = []config.Rule{{
			Name: "r", Directory: dir, Packages: []string{"bed@garden"}, Items: []string{"server/shed"},
		}}
		c.Roles = map[string]config.Role{"reader": {All: true}}
	})
	yes(t, "server", "approve", "shed")
	t.Chdir(dir)
	return dir, folder
}

// fromShell gives the two outputs of a command in the working directory of the test, and its exit code.
func fromShell(t *testing.T, input string, args ...string) (output, problems string, code int) {
	t.Helper()
	output, problems, err := beechWith(t, "", input, args...)
	return output, problems, exitCodeOf(err)
}

func TestToolsFromAShell(t *testing.T) {
	dir, _ := tools(t)
	for name, test := range map[string]struct {
		input    string
		args     []string
		code     int
		out, err string
	}{
		"search":              {"", []string{"search", "dig"}, 0, "bed:dig (skill of bed@garden): beech load 'bed:dig'", ""},
		"search for a tool":   {"", []string{"search", "report", "--kind", "tool"}, 0, "beech call shed__report", ""},
		"search for a writer": {"", []string{"search", "seed"}, 0, "beech write shed__seed.row", ""},
		"a person-only item":  {"", []string{"search", "mine"}, 0, "0 of 0 matches", ""},
		"search as JSON":      {"", []string{"search", "dig", "--json"}, 0, `"total": 1`, ""},
		"load":                {"", []string{"load", "bed:dig", "--", "north", "bed"}, 0, "Dig north bed.", ""},
		"a file":              {"", []string{"load", "bed:dig", "--file", "notes.md"}, 0, "Notes.", ""},
		"load what is hidden": {"", []string{"load", "bed:mine"}, 1, "", "only a person may run it"},
		"call":                {"", []string{"call", "shed__report"}, 0, "shed ran report\n", ""},
		"call with input":     {`{"a":1}`, []string{"call", "shed__report", "--input", "-"}, 0, "shed ran report\n", ""},
		"call as JSON":        {"", []string{"call", "shed__report", "--json"}, 0, `"text": "shed ran report"`, ""},
		"call a writer":       {"", []string{"call", "shed__seed.row"}, 1, "", "beech write shed__seed.row"},
		"write":               {"", []string{"write", "shed__seed.row"}, 0, "shed ran seed.row\n", ""},
		"write as a reader":   {"", []string{"write", "shed__seed.row", "--role", "reader"}, 1, "", "may not write"},
		"an absent tool":      {"", []string{"call", "shed__absent"}, 1, "", "shed__absent"},
		"a question":          {"", []string{"write", "shed__ask"}, 1, "answer decline", "a question for a person was declined"},
		"bad JSON":            {"", []string{"call", "shed__report", "--input", "{"}, 2, "", "not a JSON object"},
		"no object":           {"", []string{"call", "shed__report", "--input", "null"}, 2, "", "not a JSON object"},
		"no name":             {"", []string{"call"}, 2, "", "needs 1 argument"},
		"a wrong flag":        {"", []string{"load", "bed:dig", "--write"}, 2, "", "usage:"},
		"an empty project":    {"", []string{"search", "--project", ""}, 2, "", "is empty"},
	} {
		t.Run(name, func(t *testing.T) {
			out, problems, code := fromShell(t, test.input, test.args...)
			if code != test.code || !strings.Contains(out, test.out) || !strings.Contains(problems, test.err) ||
				test.out == "" && out != "" || test.err == "" && problems != "" {
				t.Errorf("exit %d\nout: %s\nerr: %s", code, out, problems)
			}
		})
	}

	// The project of a flag, and a role or session that the environment sets and no flag changes.
	t.Chdir(t.TempDir())
	if out, _, _ := fromShell(t, "", "search", "dig"); !strings.Contains(out, "0 of 0") {
		t.Errorf("outside the project: %s", out)
	}
	if out, _, _ := fromShell(t, "", "search", "dig", "--project", dir); !strings.Contains(out, "bed:dig") {
		t.Errorf("with --project: %s", out)
	}
	t.Setenv("BEECH_ROLE", "reader")
	if _, problems, code := fromShell(t, "", "search", "--role", "default", "--project", dir); code != 2 ||
		!strings.Contains(problems, "use one value") {
		t.Errorf("another role: exit %d, %s", code, problems)
	}
}

// A hook that denies stops a call, a write and a load from a shell too.
func TestHooksGuardTheShellCommands(t *testing.T) {
	tools(t)
	testrepo.Write(t, os.Getenv("HOME"), map[string]string{"do": "echo frost >&2; exit 2"})
	for _, args := range [][]string{{"call", "shed__report"}, {"write", "shed__seed.row"}, {"load", "bed:dig"}} {
		if out, problems, code := fromShell(t, "", args...); code != 1 || out != "" || !strings.Contains(problems, "frost") {
			t.Errorf("%q: exit %d\nout: %s\nerr: %s", args, code, out, problems)
		}
	}
}

func TestInterruptEndsTheServer(t *testing.T) {
	_, folder := tools(t)
	run := command(t, "write", "shed__wait")
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}
	var server int
	for end := time.Now().Add(20 * time.Second); server == 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if data, err := os.ReadFile(filepath.Join(folder, "waits")); err == nil {
			// reason: a file that is written only in part is read again
			server, _ = strconv.Atoi(strings.TrimSuffix(string(data), "."))
			if !strings.HasSuffix(string(data), ".") {
				server = 0
			}
		}
	}
	if err := run.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if code := exitCodeOf(run.Wait()); code != 1 {
		t.Errorf("exit %d", code)
	}
	if server == 0 {
		t.Fatal("the server never got the call")
	}
	if err := syscall.Kill(server, 0); err == nil {
		t.Errorf("the server %d still runs", server)
	}
}

// The programs in the package of a client get a hint when its shell has a sandbox.
func TestHintInTheSandboxOfAClient(t *testing.T) {
	tools(t)
	t.Setenv("CODEX_SANDBOX", "seatbelt")
	if _, problems, _ := fromShell(t, "", "call", "barn__absent"); strings.Contains(problems, "sandbox of the client") {
		t.Errorf("a wrong name needs no hint: %s", problems)
	}
	if _, problems, _ := fromShell(t, "", "call", "shed__absent"); !strings.Contains(problems, "sandbox of the client") {
		t.Errorf("%s", problems)
	}
}

func TestObjectFrom(t *testing.T) {
	for input, good := range map[string]bool{`{}`: true, `{"a":[1]}`: true, `[]`: false, `1`: false, ``: false, `{"a":1,"a":2}`: false} {
		if value, err := objectFrom(t.Context(), input, nil); (err == nil) != good || good && string(value) != input {
			t.Errorf("%s: %s %v", input, value, err)
		}
	}

	// Nobody closes this input.
	open, _ := io.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := objectFrom(ctx, "-", open); err == nil || err.Error() != "stopped" {
		t.Errorf("an open input: %v", err)
	}
}
