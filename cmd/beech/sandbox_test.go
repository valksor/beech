package main

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/testrepo"
)

// attempting installs "seeds" with one script that each way of a start runs: it says into its data folder what it
// could reach, "all" without the sandbox.
func attempting(t *testing.T) (beech, dir, all string) {
	t.Helper()
	if err := sandbox.Available(); err != nil {
		t.Skip(err)
	}
	beech = testrepo.Isolate(t)
	noRole(t)
	// A worker with the race detector would sleep one second after its test.
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	key := filepath.Join(os.Getenv("HOME"), "key")
	testrepo.Write(t, filepath.Dir(key), map[string]string{"key": "planted"})
	dir = testrepo.Dir(t)
	tries, all := attempts(t, beech, dir, key)
	call := func(name string) string {
		return `sh \"${CLAUDE_PLUGIN_ROOT}/scripts/try.sh\" ` + name
	}
	install(t, testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"seeds","source":"./seeds"}]}`,
		// It says what it gets and where it is, then waits for the signal that ends it.
		"seeds/scripts/talk.sh": `if cat "` + key + `" >/dev/null 2>&1; then echo open; else echo closed; fi
cat
pwd
printf '%s\n' "$*"
echo problem >&2
sleep 30 &
child=$!
trap 'kill $child; echo term >&2; exit 7' TERM
echo $$ >"$CLAUDE_PLUGIN_DATA/pid.part"
mv "$CLAUDE_PLUGIN_DATA/pid.part" "$CLAUDE_PLUGIN_DATA/pid"
wait
`,
		"seeds/scripts/try.sh": tries + `printf %s "${got:- nothing}" >"$CLAUDE_PLUGIN_DATA/$1.part"
mv "$CLAUDE_PLUGIN_DATA/$1.part" "$CLAUDE_PLUGIN_DATA/$1"
if [ "$1" = helper ]; then echo '{}'; fi
`,
		"seeds/hooks/hooks.json": fmt.Sprintf(`{"hooks":{"PreToolUse":[{"hooks":[`+
			`{"type":"command","command":"%s"},{"type":"command","command":"%s","async":true}]}]}}`,
			call("hook"), call("async")),
		"seeds/.mcp.json": fmt.Sprintf(`{"mcpServers":{`+
			`"almanac":{"command":"sh","args":["${CLAUDE_PLUGIN_ROOT}/scripts/try.sh","server"]},`+
			`"weather":{"type":"http","url":"http://127.0.0.1:1/mcp","headersHelper":"%s"}}}`, call("helper")),
	}))
	return beech, dir, all
}

// outcome waits for the script of one way, and returns what it said.
func outcome(t *testing.T, file, output string) string {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if got := testrepo.Read(t, file); got != "" {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %s: %s", filepath.Base(file), output)
		}
	}
}

// called calls one tool of "beech mcp" and ends the server.
func called(t *testing.T, dir, tool string, arguments map[string]any, args ...string) string {
	t.Helper()
	server := startMCP(t, dir, args...)
	server.send("tools/call", map[string]any{"name": tool, "arguments": arguments})
	line, err := server.lines.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if err := server.input.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-server.ended; err != nil {
		t.Fatal(err)
	}
	return line
}

// Each way that Beech starts a program of a package goes into the sandbox. Without the sandbox, each attempt works.
func TestEachStartUsesTheSandbox(t *testing.T) {
	beech, dir, all := attempting(t)
	data := filepath.Join(beech, "data", "garden", "seeds")
	event := hookEvent(dir)
	ways := []struct {
		name string
		// reported are the files that the way writes.
		reported []string
		start    func() string
	}{
		{"a hook and an async hook", []string{"hook", "async"}, func() string {
			run := command(t, "hook", "claude-code")
			run.Dir, run.Stdin = dir, strings.NewReader(event)
			output, err := run.CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %s", err, output)
			}
			return string(output)
		}},
		{"a stdio server", []string{"server"}, func() string {
			run := command(t, "server", "check", "seeds:almanac")
			run.Dir = dir
			output, _ := run.CombinedOutput() // reason: the script is no server, so the check fails
			return string(output)
		}},
		{"headersHelper", []string{"helper"}, func() string {
			run := command(t, "server", "check", "seeds:weather")
			run.Dir = dir
			output, _ := run.CombinedOutput() // reason: nothing listens at the address
			return string(output)
		}},
		{"beech run", []string{"run"}, func() string {
			root := seeds(t, dir).Root
			stdout, stderr, err := beechIn(t, dir, "run", "seeds", "--", "sh", filepath.Join(root, "scripts", "try.sh"), "run")
			if err != nil {
				t.Fatalf("%v: %s %s", err, stdout, stderr)
			}
			return stderr
		}},
		{"the run tool", []string{"tool"}, func() string {
			root := seeds(t, dir).Root
			return called(t, dir, "run", map[string]any{
				"package": "seeds", "command": []string{"sh", filepath.Join(root, "scripts", "try.sh"), "tool"},
			}, "--run-tool")
		}},
		{"a declared program", []string{"declared"}, func() string {
			return called(t, dir, catalog.ProgramPrefix+"try", map[string]any{}, "--tools", "direct")
		}},
	}
	source := sourceOf(t, "garden").Address
	for _, confined := range []bool{false, true} {
		rule := config.Rule{Name: "beds", Directory: dir, Packages: []string{"seeds@garden"}}
		want := all
		if confined {
			rule.Sandbox, want = []string{config.EachPackage}, " nothing"
		}
		writeConfig(t, beech, config.Config{
			Version: 1, SecretStore: "file", Rules: []config.Rule{rule},
			Programs: map[string]config.Program{"try": {
				Source: source, Package: "seeds@garden", Command: []string{"sh", "scripts/try.sh", "declared"},
			}},
		})
		for _, way := range ways {
			for _, name := range way.reported {
				if err := os.RemoveAll(filepath.Join(data, name)); err != nil {
					t.Fatal(err)
				}
			}
			output := way.start()
			for _, name := range way.reported {
				if got := outcome(t, filepath.Join(data, name), output); got != want {
					t.Errorf("%s, confined %v: %s reached%s", way.name, confined, name, got)
				}
			}
		}
	}
	// No worker and no temporary folder stays.
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		queues, err := filepath.Glob(filepath.Join(beech, "queue", strings.Repeat("?", 32)))
		if err != nil {
			t.Fatal(err)
		}
		if len(queues) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a worker is left: %v", queues)
		}
	}
	left, err := filepath.Glob(filepath.Join(beech, "sandbox", "package", "garden", "seeds", "tmp-*"))
	// "beech run" replaces its process, so its folder stays until the next start of the package.
	if err != nil || len(left) > 1 {
		t.Errorf("%v %v", left, err)
	}
}

// Exit code, standard streams, signals, working directory and process group are those of a start without the sandbox.
func TestSandboxedRunBehavesAsADirectOne(t *testing.T) {
	beech, dir, _ := attempting(t)
	pid := filepath.Join(beech, "data", "garden", "seeds", "pid")
	source := sourceOf(t, "garden").Address
	for name, test := range map[string]struct {
		confined bool
		grant    config.Grant
		// same is that the program has the process of "beech run".
		same bool
	}{
		"no sandbox": {same: true},
		"a sandbox":  {confined: true},
		"a sandbox with all that needs no parent": {
			confined: true, grant: config.Grant{HereDocuments: true}, same: runtime.GOOS == "darwin",
		},
		"a sandbox with a proxy": {
			confined: true, grant: config.Grant{Network: config.Network{Origins: []string{"https://example.invalid"}}},
		},
	} {
		rule := config.Rule{Name: "beds", Directory: dir, Packages: []string{"seeds@garden"}}
		want := "open"
		if test.confined {
			rule.Sandbox, want = []string{config.EachPackage}, "closed"
		}
		test.grant.Source = source
		writeConfig(t, beech, config.Config{
			Version: 1, SecretStore: "file", Rules: []config.Rule{rule},
			Grants: map[string]config.Grant{"seeds@garden": test.grant},
		})
		if err := os.RemoveAll(pid); err != nil {
			t.Fatal(err)
		}
		script := filepath.Join(seeds(t, dir).Root, "scripts", "talk.sh")
		run := command(t, "run", "seeds", "--", "sh", script, "two words", "'$HOME'")
		var stdout, stderr strings.Builder
		run.Dir, run.Stdin, run.Stdout, run.Stderr = dir, strings.NewReader("sown\n"), &stdout, &stderr
		run.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := run.Start(); err != nil {
			t.Fatal(err)
		}
		// The script has the process and the group that the caller gave to Beech.
		script = strings.TrimSpace(outcome(t, pid, "the script did not start"))
		group, err := syscall.Getpgid(run.Process.Pid)
		if err != nil || group != run.Process.Pid || test.same && script != strconv.Itoa(run.Process.Pid) {
			t.Errorf("%s: process %s in group %d of %d: %v", name, script, group, run.Process.Pid, err)
		}
		if err := run.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		var ended *exec.ExitError
		if err := run.Wait(); !errors.As(err, &ended) || ended.ExitCode() != 7 {
			t.Errorf("%s: %v", name, err)
		}
		if got := want + "\nsown\n" + dir + "\ntwo words '$HOME'\n"; stdout.String() != got ||
			stderr.String() != "problem\nterm\n" {
			t.Errorf("%s: %q %q", name, stdout.String(), stderr.String())
		}
	}
}

func writeConfig(t *testing.T, beech string, settings config.Config) {
	t.Helper()
	if err := settings.Validate(); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(settings, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	testrepo.Write(t, beech, map[string]string{"config.json": string(data)})
}

func TestGrantCommands(t *testing.T) {
	beech, dir := sown(t, "")
	source := sourceOf(t, "garden").Address
	if output, err := plain(t, "", "grant", "set", "seeds@garden", "--git"); err == nil ||
		!strings.Contains(output, "needs an interactive terminal") {
		t.Errorf("%v: %s", err, output)
	}
	for _, refused := range [][]string{
		{"--read", "/"}, {"--write", "~/"}, {"--read", beech}, {"--read", "notes"},
		{"--network", "example.invalid"}, {"--network", "all", "--network", "https://example.invalid"},
		{"--network", "https://example.invalid/path"}, {"--network", "ftp://example.invalid"},
		{"--program", "bin/trowel"},
	} {
		output, err := startTalk(t, append([]string{"grant", "set", "seeds@garden"}, refused...)...).end()
		if err == nil || strings.Contains(output, "Type yes") {
			t.Errorf("%q: %v: %s", refused, err, output)
		}
	}
	if output, err := startTalk(t, "grant", "set", "beans@garden", "--git").end(); err == nil {
		t.Errorf("a package that is not installed: %s", output)
	}

	output := yes(t, "grant", "set", "seeds@garden", "--git", "--read", "~/notes", "--write", "./out",
		"--program", "gh", "--network", "all", "--decide")
	contains(t, output, "read ~/notes", "read and change ./out", "can send away", "run any command")
	want := config.Grant{
		Source: source, Git: true, Read: []string{"~/notes"}, Write: []string{"./out"}, Programs: []string{"gh"},
		Network: config.Network{All: true}, Decide: true,
	}
	settings, err := config.Load(beech)
	if err != nil {
		t.Fatal(err)
	}
	if got := settings.Grants["seeds@garden"]; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%+v, want %+v", got, want)
	}
	listed, err := plain(t, "", "grant", "list")
	if err != nil || listed != "seeds@garden  --git --read ~/notes --write ./out --program gh --network all --decide\n" {
		t.Errorf("%v: %q", err, listed)
	}

	output = yes(t, "rule", "set", "beds", "--dir", dir, "--package", "seeds@garden", "--sandbox", "*")
	contains(t, output, "run in the sandbox of Beech")
	listed, err = plain(t, "", "rule", "list")
	if err != nil || !strings.Contains(listed, "sandbox: *") {
		t.Errorf("%v: %s", err, listed)
	}
	shown, err := plain(t, "", "show", dir)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, shown, "in the sandbox:", "seeds@garden: grants --git --read ~/notes")

	output = yes(t, "grant", "set", "seeds@garden", "--network", "https://example.invalid",
		"--network", "http://127.0.0.1:8080", "--here-documents")
	contains(t, output, "the network, only to https://example.invalid, http://127.0.0.1:8080", "write here-documents")
	listed, err = plain(t, "", "grant", "list")
	if err != nil || listed != "seeds@garden  --network https://example.invalid --network http://127.0.0.1:8080 "+
		"--here-documents\n" {
		t.Errorf("%v: %q", err, listed)
	}

	contains(t, yes(t, "grant", "remove", "seeds@garden"), "grant seeds@garden")
	if listed, err = plain(t, "", "grant", "list"); err != nil || listed != "There is no grant.\n" {
		t.Errorf("%v: %q", err, listed)
	}
	shown, err = plain(t, "", "show", dir)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, shown, "seeds@garden: no grant")

	yes(t, "grant", "set", "seeds@garden", "--git")
	yes(t, "rule", "set", "beds", "--dir", dir, "--sandbox", "seeds@garden")
	output = yes(t, "package", "remove", "seeds@garden")
	contains(t, output, "its grant of the sandbox")
	settings, err = config.Load(beech)
	if err != nil || len(settings.Grants) != 0 ||
		slices.ContainsFunc(settings.Rules, func(r config.Rule) bool { return len(r.Sandbox) > 0 }) {
		t.Errorf("%v: %+v", err, settings)
	}
}

func TestSeemsToNeed(t *testing.T) {
	testrepo.Isolate(t)
	noRole(t)
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"seeds","source":"./seeds"},` +
			`{"name":"tools","source":"./tools"},{"name":"beans","source":"./beans"},` +
			`{"name":"peas","source":"./peas"},{"name":"kale","source":"./kale"}]}`,
		"seeds/scripts/sync.sh":   "git pull\nclaude -p hello\ncat ~/.claude/notes\n",
		"tools/scripts/count.sh":  "echo \"${CLAUDE_PLUGIN_ROOT}/legit/.gitignore\"\n",
		"tools/.mcp.json":         `{"mcpServers":{"a":{"type":"http","url":"https://x.invalid","headersHelper":"token"}}}`,
		"seeds/skills/s/SKILL.md": "Use codex and curl.\n",
		// A script of a shell with a here-document, whatever its name is, and a hook command with one.
		"beans/bin/guard":       "#!/usr/bin/env bash\ncat <<END\nx\nEND\n",
		"peas/hooks/hooks.json": `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"cat <<<x"}]}]}}`,
		// Neither another language nor a file without such a first line.
		"kale/scripts/a.py":       "#!/usr/bin/env python3\nprint(1 << 2)\n",
		"kale/notes.md":           "cat <<END\n",
		"tools/skills/s/SKILL.md": "A.\n",
	})
	output := yes(t, "source", "add", repo)
	contains(t, output, "in the sandbox it seems to need: --git --network all --program claude --read ~/.claude",
		"in the sandbox it seems to need: --network all")
	lacks(t, output, "--program codex")
	if got := strings.Count(output, "in the sandbox it seems to need: --here-documents"); got != 2 {
		t.Errorf("%d packages need here-documents: %s", got, output)
	}
}

// No rule of macOS closes the environment of other programs, so a person hears of it where it can leave the computer.
func TestGrantOfTheNetworkNamesTheEnvironment(t *testing.T) {
	for _, network := range []config.Network{{}, {All: true}, {Origins: []string{"https://example.invalid"}}} {
		open := network.All || len(network.Origins) > 0
		notes := strings.Join(grantNotes(config.Grant{Git: true, Network: network}), "\n")
		if got := strings.Contains(notes, "the environment"); got != (open && runtime.GOOS == "darwin") {
			t.Errorf("%+v: %s", network, notes)
		}
	}
}
