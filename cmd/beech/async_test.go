package main

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/valksor/beech/internal/testrepo"
)

// queued is a garden with async hooks. Each run writes "<hook> <call> <worker> <process>" to the log, then does what
// "$HOME/do" says, and then writes "end <hook> <call>".
type queued struct {
	t                     *testing.T
	beech, home, dir, log string
}

// asyncMarket has the handlers per event of the package "bed". A handler is "<script>" or "<script> <members>".
func asyncMarket(t *testing.T, private bool, events map[string][]string) queued {
	t.Helper()
	beech := testrepo.Isolate(t)
	noRole(t)
	files := map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"bed","source":"./bed"}]}`,
	}
	var declared []string
	for event, handlers := range events {
		var list []string
		for _, handler := range handlers {
			name, members, _ := strings.Cut(handler, " ")
			// "exec" makes the worker the parent of the script.
			list = append(list, fmt.Sprintf(
				`{"type":"command","command":"exec sh \"${CLAUDE_PLUGIN_ROOT}/%s.sh\"","async":true%s}`, name, members))
			files["bed/"+name+".sh"] = `input=$(cat)
call=${input#*'"tool_use_id":"'}
call=${call%%'"'*}
printf '%s' "$input" >"$HOME/` + name + `.input"
echo "` + name + ` $call $PPID $$" >>"$HOME/log"
if [ -f "$HOME/do" ]; then . "$HOME/do"; fi
echo "end ` + name + ` $call" >>"$HOME/log"
`
		}
		declared = append(declared, fmt.Sprintf(`%q:[{"hooks":[%s]}]`, event, strings.Join(list, ",")))
	}
	files["bed/hooks/hooks.json"] = `{"hooks":{` + strings.Join(declared, ",") + `}}`
	if private {
		files["bed/skills/diary/SKILL.md"] = "---\ndescription: diary\ndisable-model-invocation: true\n---\nText.\n"
	}
	install(t, testrepo.New(t, files))
	q := queued{t: t, beech: beech, home: os.Getenv("HOME"), dir: testrepo.Dir(t)}
	q.log = filepath.Join(q.home, "log")
	q.rule(`"packages":["bed@garden"]`)
	// No worker may be left, and each one removes its queue at its end.
	t.Cleanup(func() {
		q.await("a worker that ends", func() bool { return len(q.queues()) == 0 })
		if t.Failed() {
			q.killAll()
		}
	})
	return q
}

// killAll ends what a failed test left: each worker and the group of each hook that the log names.
func (q queued) killAll() {
	for _, line := range q.lines() {
		words := strings.Fields(line)
		if len(words) != 4 {
			continue
		}
		worker, workerErr := strconv.Atoi(words[2])
		process, processErr := strconv.Atoi(words[3])
		if workerErr == nil && processErr == nil && worker > 1 && process > 1 {
			// reason: they are gone already in most cases
			_ = syscall.Kill(worker, syscall.SIGKILL)
			_ = syscall.Kill(-process, syscall.SIGKILL)
		}
	}
}

func (q queued) rule(members string) {
	q.t.Helper()
	testrepo.Write(q.t, q.beech, map[string]string{"config.json": fmt.Sprintf(
		`{"version":1,"rules":[{"name":"beds","directory":%q,%s}]}`, q.dir, members)})
}

// hook sends one event to "beech hook" and returns what it printed.
func (q queued) hook(event, session, call string) string {
	q.t.Helper()
	run := command(q.t, "hook", "claude-code")
	run.Dir = q.dir
	run.Stdin = strings.NewReader(fmt.Sprintf(`{"hook_event_name":%q,"session_id":%q,"cwd":%q,"tool_name":"Bash",`+
		`"tool_input":{"command":"ls"},"tool_use_id":%q}`, event, session, q.dir, call))
	out, err := run.CombinedOutput()
	if err != nil {
		q.t.Errorf("%v: %s", err, out)
	}
	return string(out)
}

func (q queued) does(snippet string) { testrepo.Write(q.t, q.home, map[string]string{"do": snippet}) }

// gate makes a FIFO. A hook that reads it waits until open.
func (q queued) gate(name string) (open func()) {
	q.t.Helper()
	path := filepath.Join(q.home, name)
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		q.t.Fatal(err)
	}
	return func() {
		q.t.Helper()
		var file *os.File
		q.await("a reader of "+name, func() bool {
			var err error
			file, err = os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
			return err == nil
		})
		if file != nil {
			if err := file.Close(); err != nil {
				q.t.Error(err)
			}
		}
	}
}

func (q queued) await(what string, done func() bool) {
	q.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			q.t.Errorf("no %s. The log:\n%s", what, testrepo.Read(q.t, q.log))
			return
		}
	}
}

func (q queued) lines() []string {
	text := strings.TrimSpace(testrepo.Read(q.t, q.log))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// awaitLine waits for a line of the log that starts with the words, and returns its other words.
func (q queued) awaitLine(start string) []string {
	q.t.Helper()
	var rest []string
	q.await("line "+start, func() bool {
		for _, line := range q.lines() {
			if after, ok := strings.CutPrefix(line, start+" "); ok || line == start {
				rest = strings.Fields(after)
				return true
			}
		}
		return false
	})
	return rest
}

// ran are "<hook> <call>" of each start, in order.
func (q queued) ran() []string {
	var result []string
	for _, line := range q.lines() {
		if words := strings.Fields(line); words[0] != "end" {
			result = append(result, words[0]+" "+words[1])
		}
	}
	return result
}

func (q queued) queues() []string {
	entries, err := os.ReadDir(filepath.Join(q.beech, "queue"))
	if err != nil {
		return nil
	}
	var result []string
	for _, entry := range entries {
		if entry.IsDir() {
			result = append(result, filepath.Join(q.beech, "queue", entry.Name()))
		}
	}
	return result
}

func (q queued) number(text string) int {
	q.t.Helper()
	number, err := strconv.Atoi(text)
	if err != nil {
		q.t.Fatal(err)
	}
	return number
}

func (q queued) awaitGone(process int) {
	q.t.Helper()
	q.await(fmt.Sprintf("end of the process %d", process), func() bool { return syscall.Kill(process, 0) != nil })
}

func TestAsyncHookRunsAfterTheAnswer(t *testing.T) {
	q := asyncMarket(t, false, map[string][]string{"PreToolUse": {"slow"}})
	open := q.gate("gate")
	q.does(`cat "$HOME/gate" >/dev/null; echo frost >&2; exit 2`)
	// The answer comes while the hook waits, so its deny has no effect.
	if got := q.hook("PreToolUse", "s1", "c1"); got != "" {
		t.Errorf("%q", got)
	}
	open()
	q.await("queue that is gone", func() bool { return len(q.queues()) == 0 })
	var event map[string]any
	if err := json.Unmarshal([]byte(testrepo.Read(t, filepath.Join(q.home, "slow.input"))), &event); err != nil {
		t.Fatal(err)
	}
	if event["hook_event_name"] != "PreToolUse" || event["session_id"] != "s1" || event["cwd"] != q.dir ||
		fmt.Sprint(event["tool_input"]) != "map[command:ls]" {
		t.Errorf("%v", event)
	}
}

func TestAsyncHooksKeepTheirOrder(t *testing.T) {
	q := asyncMarket(t, false, map[string][]string{"PostToolUse": {"first", "second"}})
	open := q.gate("gate")
	q.does(`case "$call $input" in c1*) case "$0" in */first.sh) cat "$HOME/gate" >/dev/null ;; esac ;; esac`)
	q.hook("PostToolUse", "s1", "c1")
	q.awaitLine("first c1")
	// Another session runs while the first one waits.
	q.hook("PostToolUse", "s2", "c2")
	q.awaitLine("end second c2")
	if got := q.ran(); !slices.Equal(got, []string{"first c1", "first c2", "second c2"}) {
		t.Errorf("%v", got)
	}
	open()
	q.awaitLine("end second c1")
	if got := q.lines(); index(got, "end first c1") > index(got, "second c1") {
		t.Errorf("%v", got)
	}
}

// index is the place of the line that starts with the words.
func index(lines []string, start string) int {
	return slices.IndexFunc(lines, func(line string) bool { return strings.HasPrefix(line, start) })
}

func TestFullQueueDropsTheNewHook(t *testing.T) {
	q := asyncMarket(t, false, map[string][]string{"PostToolUse": {"slow"}})
	open := q.gate("gate")
	q.does(`if [ "$call" = c0 ]; then cat "$HOME/gate" >/dev/null; fi`)
	q.hook("PostToolUse", "s1", "c0")
	q.awaitLine("slow c0")
	for i := 1; i <= 32; i++ {
		if got := q.hook("PostToolUse", "s1", fmt.Sprintf("c%d", i)); got != "" {
			t.Fatalf("%d: %s", i, got)
		}
	}
	got := q.hook("PostToolUse", "s1", "c33")
	if !strings.Contains(got, `"systemMessage"`) || !strings.Contains(got, "32 hooks of its package already wait") ||
		strings.Contains(got, "decision") {
		t.Errorf("%q", got)
	}
	open()
	q.await("queue that is gone", func() bool { return len(q.queues()) == 0 })
	var want []string
	for i := range 33 {
		want = append(want, fmt.Sprintf("slow c%d", i))
	}
	if got := q.ran(); !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
}

func TestOneWorkerForHooksAtTheSameTime(t *testing.T) {
	q := asyncMarket(t, false, map[string][]string{"PostToolUse": {"slow"}})
	open := q.gate("gate")
	q.does(`if mkdir "$HOME/once" 2>/dev/null; then cat "$HOME/gate" >/dev/null; fi`)
	const calls = 20
	done := make(chan struct{})
	for i := range calls {
		go func() {
			defer func() { done <- struct{}{} }()
			q.hook("PostToolUse", "s1", fmt.Sprintf("c%d", i))
		}()
	}
	for range calls {
		<-done
	}
	open()
	q.await("queue that is gone", func() bool { return len(q.queues()) == 0 })
	workers, seen := map[string]bool{}, map[string]bool{}
	for _, line := range q.lines() {
		if words := strings.Fields(line); words[0] != "end" {
			workers[words[2]], seen[words[1]] = true, true
		}
	}
	if len(workers) != 1 || len(seen) != calls || len(q.ran()) != calls {
		t.Errorf("%d workers, %d calls of %d: %v", len(workers), len(seen), len(q.ran()), q.lines())
	}
}

func TestNewWorkerAfterAKilledOne(t *testing.T) {
	for name, signal := range map[string]syscall.Signal{"killed": syscall.SIGKILL, "stopped": syscall.SIGTERM} {
		t.Run(name, func(t *testing.T) {
			q := asyncMarket(t, false, map[string][]string{"PostToolUse": {"slow"}})
			q.gate("gate")
			q.does(`if [ "$call" = c1 ]; then cat "$HOME/gate" >/dev/null; fi`)
			q.hook("PostToolUse", "s1", "c1")
			words := q.awaitLine("slow c1")
			worker, process := q.number(words[0]), q.number(words[1])
			q.hook("PostToolUse", "s1", "c2")
			q.hook("PostToolUse", "s1", "c3")
			if err := syscall.Kill(worker, signal); err != nil {
				t.Fatal(err)
			}
			q.awaitGone(worker)
			// A stop signal ends the running hook. A killed worker cannot, so the test ends its group.
			if signal == syscall.SIGKILL {
				if err := syscall.Kill(-process, syscall.SIGKILL); err != nil {
					t.Fatal(err)
				}
			}
			q.awaitGone(process)
			if got := q.ran(); len(got) != 1 {
				t.Fatalf("%v", got)
			}
			q.hook("PostToolUse", "s1", "c4")
			q.await("queue that is gone", func() bool { return len(q.queues()) == 0 })
			if got := q.ran(); !slices.Equal(got, []string{"slow c1", "slow c2", "slow c3", "slow c4"}) {
				t.Errorf("%v", got)
			}
		})
	}
}

func TestHookThatIsTurnedOffDoesNotRun(t *testing.T) {
	q := asyncMarket(t, false, map[string][]string{"PostToolUse": {"first", "second"}})
	open := q.gate("gate")
	q.gate("other")
	q.does(`case "$0 $call" in
*/first.sh\ c1) cat "$HOME/gate" >/dev/null ;;
*/first.sh\ c2) cat "$HOME/other" >/dev/null ;;
esac`)
	q.hook("PostToolUse", "s1", "c1")
	q.awaitLine("first c1")
	// The waiting one is turned off, and the running one stays on.
	q.rule(`"packages":["bed@garden"],"off":["bed@garden/hook/second.sh"]`)
	open()
	q.awaitLine("end first c1")
	q.await("queue that is gone", func() bool { return len(q.queues()) == 0 })
	if got := q.ran(); !slices.Equal(got, []string{"first c1"}) {
		t.Fatalf("%v", got)
	}

	q.rule(`"packages":["bed@garden"]`)
	q.hook("PostToolUse", "s1", "c2")
	process := q.number(q.awaitLine("first c2")[1])
	q.rule(`"off":["bed@garden"]`)
	q.awaitGone(process)
	q.await("queue that is gone", func() bool { return len(q.queues()) == 0 })
	if got := q.lines(); index(got, "end first c2") >= 0 || index(got, "second c2") >= 0 {
		t.Errorf("%v", got)
	}
}

func TestTimeLimitOfAnAsyncHook(t *testing.T) {
	q := asyncMarket(t, false, map[string][]string{"PostToolUse": {`slow ,"timeout":1`}})
	q.does(`sleep 30 & echo "child $!" >>"$HOME/log"; wait`)
	q.hook("PostToolUse", "s1", "c1")
	child := q.number(q.awaitLine("child")[0])
	q.awaitGone(child)
	q.await("queue that is gone", func() bool { return len(q.queues()) == 0 })
	if got := q.lines(); index(got, "end slow") >= 0 {
		t.Errorf("%v", got)
	}
}

func TestAsyncHookAndThePrivacyRule(t *testing.T) {
	q := asyncMarket(t, true, map[string][]string{"PreToolUse": {"slow"}})
	q.hook("PreToolUse", "s1", "c1")
	// Nothing is queued, so there is nothing to wait for.
	if len(q.queues()) != 0 || q.lines() != nil {
		t.Errorf("%v %v", q.queues(), q.lines())
	}
	q.rule(`"packages":["bed@garden"],"items":["bed@garden/hook/slow.sh"]`)
	q.hook("PreToolUse", "s1", "c2")
	q.awaitLine("end slow c2")
}

func TestHookWorkerTakesOnlyAQueue(t *testing.T) {
	beech := testrepo.Isolate(t)
	folder := filepath.Join(beech, "queue", strings.Repeat("a", 32))
	testrepo.Write(t, folder, map[string]string{"worker": "", "00000000000000000001": "{}"})
	for _, given := range []string{
		beech, filepath.Join(beech, "queue"), t.TempDir(), folder + "/", filepath.Join(beech, "queue", "..", "queue"),
	} {
		output, err := plain(t, "", "hook-worker", given)
		if exitCodeOf(err) != 1 || !strings.Contains(output, "is not a queue") {
			t.Errorf("%s: %v: %s", given, err, output)
		}
	}
	// A person has no lock to give.
	output, err := plain(t, "", "hook-worker", folder)
	if exitCodeOf(err) != 1 || !strings.Contains(output, "only beech hook starts the worker") {
		t.Errorf("%v: %s", err, output)
	}
	if testrepo.Read(t, filepath.Join(folder, "00000000000000000001")) != "{}" {
		t.Error("the entry is gone")
	}
	if output, err := plain(t, "", "other"); err == nil || strings.Contains(output, "hook-worker") {
		t.Errorf("the worker is internal: %s", output)
	}
}
