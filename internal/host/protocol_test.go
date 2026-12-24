package host

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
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
		`{`:                                     {nil, codeBadRequest},
		`[1]`:                                   {nil, codeBadRequest},
		`null`:                                  {nil, codeBadRequest},
		`{"method":"hello"}`:                    {nil, codeBadRequest},
		`{"id":{},"method":"hello"}`:            {nil, codeBadRequest},
		`{"id":1,"id":2,"method":"hello"}`:      {nil, codeBadRequest},
		`{"id":1,"method":"hello","extra":1}`:   {1.0, codeBadRequest},
		`{"id":"a","method":7}`:                 {"a", codeBadRequest},
		`{"id":2,"method":"nothing"}`:           {2.0, codeUnknownMethod},
		`{"id":3,"method":"command"}`:           {3.0, codeNotSupported},
		`{"id":4,"method":"status"}`:            {4.0, codeNotSupported},
		`{"id":5,"method":"login"}`:             {5.0, codeNotSupported},
		`{"id":6,"method":"open"}`:              {6.0, codeNotSupported},
		`{"id":7,"method":"hook","params":[]}`:  {7.0, codeBadRequest},
		`{"id":8,"method":"cancel","params":1}`: {8.0, codeBadRequest},
		`{"id":9,"method":"cancel"}`:            {9.0, codeBadRequest},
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

// gone reports whether the process has ended.
func gone(pid int) bool { return syscall.Kill(pid, 0) != nil }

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
