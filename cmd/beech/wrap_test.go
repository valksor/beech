package main

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/testrepo"
)

// wrapWorld is a project whose hooks a person switched on, a package "seeds", and the shell wrapper.
type wrapWorld struct {
	beech, home, dir, script string
}

// plainHook is a project hook with several lines, quotes, the end mark and a fixed plugin path.
const plainHook = `printf '%s\n' "$CLAUDE_CONFIG_DIR" 'its "quoted"'
printf '%s\n' "beech-wrap end"
# beech-wrap end
cat ~/.claude/plugins/marketplaces/garden/seeds/note`

// counting is a project hook that counts its runs and fails.
const counting = `printf x >>"$HOME/count"; exit 3`

func newWrapWorld(t *testing.T, limit string) wrapWorld {
	t.Helper()
	beech, home := isolate(t)
	w := wrapWorld{beech: beech, home: home, dir: testrepo.Dir(t)}
	install(t, testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name": "garden", "plugins": [{"name": "seeds", "source": "./seeds"}]}`,
		"seeds/note":                      "planted\n",
		"seeds/skills/sow/SKILL.md":       "---\ndescription: sow\n---\nText.\n",
	}))
	testrepo.Write(t, beech, map[string]string{"config.json": fmt.Sprintf(
		`{"version":1,"rules":[{"name":"beds","directory":%q,"packages":["seeds@garden"]}],`+
			`"projects":[{"directory":%q,"hooks":"on"}]}`, w.dir, w.dir)})
	w.hooks(t, plainHook, counting)

	before := connect.WrapperLimit
	connect.WrapperLimit = limit
	t.Cleanup(func() { connect.WrapperLimit = before })
	if err := connect.WriteWrapper(beech); err != nil {
		t.Fatal(err)
	}
	w.script = testrepo.Read(t, connect.WrapperFile(beech))
	return w
}

func (w wrapWorld) hooks(t *testing.T, commands ...string) {
	t.Helper()
	var handlers []string
	for _, command := range commands {
		text, err := json.Marshal(command)
		if err != nil {
			t.Fatal(err)
		}
		handlers = append(handlers, fmt.Sprintf(`{"type":"command","command":%s}`, text))
	}
	testrepo.Write(t, w.dir, map[string]string{".claude/settings.json": `{"hooks":{"PreToolUse":[{"hooks":[` +
		strings.Join(handlers, ",") + `]}]}}`})
}

// env is all that a command of the client gets, so that two runs can be compared.
func (w wrapWorld) env(extra ...string) []string {
	return append([]string{
		"HOME=" + w.home, "PATH=/usr/bin:/bin", "BEECH_HOME=" + w.beech, "CLAUDE_PROJECT_DIR=" + w.dir,
		runAsMain + "=1", "GORACE=atexit_sleep_ms=0", "SEED=a b 'c' \"d\" $e",
	}, extra...)
}

type ran struct {
	stdout, stderr string
	code           int
	signal         syscall.Signal
}

func (w wrapWorld) start(t *testing.T, env []string, input string, words ...string) ran {
	t.Helper()
	command := exec.Command(words[0], words[1:]...)
	command.Env, command.Dir = env, w.dir
	command.Stdin = strings.NewReader(input)
	var stdout, stderr strings.Builder
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	result := ran{stdout: stdout.String(), stderr: stderr.String(), code: command.ProcessState.ExitCode()}
	if status, ok := command.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		result.signal = status.Signal()
	}
	return result
}

// wrapperShells run the wrapper: as Claude Code starts it, and in each shell that it must work with.
func wrapperShells(t *testing.T, beech string) [][]string {
	t.Helper()
	file := connect.WrapperFile(beech)
	result := [][]string{{file}}
	if _, err := os.Stat("/bin/dash"); err == nil {
		result = append(result, []string{"/bin/dash", file})
	}
	return result
}

func TestWrapperGivesAProjectHookThePlugins(t *testing.T) {
	w := newWrapWorld(t, "20")
	for _, shell := range wrapperShells(t, w.beech) {
		got := w.start(t, w.env(), "", append(shell, plainHook)...)
		lines := strings.Split(got.stdout, "\n")
		if got.code != 0 || len(lines) < 4 || !strings.HasPrefix(lines[0], filepath.Join(w.beech, "claude")+"/") ||
			strings.Join(lines[1:], "\n") != `its "quoted"`+"\nbeech-wrap end\nplanted\n" {
			t.Errorf("%v: %+v", shell, got)
		}
	}
	// The same text without the switch gets nothing.
	testrepo.Write(t, w.beech, map[string]string{"config.json": `{"version":1}`})
	got := w.start(t, w.env(), "", connect.WrapperFile(w.beech), plainHook)
	if got.code == 0 || !strings.HasPrefix(got.stdout, "\n") {
		t.Errorf("without the switch: %+v", got)
	}
}

func TestWrapperRunsAllElseUnchanged(t *testing.T) {
	w := newWrapWorld(t, "20")
	commands := map[string]string{
		"a Bash call":   `source /dev/null/shell-snapshots/none 2>/dev/null; printf '%s|' "a  b" "$SEED"; /bin/cat; exit 4`,
		"a server":      `/bin/cat; printf '%s\n' "$SEED" >&2`,
		"a hook":        `sh "${CLAUDE_PLUGIN_ROOT}/h.sh" 2>/dev/null; /bin/pwd; exit 7`,
		"the variables": `/usr/bin/env | /usr/bin/sort | /usr/bin/grep -v '^_='`,
		"a signal":      `printf before; kill -TERM $$; printf after`,
		"a near copy":   counting + " ",
	}
	extra := map[string][]string{"a Bash call": {"SHELL=/bin/bash"}}
	for name, command := range commands {
		env := w.env(extra[name]...)
		shell := "/bin/sh"
		if name == "a Bash call" {
			shell = "/bin/bash"
		}
		want := w.start(t, env, "in\nput\n", shell, "-c", command)
		for _, wrapper := range wrapperShells(t, w.beech) {
			if len(wrapper) > 1 && name == "the variables" {
				continue // reason: another first shell counts its own level
			}
			if got := w.start(t, env, "in\nput\n", append(wrapper, command)...); got != want {
				t.Errorf("%s by %v:\n got %+v\nwant %+v", name, wrapper, got, want)
			}
		}
	}
	// Without a project, not even a hook command changes.
	env := w.env()
	env[3] = "CLAUDE_PROJECT_DIR="
	got := w.start(t, env, "", connect.WrapperFile(w.beech), plainHook)
	if !strings.HasPrefix(got.stdout, "\n") {
		t.Errorf("no project: %+v", got)
	}
}

func TestWrapperRunsTheCommandOnce(t *testing.T) {
	w := newWrapWorld(t, "0.3")
	answer := `printf 'config %s\n' /nowhere`
	for name, standIn := range map[string]string{
		"healthy":            "",
		"missing":            "/nowhere/beech",
		"crashing":           "exit 2",
		"killed":             "kill -9 $$",
		"hanging":            "exec /bin/sleep 30",
		"slow":               answer + "; exec /bin/sleep 30",
		"invalid":            "printf 'garbage\\n'",
		"no end mark":        answer,
		"an unknown line":    answer + "; printf 'other x\\nbeech-wrap end\\n'",
		"a failed answer":    answer + "; printf 'beech-wrap end\\n'; exit 1",
		"an empty answer":    "exit 0",
		"reads nothing":      "exec /bin/sleep 30",
		"the word unchanged": "printf 'unchanged\\n'",
	} {
		script := w.script
		if standIn != "" {
			program := standIn
			if !strings.HasPrefix(standIn, "/nowhere") {
				program = filepath.Join(t.TempDir(), "beech")
				if err := os.WriteFile(program, []byte("#!/bin/sh\n"+standIn+"\n"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			_, after, _ := strings.Cut(w.script, "\nbeech_home=")
			script = "#!/bin/sh\nbeech_program=" + program + "\nbeech_home=" + after
		}
		if err := os.WriteFile(connect.WrapperFile(w.beech), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, shell := range wrapperShells(t, w.beech) {
			if err := os.RemoveAll(filepath.Join(w.home, "count")); err != nil {
				t.Fatal(err)
			}
			got := w.start(t, w.env(), "", append(shell, counting)...)
			if count := testrepo.Read(t, filepath.Join(w.home, "count")); got.code != 3 || count != "x" || got.stderr != "" {
				t.Errorf("%s by %v: %+v, runs %q", name, shell, got, count)
			}
		}
	}
}

func TestWrapPlanAnswersOnlyForApprovedHooks(t *testing.T) {
	w := newWrapWorld(t, "20")
	answer := func(command string) string {
		t.Helper()
		got := w.start(t, w.env(), command, os.Args[0], wrapCommand)
		if got.code != 0 {
			t.Fatalf("%+v", got)
		}
		return got.stdout
	}
	if got := answer(counting); !strings.HasPrefix(got, "config "+w.beech+"/claude/") ||
		!strings.HasSuffix(got, "\nbeech-wrap end\n") || strings.Contains(got, "command ") {
		t.Errorf("a command without fixed paths: %q", got)
	}
	if got := answer(plainHook); !strings.Contains(got, "\ncommand printf ") || !strings.Contains(got, w.beech+"/store/") {
		t.Errorf("a fixed path is changed: %q", got)
	}
	if got := answer("rm -rf x"); got != unchanged {
		t.Errorf("no hook: %q", got)
	}
	// With "pinned", a hook that waits for its approval gets nothing.
	testrepo.Write(t, w.beech, map[string]string{"config.json": fmt.Sprintf(
		`{"version":1,"projects":[{"directory":%q,"hooks":"pinned","pinned":{}}]}`, w.dir)})
	if got := answer(counting); got != unchanged {
		t.Errorf("not approved: %q", got)
	}
}
