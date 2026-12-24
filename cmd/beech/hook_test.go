package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/valksor/beech/internal/testrepo"
)

// hookMarket installs a package "bed" with a hook of each kind that a rule can refuse, and turns it on in dir.
func hookMarket(t *testing.T) (beech, dir string) {
	t.Helper()
	beech = testrepo.Isolate(t)
	noRole(t)
	run := func(event, members string) string {
		return fmt.Sprintf(`%q:[{"hooks":[{"type":"command","command":"sh \"${CLAUDE_PLUGIN_ROOT}/%s\""%s}]}]`,
			event, strings.ToLower(event)+".sh", members)
	}
	install(t, testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name": "garden", "plugins": [{"name": "bed", "source": "./bed"}]}`,
		"bed/hooks/hooks.json": "{\"hooks\":{" + strings.Join([]string{
			run("PreToolUse", ""), run("PostToolUse", ""), run("Stop", `,"async":true`),
			`"SubagentStop":[{"hooks":[{"type":"prompt","prompt":"x"}]}]`,
		}, ",") + "}}",
		"bed/pretooluse.sh": `if [ -f "$HOME/do" ]; then . "$HOME/do"; fi`,
	}))
	dir = testrepo.Dir(t)
	testrepo.Write(t, beech, map[string]string{"config.json": fmt.Sprintf(
		`{"version":1,"rules":[{"name":"beds","directory":%q,"packages":["bed@garden"]}]}`, dir)})
	return beech, dir
}

func hookEvent(dir string) string {
	return fmt.Sprintf(`{"hook_event_name":"PreToolUse","session_id":"s","cwd":%q,"tool_name":"Bash",`+
		`"tool_input":{"command":"ls"},"tool_use_id":"t"}`, dir)
}

func exitCodeOf(err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	if err != nil {
		return -1
	}
	return 0
}

func TestHookNeverEndsWithTheBlockingExitCode(t *testing.T) {
	_, dir := hookMarket(t)
	for name, test := range map[string]struct {
		args        []string
		input, want string
	}{
		"no JSON":          {[]string{"claude-code"}, "rm -rf", "not a JSON object"},
		"no object":        {[]string{"claude-code"}, "[1]", "not a JSON object"},
		"no event":         {[]string{"claude-code"}, "{}", "not a JSON object with a hook event"},
		"an unknown event": {[]string{"claude-code"}, `{"hook_event_name":"Never"}`, `no hook event "Never"`},
		"an event that Codex lacks": {[]string{"codex"}, `{"hook_event_name":"Notification"}`,
			`no hook event "Notification"`},
		"an unknown client": {[]string{"cursor"}, hookEvent(dir), `the client "cursor" is not known`},
		"no client":         {nil, hookEvent(dir), "unknown command"},
		"--ask for Codex":   {[]string{"codex", "--ask"}, hookEvent(dir), `after an "ask"`},
		"an unknown flag":   {[]string{"codex", "--no"}, hookEvent(dir), "flag provided but not defined"},
		"an argument":       {[]string{"codex", "x"}, hookEvent(dir), "unexpected argument"},
	} {
		output, err := plain(t, test.input, append([]string{"hook"}, test.args...)...)
		if exitCodeOf(err) != 1 || !strings.Contains(output, test.want) || strings.Contains(output, "rm -rf") {
			t.Errorf("%s: %v: %s", name, err, output)
		}
	}

	testrepo.Write(t, os.Getenv("HOME"), map[string]string{"do": "echo frost >&2; exit 2"})
	run := command(t, "hook", "claude-code", "--profile", "p", "--role", "")
	run.Dir, run.Stdin = dir, strings.NewReader(hookEvent(dir))
	output, err := run.CombinedOutput()
	// A role problem does not stop hooks, and hides their texts.
	if err != nil || !strings.Contains(string(output), `"permissionDecisionReason":"A hook blocked this."`) {
		t.Errorf("a deny ends with 0: %v: %s", err, output)
	}
}

func TestSignalEndsTheHooks(t *testing.T) {
	_, dir := hookMarket(t)
	home := os.Getenv("HOME")
	ready := filepath.Join(home, "ready")
	if err := syscall.Mkfifo(ready, 0o600); err != nil {
		t.Fatal(err)
	}
	testrepo.Write(t, home, map[string]string{"do": "sleep 30 &\necho $! >\"$HOME/ready\"\nwait"})
	for _, signal := range []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT} {
		run := command(t, "hook", "claude-code")
		run.Dir, run.Stdin = dir, strings.NewReader(hookEvent(dir))
		var output strings.Builder
		run.Stdout = &output
		if err := run.Start(); err != nil {
			t.Fatal(err)
		}
		read := make(chan string, 1)
		go func() {
			data, _ := os.ReadFile(ready) // reason: a failed read gives no number, which the test reports
			read <- strings.TrimSpace(string(data))
		}()
		var child int
		select {
		case text := <-read:
			var err error
			if child, err = strconv.Atoi(text); err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Minute):
			t.Fatal("the hook did not start")
		}
		if err := run.Process.Signal(signal); err != nil {
			t.Fatal(err)
		}
		if err := run.Wait(); err != nil || !strings.Contains(output.String(), "stopped together with Beech") {
			t.Errorf("%v: %v: %s", signal, err, output.String())
		}
		for deadline := time.Now().Add(10 * time.Second); syscall.Kill(child, 0) == nil; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%v: the process %d is still there", signal, child)
			}
		}
	}
}

func TestRuleRequiresHooks(t *testing.T) {
	_, dir := hookMarket(t)
	hook := "bed@garden/hook/pretooluse.sh"
	set := []string{"rule", "set", "beds", "--dir", dir, "--package", "bed@garden"}
	for want, args := range map[string][]string{
		"no installed package has the hook":  {"--required", "bed@garden/hook/none.sh"},
		"cannot stop anything":               {"--required", "bed@garden/hook/posttooluse.sh"},
		"it runs after the answer":           {"--required", "bed@garden/hook/stop.sh"},
		`the type "prompt" is not supported`: {"--required", "bed@garden/hook/" + promptName(t)},
		"is not a hook":                      {"--required", "bed@garden"},
		"is not given with --required":       {"--required-explicit", hook},
		"takes <hook>=<program>":             {"--required", hook, "--required-program", hook},
	} {
		output, err := plain(t, "", append(append([]string{}, set...), args...)...)
		if err == nil || !strings.Contains(output, want) {
			t.Errorf("%v: %v: %s", args, err, output)
		}
	}

	talk := startTalk(t, append(set, "--required", hook, "--required-program", hook+"=sh", "--required-explicit", hook)...)
	for _, text := range []string{
		"Hooks that this rule turns on. They run outside the sandbox of the client:",
		"hook bed@garden PreToolUse:pretooluse.sh", "(async: Beech does not wait for it",
		`(does not run: the type "prompt" is not supported)`,
		"Required: " + hook + " (PreToolUse; programs sh; answer explicit)", "Beech blocks what it guards",
		"Type yes",
	} {
		if !talk.await(text) {
			t.Fatalf("no %q: %s", text, talk.shown.String())
		}
	}
	talk.send("yes\n")
	if output, err := talk.end(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	output, err := plain(t, "", "rule", "list")
	for _, want := range []string{
		"packages: bed@garden  required: " + hook + " (PreToolUse; programs sh; answer explicit)",
		"\n  hook bed@garden PostToolUse:posttooluse.sh\n",
	} {
		if err != nil || !strings.Contains(output, want) {
			t.Errorf("no %q: %v: %s", want, err, output)
		}
	}
}

// promptName is the name of the hook that has no command, as "rule list" shows it.
func promptName(t *testing.T) string {
	t.Helper()
	output, err := plain(t, "", "rule", "list")
	if err != nil {
		t.Fatal(err)
	}
	_, after, found := strings.Cut(output, "SubagentStop:command-")
	if !found {
		t.Fatalf("no hook of a prompt in %s", output)
	}
	return "SubagentStop:command-" + after[:8]
}
