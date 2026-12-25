package hooks

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/testrepo"
)

func exits(output string, code int, stderr string) string {
	result := ""
	if output != "" {
		result = "printf '%s' '" + output + "'\n"
	}
	if stderr != "" {
		result += "echo \"" + stderr + "\" >&2\n"
	}
	return result + "exit " + strconv.Itoa(code)
}

func TestAnswers(t *testing.T) {
	quick := with(command("quick"), map[string]any{"timeout": 0.3})
	hard := with(command("hard"), map[string]any{"onFailure": "block"})
	absent := map[string]any{"type": "command", "command": "${CLAUDE_PLUGIN_ROOT}/nowhere", "args": []string{}}
	w := newWorld(t, map[string]plugin{"bed": hooked(t, map[string][]group{
		"PreToolUse": {
			on("Bash", "guard"),
			{Matcher: "Quick", Hooks: []map[string]any{quick}},
			{Matcher: "Hard", Hooks: []map[string]any{hard}},
			{Matcher: "Absent", Hooks: []map[string]any{absent}},
		},
		"Stop":        {{Hooks: []map[string]any{with(command("stop"), map[string]any{"onFailure": "block"})}}},
		"PostToolUse": {on("", "after")},
	})})
	ref := key("bed") + "/hook/guard.sh"
	object := `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny",` +
		`"permissionDecisionReason":"frost"}}`
	failed := "Beech: the hook PreToolUse:guard.sh of " + key("bed") + " failed: "
	// For each case: what the answer is for a normal hook and for a required one. A "!" starts the reason of a
	// failure.
	// A shell of Linux, and its sandbox, report a signal as an exit code.
	ended := "!a signal ended it"
	if runtime.GOOS == "linux" {
		ended = "!exit code 137"
	}
	for name, test := range map[string]struct {
		do               string
		normal, required string
	}{
		"0 object":             {exits(object, 0, ""), "frost", "frost"},
		"0 broken":             {exits("{no}", 0, ""), "!its output is not a valid answer", "!"},
		"0 text":               {exits("hello", 0, ""), "", ""},
		"0 nothing":            {exits("", 0, ""), "", ""},
		"0 wrong type":         {exits(`{"continue":"no"}`, 0, ""), "!its output is not a valid answer", "!"},
		"0 unknown decision":   {exits(`{"decision":"maybe"}`, 0, ""), "!its output is not a valid answer", "!"},
		"0 wrong event":        {exits(`{"hookSpecificOutput":{"hookEventName":"Stop"}}`, 0, ""), "!", "!"},
		"0 old form":           {exits(`{"decision":"block","reason":"frost"}`, 0, ""), "frost", "frost"},
		"2 object":             {exits(object, 2, "cold"), "frost", "frost"},
		"2 broken":             {exits("{no}", 2, "cold"), "cold", "cold"},
		"2 text":               {exits("hello", 2, "cold"), "cold", "cold"},
		"2 nothing":            {exits("", 2, "cold"), "cold", "cold"},
		"2 silent":             {exits("", 2, ""), neutral, neutral},
		"1 object":             {exits(object, 1, ""), "frost", "!exit code 1"},
		"1 broken":             {exits("{no}", 1, ""), "!exit code 1", "!exit code 1"},
		"1 text":               {exits("hello", 1, ""), "!exit code 1", "!exit code 1"},
		"1 nothing":            {exits("", 1, ""), "!exit code 1", "!exit code 1"},
		"over the limit":       {"head -c 1100000 /dev/zero; exit 0", "!its output is over the limit of 1 MB", "!"},
		"over the limit, deny": {"head -c 1100000 /dev/zero >&2; exit 2", "!its output is over the limit", "!"},
		"a signal":             {"kill -9 $$", ended, "!"},
	} {
		for _, isRequired := range []bool{false, true} {
			rule := w.rule("bed")
			want := test.normal
			if isRequired {
				rule.Required = []config.Required{required(ref)}
				if want = test.required; want == "!" {
					want = test.normal
				}
			}
			w.rules(rule)
			w.does("guard", test.do)
			got := w.claude("PreToolUse", bash("ls"))
			reason, isFailure := strings.CutPrefix(want, "!")
			switch {
			case isFailure && !isRequired:
				if got.decided() != "" || !strings.Contains(got.SystemMessage, failed+reason) {
					t.Errorf("%s: %q", name, got.raw)
				}
			case isFailure:
				if got.decided() != deny || !strings.HasPrefix(got.why(), failed+reason) {
					t.Errorf("%s, required: %q", name, got.raw)
				}
			case want == "":
				if got.raw != "" {
					t.Errorf("%s, required %v: %q", name, isRequired, got.raw)
				}
			default:
				if got.decided() != deny || got.why() != want {
					t.Errorf("%s, required %v: %q", name, isRequired, got.raw)
				}
			}
		}
	}

	use := func(tool string) map[string]any { return map[string]any{"tool_name": tool} }
	w.rules(w.rule("bed"))
	w.does("quick", "sleep 30")
	got := w.claude("PreToolUse", use("Quick"))
	if got.decided() != "" || !strings.Contains(got.SystemMessage, "it did not end in 0.3 seconds") {
		t.Errorf("a hang: %q", got.raw)
	}
	slow := w.rule("bed")
	slow.Required = []config.Required{required(key("bed") + "/hook/quick.sh")}
	w.rules(slow)
	got = w.claude("PreToolUse", use("Quick"))
	if got.decided() != deny || !strings.Contains(got.why(), "it did not end in 0.3 seconds") {
		t.Errorf("a required hook that hangs: %q", got.raw)
	}
	w.rules(w.rule("bed"))
	got = w.claude("PreToolUse", use("Absent"))
	if got.decided() != "" || !strings.Contains(got.SystemMessage, "failed: it cannot start") {
		t.Errorf("a program that cannot start: %q", got.raw)
	}

	// "onFailure": "block" denies, but not for Stop.
	w.does("hard", "echo \"\x1b[31mbroke\" >&2; exit 1")
	got = w.claude("PreToolUse", use("Hard"))
	if got.decided() != deny || !strings.Contains(got.why(), "exit code 1") ||
		strings.Contains(got.why(), "broke") || !strings.Contains(got.SystemMessage, "?[31mbroke") {
		t.Errorf("onFailure: %q", got.raw)
	}
	w.does("hard", "head -c 2000 /dev/zero | tr '\\0' a >&2; exit 1")
	if got = w.claude("PreToolUse", use("Hard")); strings.Count(got.SystemMessage, "a") < personLimit ||
		len(got.SystemMessage) > personLimit+200 {
		t.Errorf("the end of standard error: %d characters", len(got.SystemMessage))
	}
	stop := map[string]any{"stop_hook_active": false}
	w.does("stop", "exit 1")
	if got = w.claude("Stop", stop); got.decided() != "" || got.SystemMessage == "" {
		t.Errorf("onFailure of Stop: %q", got.raw)
	}
	rule := w.rule("bed")
	rule.Required = []config.Required{required(key("bed")+"/hook/stop.sh", config.HookEvent{Event: "Stop"})}
	w.rules(rule)
	if got = w.claude("Stop", stop); got.decided() != deny || !strings.Contains(got.why(), "exit code 1") {
		t.Errorf("a required Stop hook that fails: %q", got.raw)
	}
	stop["stop_hook_active"] = true
	if got = w.claude("Stop", stop); got.decided() != "" || got.SystemMessage == "" {
		t.Errorf("a required Stop hook that fails again: %q", got.raw)
	}
	w.does("stop", exits("", 2, "sh: x.sh: No such file or directory"))
	stop["stop_hook_active"] = false
	if got = w.claude("Stop", stop); !strings.Contains(got.why(), "a file of it seems to be missing") {
		t.Errorf("a missing script: %q", got.raw)
	}
}

func TestRequiredNeeds(t *testing.T) {
	w := newWorld(t, map[string]plugin{"bed": pre(t, "guard")})
	ref := key("bed") + "/hook/guard.sh"
	rule := w.rule("bed")
	rule.Required = []config.Required{required(ref)}
	rule.Required[0].Programs = []string{"sh", "no-such-program"}
	w.rules(rule)
	w.does("guard", "")
	got := w.claude("PreToolUse", bash("ls"))
	if got.decided() != deny || !strings.Contains(got.why(), `the program "no-such-program" is not on its PATH`) ||
		w.count("guard") != 0 {
		t.Errorf("a missing program: %d, %q", w.count("guard"), got.raw)
	}

	rule.Required[0].Programs, rule.Required[0].Answer = nil, config.AnswerExplicit
	w.rules(rule)
	for do, want := range map[string]string{
		"":                  "Beech: the hook PreToolUse:guard.sh of " + key("bed") + " failed: it gave no decision, and",
		says(allow, "fine"): "fine",
		says(deny, "frost"): "frost",
	} {
		w.does("guard", do)
		if got := w.claude("PreToolUse", bash("ls")); !strings.HasPrefix(got.why(), want) {
			t.Errorf("%q: %q", do, got.raw)
		}
	}
}

// A required hook is denied when a runtime that it names is older than the minimum, and a normal one runs.
func TestRequiredRuntime(t *testing.T) {
	w := newWorld(t, map[string]plugin{"bed": pre(t, "guard")})
	bin := testrepo.Dir(t)
	// Beech drops /tmp from PATH, and on Linux the folders of a test are there.
	other, err := os.MkdirTemp("/var/tmp", "beech-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(other); err != nil {
			t.Error(err)
		}
	})
	// A runtime that is started would leave this file.
	started := filepath.Join(w.home, "started")
	for _, dir := range []string{bin, other} {
		testrepo.Write(t, dir, map[string]string{"gardenrt": "#!/bin/sh\necho x >>" + started + "\n"})
		if err := os.Chmod(filepath.Join(dir, "gardenrt"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w.env[1] = "PATH=" + other + string(filepath.ListSeparator) + os.Getenv("PATH")
	links := config.RuntimeDir(w.beech)
	if err := os.MkdirAll(links, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(bin, "gardenrt"), filepath.Join(links, "gardenrt")); err != nil {
		t.Fatal(err)
	}
	rule := w.rule("bed")
	needs := w.rule("bed")
	needs.Required = []config.Required{required(key("bed") + "/hook/guard.sh")}
	needs.Required[0].Programs = []string{"gardenrt"}
	const old = `the program "gardenrt" has the version 1.9, below the minimum 2`
	const unread = `the version of the program "gardenrt" cannot be read, and the minimum is 2`
	check := func(name string, rule config.Rule, version, minimum, deniedFor string) {
		t.Helper()
		w.configure(config.Config{Rules: []config.Rule{rule}, Runtimes: map[string]config.Runtime{
			"gardenrt": {Path: filepath.Join(bin, "gardenrt"), Version: version, Minimum: minimum},
		}})
		w.does("guard", "")
		got := w.claude("PreToolUse", bash("ls"))
		if deniedFor == "" {
			if got.decided() != "" || w.count("guard") != 1 {
				t.Errorf("%s: %d runs, %q", name, w.count("guard"), got.raw)
			}
			return
		}
		if got.decided() != deny || !strings.Contains(got.why(), deniedFor) ||
			!strings.Contains(got.SystemMessage, deniedFor) || w.count("guard") != 0 {
			t.Errorf("%s: %d runs, %q", name, w.count("guard"), got.raw)
		}
	}
	check("too old", needs, "1.9", "2", old)
	check("new enough", needs, "2.0", "2", "")
	check("no minimum", needs, "1.9", "", "")
	check("a normal hook", rule, "1.9", "2", "")
	// The recorded program is gone, so another one on the PATH of the client would run.
	if err := os.Remove(filepath.Join(bin, "gardenrt")); err != nil {
		t.Fatal(err)
	}
	check("cannot be read", needs, "3", "2", unread)
	check("cannot be read, no minimum", needs, "3", "", "")
	if testrepo.Read(t, started) != "" {
		t.Error("a runtime was started to read its version")
	}
}

// A hook that names a runtime, as a Node hook does, starts with the registered one also when the client has no PATH.
func TestHookOfARuntimeWithAnEmptyPath(t *testing.T) {
	w := newWorld(t, map[string]plugin{"bed": hooked(t, map[string][]group{"PreToolUse": {
		{Hooks: []map[string]any{{"type": "command", "command": `gardenrt "${CLAUDE_PLUGIN_ROOT}/x.js"`}}},
	}})})
	runtime := filepath.Join(testrepo.Dir(t), "gardenrt")
	testrepo.Write(t, filepath.Dir(runtime), map[string]string{"gardenrt": "#!/bin/sh\necho x >>\"$HOME/ran\"\n"})
	if err := os.Chmod(runtime, 0o755); err != nil {
		t.Fatal(err)
	}
	links := config.RuntimeDir(w.beech)
	if err := os.MkdirAll(links, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(runtime, filepath.Join(links, "gardenrt")); err != nil {
		t.Fatal(err)
	}
	w.env[1] = "PATH="
	ran := filepath.Join(w.home, "ran")

	w.configure(config.Config{Rules: []config.Rule{w.rule("bed")}, Runtimes: map[string]config.Runtime{
		"gardenrt": {Path: runtime, Version: "2.0"},
	}})
	if got := w.claude("PreToolUse", bash("ls")); got.SystemMessage != "" || testrepo.Read(t, ran) != "x\n" {
		t.Errorf("registered: ran %q, %q", testrepo.Read(t, ran), got.raw)
	}

	// Without the runtime, nothing finds the program, and the person sees that the hook failed.
	if err := os.Remove(filepath.Join(links, "gardenrt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(ran); err != nil {
		t.Fatal(err)
	}
	w.configure(config.Config{Rules: []config.Rule{w.rule("bed")}})
	if got := w.claude("PreToolUse", bash("ls")); !strings.Contains(got.SystemMessage, "failed") ||
		testrepo.Read(t, ran) != "" {
		t.Errorf("not registered: ran %q, %q", testrepo.Read(t, ran), got.raw)
	}
}

// alive reports whether the process is still there.
func alive(t *testing.T, file string) (int, bool) {
	t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(testrepo.Read(t, file)))
	if err != nil {
		t.Fatal(err)
	}
	return pid, syscall.Kill(pid, 0) == nil
}

// gone waits until the process has ended, which the system does a moment after the signal.
func gone(t *testing.T, file string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		pid, there := alive(t, file)
		if !there {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the process %d is still there", pid)
		}
	}
}

func TestProcessesOfAHook(t *testing.T) {
	quick := with(command("quick"), map[string]any{"timeout": 1})
	w := newWorld(t, map[string]plugin{"bed": hooked(t, map[string][]group{
		"PreToolUse": {{Hooks: []map[string]any{quick}}},
	})})
	file := filepath.Join(w.home, "child")

	w.does("quick", "sleep 30 &\necho $! >\"$HOME/child\"\nwait")
	if got := w.claude("PreToolUse", bash("ls")); !strings.Contains(got.SystemMessage, "did not end") {
		t.Errorf("a time limit: %q", got.raw)
	}
	gone(t, file)

	// A service that a hook starts stays, also when it holds the output, and the answer does not wait for it.
	for _, redirect := range []string{">/dev/null 2>&1", ""} {
		if err := os.RemoveAll(file); err != nil {
			t.Fatal(err)
		}
		w.does("quick", "sleep 30 "+redirect+" &\necho $! >\"$HOME/child\"\n"+says(deny, "frost"))
		started := time.Now()
		got := w.claude("PreToolUse", bash("ls"))
		pid, there := alive(t, file)
		if got.why() != "frost" || !there || time.Since(started) > 20*time.Second {
			t.Errorf("a service (%q): there %v after %v, %q", redirect, there, time.Since(started), got.raw)
		}
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		gone(t, file)
	}
}
