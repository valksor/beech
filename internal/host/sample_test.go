package host

import (
	"bufio"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/valksor/beech/internal/testrepo"
)

// sample is a host as docs/hosts.md describes it: it runs a tool call only after a valid answer that allows it.
type sample struct {
	process *exec.Cmd
	in      io.WriteCloser
	lines   chan string
	// wait is how long it waits for an answer, at most the "hook_seconds" of Beech.
	wait   time.Duration
	next   int
	handle string
	// failed is why it cannot ask Beech at all.
	failed error
}

// startSample starts "beech host" and makes a session of the directory.
func startSample(t *testing.T, directory string, wait time.Duration, program string, args ...string) *sample {
	t.Helper()
	s := &sample{wait: wait, lines: make(chan string, 10), process: exec.Command(program, args...)}
	in, err := s.process.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.process.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if s.failed = s.process.Start(); s.failed != nil {
		return s
	}
	s.in = in
	go func() {
		defer close(s.lines)
		reader := bufio.NewReader(out)
		for {
			text, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			s.lines <- text
		}
	}()
	t.Cleanup(func() {
		_ = s.process.Process.Kill() // reason: it can have ended
		_ = s.process.Wait()         // reason: the kill is its error
	})
	greeting, err := s.ask("hello", map[string]any{"version": 1})
	switch {
	case err != nil:
		s.failed = err
	case greeting["version"] != float64(1):
		s.failed = errors.New("another version of the protocol")
	default:
		made, err := s.ask("session", map[string]any{"action": "new", "directory": directory})
		s.handle, _ = made["handle"].(string)
		s.failed = err
	}
	return s
}

// ask sends one request, and takes only its own answer with a result.
func (s *sample) ask(method string, params any) (map[string]any, error) {
	s.next++
	data, err := json.Marshal(map[string]any{"id": s.next, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	if _, err := s.in.Write(append(data, '\n')); err != nil {
		return nil, err
	}
	select {
	case text, open := <-s.lines:
		var got struct {
			ID     int            `json:"id"`
			Result map[string]any `json:"result"`
		}
		if !open {
			return nil, errors.New("beech host ended")
		}
		if err := json.Unmarshal([]byte(text), &got); err != nil || got.ID != s.next || got.Result == nil {
			return nil, errors.New("no valid answer: " + strconv.Quote(text))
		}
		return got.Result, nil
	case <-time.After(s.wait):
		return nil, errors.New("no answer in time")
	}
}

// mayRun is the one rule of a host: refuse the call if Beech does not give a valid answer.
func (s *sample) mayRun(command string) bool {
	if s.failed != nil {
		return false
	}
	answer, err := s.ask("hook", map[string]any{
		"handle": s.handle, "event": "PreToolUse", "tool": "Bash", "input": map[string]any{"command": command},
	})
	if err != nil {
		s.failed = err
		return false
	}
	return (answer["decision"] == "allow" || answer["decision"] == "none") && answer["end_turn"] == false
}

func TestTheHostThatMustRefuse(t *testing.T) {
	w := newWorld(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	real := func() *sample { return startSample(t, w.dir, time.Minute, self, hostWord) }
	// fake is a "beech host" that does the last step after "hello" and "session".
	fake := func(version, last string, wait time.Duration) *sample {
		t.Helper()
		script := filepath.Join(testrepo.Dir(t), "host")
		testrepo.Write(t, filepath.Dir(script), map[string]string{"host": `read line
echo '{"id":1,"result":{"version":` + version + `}}'
read line
echo '{"id":2,"result":{"handle":"bs_x"}}'
read line
` + last + "\n"})
		return startSample(t, w.dir, wait, "/bin/sh", script)
	}

	works := real()
	if !works.mayRun("ls beds") || works.mayRun("rm -rf beds") || works.failed != nil {
		t.Fatalf("a host that works: %v", works.failed)
	}
	allows := `echo '{"id":3,"result":{"decision":"none","end_turn":false}}'`
	if !fake("1", allows, time.Minute).mayRun("ls") {
		t.Fatal("the fake does not work, so it proves nothing")
	}

	killed := real()
	if err := killed.process.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	for name, host := range map[string]*sample{
		"missing":          startSample(t, w.dir, time.Minute, filepath.Join(w.dir, "absent")),
		"slow":             fake("1", "exec sleep 60", 200*time.Millisecond),
		"ends in the call": fake("1", "exit 0", time.Minute),
		"another version":  fake("2", allows, time.Minute),
		"another id":       fake("1", `echo '{"id":9,"result":{"decision":"none","end_turn":false}}'`, time.Minute),
		"an error":         fake("1", `echo '{"id":3,"error":{"code":"internal","message":"x"}}'`, time.Minute),
		"no JSON":          fake("1", `echo 'fine'`, time.Minute),
		"killed before":    killed,
	} {
		if host.mayRun("ls") {
			t.Errorf("%s: the call may run", name)
		}
	}

	// Killed while a hook runs.
	during := real()
	w.does("guard", sleeps)
	allowed := make(chan bool)
	go func() { allowed <- during.mayRun("ls") }()
	pid, err := strconv.Atoi(w.wait("pid"))
	if err != nil {
		t.Fatal(err)
	}
	if err := during.process.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if <-allowed {
		t.Error("killed in the call: the call may run")
	}
	// Nothing ends the hook of a host that was killed this way, so the test does.
	testrepo.Write(t, w.home, map[string]string{"release": ""})
	for deadline := time.Now().Add(30 * time.Second); !gone(pid); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the hook %d still runs", pid)
		}
	}
}
