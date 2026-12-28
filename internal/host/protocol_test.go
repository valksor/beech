package host

import (
	"maps"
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

func TestHello(t *testing.T) {
	newWorld(t)
	c := silent(t)
	for _, method := range []string{"session", "catalog", "hook", "command", "nothing"} {
		if got := c.ask(method, `{}`); got.code() != codeNoHello {
			t.Errorf("%s before hello: %s", method, got.raw)
		}
	}
	got := c.ask("hello", `{"version":2}`)
	if got.code() != codeVersion || quoted(t, got.Error.Data) != `{"supported":[1]}` {
		t.Errorf("another version: %s", got.raw)
	}
	if got := c.ask("catalog", `{}`); got.code() != codeNoHello {
		t.Errorf("after a refused hello: %s", got.raw)
	}
	result := c.call("hello", `{"version":1,"host":{"name":"h","version":"1"}}`)
	if result["version"] != float64(1) || result["limits"].(map[string]any)["line_bytes"] != float64(16<<20) {
		t.Errorf("%v", result)
	}
}

func TestLinesThatAreRefused(t *testing.T) {
	newWorld(t)
	c := dial(t)
	for line, want := range map[string]struct {
		id   any
		code string
	}{
		`{`:                                      {nil, codeBadRequest},
		`[1]`:                                    {nil, codeBadRequest},
		`null`:                                   {nil, codeBadRequest},
		`{"method":"hello"}`:                     {nil, codeBadRequest},
		`{"id":{},"method":"hello"}`:             {nil, codeBadRequest},
		`{"id":1,"id":2,"method":"hello"}`:       {nil, codeBadRequest},
		`{"id":1,"method":"hello","extra":1}`:    {1.0, codeBadRequest},
		`{"id":"a","method":7}`:                  {"a", codeBadRequest},
		`{"id":2,"method":"nothing"}`:            {2.0, codeUnknownMethod},
		`{"id":4,"method":"status","params":[]}`: {4.0, codeBadRequest},
		`{"id":5,"method":"login"}`:              {5.0, codeBadRequest},
		`{"id":6,"method":"open"}`:               {6.0, codeBadRequest},
		`{"id":7,"method":"hook","params":[]}`:   {7.0, codeBadRequest},
		`{"id":8,"method":"cancel","params":1}`:  {8.0, codeBadRequest},
		`{"id":9,"method":"cancel"}`:             {9.0, codeBadRequest},
		// A host can approve nothing.
		`{"id":11,"method":"approve"}`: {11.0, codeUnknownMethod},
		`{"id":12,"method":"grant"}`:   {12.0, codeUnknownMethod},
		`{"id":13,"method":"install"}`: {13.0, codeUnknownMethod},
	} {
		c.write(line)
		got := c.read()
		if got.ID != want.id || got.code() != want.code {
			t.Errorf("%s: %s", line, got.raw)
		}
	}
	c.write("")
	c.write(`{"id":10,"method":"catalog","params":{"` + strings.Repeat("x", lineLimit) + `":1}}`)
	if got := c.read(); got.ID != nil || got.code() != codeTooLarge {
		t.Errorf("a long line: %.200s", got.raw)
	}
	// The connection works after it.
	c.call("hello", `{"version":1}`)
}

// A method that approves a package, or that returns a link to the pages, must not appear unseen.
func TestTheMethodsOfAHost(t *testing.T) {
	want := []string{"catalog", "command", "hook", "login", "open", "session", "status"}
	if got := slices.Sorted(maps.Keys(methods)); !slices.Equal(got, want) {
		t.Errorf("a host has the methods %q. Check that a new one approves nothing and returns no link", got)
	}
}

// Two events that are open at once get their own answers, in whatever order they end.
func TestTwoOpenEventsGetTheirOwnAnswers(t *testing.T) {
	w := newWorld(t)
	c := dial(t)
	s := w.session(c, "")
	event := func(command string) string {
		return s.of(`,"event":"PreToolUse","tool":"Bash","input":{"command":"` + command + `"}`)
	}
	// The guard denies "rm -rf". The named call waits, so that the other one answers first.
	for _, test := range []struct{ waits, first, second string }{
		{waits: "rm -rf", first: "none", second: "deny"},
		{waits: "ls", first: "deny", second: "none"},
	} {
		for _, name := range []string{"release", "waiting"} {
			if err := os.RemoveAll(filepath.Join(w.home, name)); err != nil {
				t.Fatal(err)
			}
		}
		w.does("guard", `case "$input" in *'"`+test.waits+`"'*) echo >>"$HOME/waiting"
while [ ! -f "$HOME/release" ]; do sleep 0.01; done;; esac`)
		other := map[string]string{"rm -rf": "ls", "ls": "rm -rf"}[test.waits]
		waiting := c.send("hook", event(test.waits))
		w.wait("waiting")
		answering := c.send("hook", event(other))
		got := c.read()
		if got.ID != float64(answering) || got.Result["decision"] != test.first {
			t.Errorf("%s waits, the other: %s", test.waits, got.raw)
		}
		testrepo.Write(t, w.home, map[string]string{"release": ""})
		got = c.read()
		if got.ID != float64(waiting) || got.Result["decision"] != test.second {
			t.Errorf("%s waits, itself: %s", test.waits, got.raw)
		}
	}
}

// gone reports whether the process has ended. The shell of a hook is not a child of Beech, so the system clears it away,
// a moment after its end.
func gone(pid int) bool {
	for deadline := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			return false
		}
	}
	return true
}

// sleeps makes the guard write its process ID and then wait for the file "release".
const sleeps = `echo $$ >"$HOME/pid"; while [ ! -f "$HOME/release" ]; do sleep 0.01; done`

func TestRequestsAtTheSameTimeAndCancel(t *testing.T) {
	w := newWorld(t)
	c := dial(t)
	s := w.session(c, "")
	w.does("guard", sleeps)
	event := s.of(`,"event":"PreToolUse","tool":"Bash","input":{"command":"ls"},"call_id":"1"`)
	slow := c.send("hook", event)
	pid, err := strconv.Atoi(w.wait("pid"))
	if err != nil {
		t.Fatal(err)
	}
	c.write(`{"id":` + strconv.Itoa(slow) + `,"method":"catalog","params":` + s.of("") + `}`)
	if got := c.read(); got.code() != codeBadRequest {
		t.Errorf("the ID of a running request: %s", got.raw)
	}
	// The second request does not wait for the first.
	if got := c.ask("catalog", s.of("")); got.Error != nil {
		t.Errorf("%s", got.raw)
	}
	if got := c.call("cancel", `{"id":999}`); got["cancelled"] != false {
		t.Errorf("%v", got)
	}
	cancel := c.send("cancel", `{"id":`+strconv.Itoa(slow)+`}`)
	answers := map[any]answered{}
	for range 2 {
		got := c.read()
		answers[got.ID] = got
	}
	if answers[float64(cancel)].Result["cancelled"] != true || answers[float64(slow)].code() != codeCancelled {
		t.Errorf("%s %s", answers[float64(cancel)].raw, answers[float64(slow)].raw)
	}
	if !gone(pid) {
		t.Errorf("the program %d runs after the answer", pid)
	}
}

func TestEndOfInputEndsThePrograms(t *testing.T) {
	w := newWorld(t)
	c := dial(t)
	s := w.session(c, "")
	w.does("guard", sleeps)
	c.send("hook", s.of(`,"event":"PreToolUse","tool":"Bash","input":{"command":"ls"}`))
	pid, err := strconv.Atoi(w.wait("pid"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.in.Close(); err != nil {
		t.Fatal(err)
	}
	var last []string
	for text := range c.answers {
		last = append(last, text)
	}
	select {
	case err := <-c.ended:
		c.ended <- err
	case <-time.After(30 * time.Second):
		t.Fatal("Run does not end")
	}
	if !gone(pid) || !slices.ContainsFunc(last, func(text string) bool { return strings.Contains(text, codeCancelled) }) {
		t.Errorf("gone %t, answers %q", gone(pid), last)
	}
	if _, err := os.Stat(w.beech); err != nil {
		t.Error(err)
	}
}
