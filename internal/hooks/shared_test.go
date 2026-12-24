package hooks

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/testrepo"
)

// held makes a hook wait until the test releases it.
const held = `while [ ! -f "$HOME/release" ]; do sleep 0.01; done; `

func (w *world) release() { testrepo.Write(w.t, w.home, map[string]string{"release": ""}) }

// started waits until the hook has run that often.
func (w *world) started(name string, runs int) {
	w.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); w.count(name) < runs; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			w.t.Fatalf("%s did not start", name)
		}
	}
}

// waiting sets how long the entry of a client waits for the host.
func waiting(t *testing.T, limit time.Duration) {
	t.Helper()
	wait, look := hostWait, hostLook
	hostWait, hostLook = limit, time.Millisecond
	t.Cleanup(func() { hostWait, hostLook = wait, look })
}

func guarded(t *testing.T) *world {
	t.Helper()
	return newWorld(t, map[string]plugin{"beds": hooked(t, map[string][]group{
		"PreToolUse": {on("Bash", "guard")}, "PostToolUse": {on("Bash", "note")},
	})})
}

func TestOneCallTwoSenders(t *testing.T) {
	w := guarded(t)
	handle, _ := w.stored(session.Session{ID: "spring"})
	ctx := context.Background()
	entry := func(call map[string]any) reply {
		t.Helper()
		got, err := w.client(ctx, handle, "PreToolUse", call)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	call := func(id, line string) map[string]any {
		return map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": line}, "tool_use_id": id}
	}
	runs := func(name string, want int, what string) {
		t.Helper()
		if got := w.count(name); got != want {
			t.Errorf("%s: %s ran %d times, want %d", what, name, got, want)
		}
	}

	w.does("guard", says("deny", "no"))
	if got := entry(call("1", "ls")); got.decided() != deny {
		t.Errorf("only the entry: %q", got.raw)
	}
	runs("guard", 1, "only the entry")

	w.does("guard", says("deny", "no"))
	if got := w.host(handle, "PreToolUse", call("2", "ls")); got.Decision != deny {
		t.Errorf("only the host: %+v", got)
	}
	runs("guard", 1, "only the host")

	w.does("guard", says("deny", "no"))
	first := entry(call("3", "ls"))
	second := w.host(handle, "PreToolUse", call("3", "ls"))
	if first.decided() != deny || second.Decision != deny || second.Reason != "no" || len(second.Hooks) != 1 {
		t.Errorf("entry, then host: %q %+v", first.raw, second)
	}
	runs("guard", 1, "entry, then host")

	w.does("guard", says("deny", "no"))
	second = w.host(handle, "PreToolUse", call("4", "ls"))
	first = entry(call("4", "ls"))
	if first.decided() != deny || first.why() != "no" || second.Decision != deny {
		t.Errorf("host, then entry: %q %+v", first.raw, second)
	}
	runs("guard", 1, "host, then entry")

	// The same ID with another input or directory is another call.
	w.does("guard", "")
	w.host(handle, "PreToolUse", call("5", "ls"))
	entry(call("5", "rm"))
	runs("guard", 2, "another input")
	other := call("5", "rm")
	other["cwd"] = filepath.Dir(w.dir)
	entry(other)
	runs("guard", 3, "another directory")

	// The input that the first answer changed is the same call.
	w.does("guard", changes("ls -a"))
	entry(call("6", "ls"))
	if got := w.host(handle, "PreToolUse", call("6", "ls -a")); string(got.Input) != `{"command":"ls -a"}` {
		t.Errorf("final input: %+v", got)
	}
	runs("guard", 1, "final input")

	w.does("note", "")
	w.host(handle, "PostToolUse", call("7", "ls"))
	if _, err := w.client(ctx, handle, "PostToolUse", call("7", "ls")); err != nil {
		t.Fatal(err)
	}
	runs("note", 1, "after the call")

	// Without a session or without a call ID, each sender runs the hooks.
	w.does("guard", "")
	for range 2 {
		if _, err := w.client(ctx, "none-such", "PreToolUse", call("8", "ls")); err != nil {
			t.Fatal(err)
		}
		w.host(handle, "PreToolUse", bashWithoutID("ls"))
	}
	runs("guard", 4, "no shared call")
}

func bashWithoutID(line string) map[string]any {
	return map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": line}}
}

func TestSendersAtTheSameTime(t *testing.T) {
	w := guarded(t)
	handle, _ := w.stored(session.Session{})
	w.does("guard", held+says("deny", "no"))
	decisions := make(chan string, 2)
	go func() {
		got, err := w.client(context.Background(), handle, "PreToolUse", bash("ls"))
		if err != nil {
			t.Error(err)
		}
		decisions <- got.decided()
	}()
	go func() {
		got, err := w.sends(context.Background(), handle, "PreToolUse", bash("ls"))
		if err != nil {
			t.Error(err)
		}
		decisions <- got.Decision
	}()
	w.started("guard", 1)
	w.release()
	for range 2 {
		if got := <-decisions; got != deny {
			t.Errorf("decision: %q", got)
		}
	}
	if got := w.count("guard"); got != 1 {
		t.Errorf("ran %d times", got)
	}
}

func TestStoppedSenderLeavesNoAnswer(t *testing.T) {
	w := guarded(t)
	handle, folder := w.stored(session.Session{})
	w.does("guard", held+says("deny", "no"))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = w.client(ctx, handle, "PreToolUse", bash("ls")) // reason: a stopped run can also give an error
	}()
	w.started("guard", 1)
	cancel()
	<-done
	if found, err := filepath.Glob(filepath.Join(folder, "calls", "*.json")); err != nil || len(found) != 0 {
		t.Errorf("stored: %v %v", found, err)
	}
	w.release()
	if got := w.host(handle, "PreToolUse", bash("ls")); got.Decision != deny || w.count("guard") != 2 {
		t.Errorf("the second sender: %+v, runs %d", got, w.count("guard"))
	}
	stored, err := filepath.Glob(filepath.Join(folder, "calls", "*.json"))
	if err != nil || len(stored) != 1 {
		t.Fatal(stored, err)
	}
	info, err := os.Stat(stored[0])
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode: %v %v", info.Mode(), err)
	}
	if strings.Contains(testrepo.Read(t, stored[0]), handle) {
		t.Error("the handle is in the stored answer")
	}
}

func TestAskWithTwoSenders(t *testing.T) {
	w := guarded(t)
	person := session.Session{Person: true, Events: []string{"PreToolUse"}, Tools: []string{"Bash"}}
	handle, _ := w.stored(person)
	nobody := person
	nobody.Person = false
	unasked, _ := w.stored(nobody)
	otherTools := person
	otherTools.Tools = []string{"Write"}
	elsewhere, _ := w.stored(otherTools)
	ctx := context.Background()
	call := func(id string) map[string]any {
		return map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "ls"}, "tool_use_id": id}
	}
	entry := func(handle, id string) string {
		t.Helper()
		got, err := w.client(ctx, handle, "PreToolUse", call(id))
		if err != nil {
			t.Error(err)
		}
		return got.decided()
	}
	w.does("guard", says("ask", "really?"))

	// The host has the question, so the entry has no opinion.
	waiting(t, 30*time.Second)
	if got := w.host(handle, "PreToolUse", call("1")); got.Decision != ask {
		t.Errorf("host: %+v", got)
	}
	if got := entry(handle, "1"); got != "" {
		t.Errorf("entry after the host: %q", got)
	}

	// The entry is first, and waits for the host to take it.
	first := make(chan string, 1)
	go func() { first <- entry(handle, "2") }()
	w.started("guard", 2)
	if got := w.host(handle, "PreToolUse", call("2")); got.Decision != ask {
		t.Errorf("host: %+v", got)
	}
	if got := <-first; got != "" {
		t.Errorf("entry before the host: %q", got)
	}

	// Nobody can ask: the host never sends it, has no person, or does not name the tool.
	waiting(t, 50*time.Millisecond)
	for name, used := range map[string]string{"3": handle, "4": unasked, "5": elsewhere} {
		if got := entry(used, name); got != deny {
			t.Errorf("call %s: %q", name, got)
		}
	}
	// A host that asks late gets the same answer, without a second run.
	runs := w.count("guard")
	if got := w.host(handle, "PreToolUse", call("3")); got.Decision != ask || w.count("guard") != runs {
		t.Errorf("late: %+v", got)
	}
}
