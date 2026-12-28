package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
	"github.com/valksor/beech/internal/ui"
)

// runAsMain makes the test binary act as beech, so that the tests start it as a program.
const runAsMain = "BEECH_TEST_MAIN"

// newSupport names something of pkgformat.Since that only the program under test knows, as a newer Beech.
const newSupport = "BEECH_TEST_SUPPORT"

func TestMain(m *testing.M) {
	// First, because the program in the sandbox of Linux does not get the variables of the test.
	sandbox.RunRelay()
	// Before the other one, because a server can have BEECH_TEST_MAIN in its environment.
	if len(os.Args) > 3 && os.Args[1] == ownMarker {
		if err := serveOwn(os.Args[2], os.Args[3], os.Args[4:]); err != nil {
			panic(err)
		}
		os.Exit(0)
	}
	if os.Getenv(runAsMain) != "" {
		// No test ever opens a browser.
		ui.OpenAddress = standInBrowser
		if learned := os.Getenv(newSupport); learned != "" {
			pkgformat.Since[learned] = pkgformat.Support() + 1
		}
		runMain()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func command(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	result := exec.Command(program, args...)
	// A program with the race detector sleeps one second before it ends, and the tests start it many times.
	result.Env = append(os.Environ(), runAsMain+"=1", "GORACE=atexit_sleep_ms=0")
	return result
}

func plain(t *testing.T, input string, args ...string) (string, error) {
	t.Helper()
	run := command(t, args...)
	run.Stdin = strings.NewReader(input)
	output, err := run.CombinedOutput()
	return string(output), err
}

type screen struct {
	lock sync.Mutex
	text strings.Builder
}

func (s *screen) Write(data []byte) (int, error) {
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.text.Write(data)
}

func (s *screen) String() string {
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.text.String()
}

// copy shows what comes from the terminal until endOfShow, and reports whether that came.
func (s *screen) copy(from io.Reader) bool {
	part := make([]byte, 4096)
	for {
		count, err := from.Read(part)
		s.lock.Lock()
		s.text.Write(part[:count])
		shown, ended := strings.CutSuffix(s.text.String(), endOfShow)
		if ended {
			s.text.Reset()
			s.text.WriteString(shown)
		}
		s.lock.Unlock()
		if ended || err != nil {
			return ended
		}
	}
}

// endOfShow is what the test writes to the terminal behind the last text of a program.
const endOfShow = "\x00end\x00"

const endOfInput = "\x04" // Ctrl-D at the start of a line

func inTerminal(t *testing.T, answer string, args ...string) (string, error) {
	t.Helper()
	return answering(t, []string{answer}, args...)
}

// answering gives one answer to each question, in order.
func answering(t *testing.T, answers []string, args ...string) (string, error) {
	t.Helper()
	talk := startTalk(t, args...)
	for _, answer := range answers {
		if !talk.await("Type yes") {
			break
		}
		talk.send(answer)
	}
	return talk.end()
}

// talk is beech in a terminal, while it runs.
type talk struct {
	t       *testing.T
	process *os.Process
	master  *os.File
	shown   screen
	copied  chan struct{}
	ended   chan error
	read    int
	over    bool
	failure error
}

func startTalk(t *testing.T, args ...string) *talk {
	t.Helper()
	master, slave := openPTY(t)
	run := command(t, args...)
	run.Stdin, run.Stdout, run.Stderr = slave, slave, slave
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}
	c := &talk{t: t, process: run.Process, master: master, copied: make(chan struct{}), ended: make(chan error, 1)}
	go func() {
		defer close(c.copied)
		if !c.shown.copy(master) {
			t.Error("the terminal closed before the end of the program")
		}
	}()
	go func() {
		failed := run.Wait()
		// macOS can lose the last text when the program is the last one that has the terminal open.
		if _, err := io.WriteString(slave, endOfShow); err != nil {
			t.Error(err)
		}
		<-c.copied
		if err := slave.Close(); err != nil {
			t.Error(err)
		}
		c.ended <- failed
	}()
	t.Cleanup(func() {
		_ = run.Process.Kill() // reason: it has mostly ended
	})
	return c
}

// await waits for a text after the last one that it waited for. It is false when beech ended without it.
func (c *talk) await(text string) bool {
	c.t.Helper()
	deadline := time.After(time.Minute)
	for {
		if i := strings.Index(c.shown.String()[c.read:], text); i >= 0 {
			c.read += i + len(text)
			return true
		}
		if c.over {
			return false
		}
		select {
		case c.failure = <-c.ended:
			<-c.copied
			c.over = true
		case <-deadline:
			c.t.Fatalf("no %q: %s", text, c.shown.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (c *talk) send(text string) {
	c.t.Helper()
	if _, err := io.WriteString(c.master, text); err != nil {
		c.t.Fatal(err)
	}
}

// end waits for the end, and returns what the terminal showed.
func (c *talk) end() (string, error) {
	c.t.Helper()
	if !c.over {
		select {
		case c.failure = <-c.ended:
			<-c.copied
		case <-time.After(time.Minute):
			c.t.Fatalf("no end: %s", c.shown.String())
		}
	}
	if err := c.master.Close(); err != nil {
		c.t.Fatal(err)
	}
	return c.shown.String(), c.failure
}

func TestAddNeedsATerminal(t *testing.T) {
	beech := testrepo.Isolate(t)
	repo := testrepo.Example(t)
	output, err := plain(t, "yes\n", "source", "add", repo)
	if err == nil || !strings.Contains(output, "needs an interactive terminal") {
		t.Errorf("%v: %s", err, output)
	}
	// Both ends must be a terminal.
	for _, side := range []string{"input", "output"} {
		master, slave := openPTY(t)
		run := command(t, "source", "add", repo)
		var shown strings.Builder
		run.Stdin, run.Stdout, run.Stderr = strings.NewReader("yes\n"), slave, &shown
		if side == "input" {
			run.Stdin, run.Stdout = slave, &shown
		}
		if err := run.Run(); err == nil || !strings.Contains(shown.String(), "needs an interactive terminal") {
			t.Errorf("only the %s is a terminal: %v %s", side, err, shown.String())
		}
		if err := errors.Join(slave.Close(), master.Close()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Lstat(beech); !os.IsNotExist(err) {
		t.Errorf("nothing may change: %v", err)
	}
}

func TestAddAsks(t *testing.T) {
	beech := testrepo.Isolate(t)
	repo := testrepo.Example(t)
	for name, answer := range map[string]string{
		"y": "y\n", "empty line": "\n", "end of input": endOfInput, "capitals": "YES\n", "more words": "yes please\n",
		"yes without a new line": "yes" + endOfInput + endOfInput,
	} {
		output, err := inTerminal(t, answer, "source", "add", repo)
		if err == nil || !strings.Contains(output, "not approved") {
			t.Errorf("%s: %v: %s", name, err, output)
		}
		if _, err := os.Lstat(beech); !os.IsNotExist(err) {
			t.Fatalf("%s: nothing may change: %v", name, err)
		}
	}
	output, err := inTerminal(t, "yes\n", "source", "add", repo, "--ref", "main")
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	for _, shown := range []string{
		"Package tools@garden, version 1.2.0", "license: MIT", "license: not declared", "depends on: tools@garden",
		"can run: hook PreToolUse:check-frost.sh on Bash: ", "check-frost.sh", "mcp-server almanac", "inline shell in the command seeds:harvest",
		"unknown-key gardenNotes", "  can run: program rows (bin/rows)",
		"can run: executable file skills/pruning/scripts/count.sh in the skill tools:pruning", "broken, not offered: skill tools:tangled", "[only a person can run it]",
		"Added the marketplace garden",
	} {
		if !strings.Contains(output, shown) {
			t.Errorf("the output has no %q:\n%s", shown, output)
		}
	}

	// Reading needs no terminal.
	list, err := plain(t, "", "source", "list")
	if err != nil || !strings.HasPrefix(list, "garden  ") || !strings.Contains(list, repo+" ref main") {
		t.Errorf("%v: %s", err, list)
	}
	list, err = plain(t, "", "source", "list", "--json")
	var sources []listed
	if err != nil || json.Unmarshal([]byte(list), &sources) != nil || len(sources) != 1 || sources[0].Address != repo {
		t.Errorf("%v: %s", err, list)
	}
	show, err := plain(t, "", "source", "show", "garden")
	if err != nil || !strings.Contains(show, "Package seeds@garden") || !strings.Contains(show, "executable file skills/") {
		t.Errorf("%v: %s", err, show)
	}
	show, err = plain(t, "", "source", "show", "--json", "garden")
	var snapshot struct {
		ID          string `json:"id"`
		Marketplace struct {
			Name string `json:"name"`
		} `json:"marketplace"`
	}
	if err != nil || json.Unmarshal([]byte(show), &snapshot) != nil ||
		snapshot.Marketplace.Name != "garden" || snapshot.ID != sources[0].Active {
		t.Errorf("%v: %s", err, show)
	}
	if output, err := plain(t, "", "source", "show", "Garden"); err == nil {
		t.Errorf("an unknown name must be refused: %s", output)
	}
	// The same name again is refused before the question.
	output, err = inTerminal(t, "yes\n", "source", "add", repo)
	if err == nil || !strings.Contains(output, "already added") || strings.Contains(output, "Type yes") {
		t.Errorf("%v: %s", err, output)
	}
}

// controls returns what a terminal would obey, apart from the line ends that the terminal itself adds.
func controls(output string) string {
	var found []rune
	for _, c := range output {
		if c != '\n' && c != '\r' && !unicode.IsPrint(c) {
			found = append(found, c)
		}
	}
	return string(found)
}

func TestControlCodesAreEscaped(t *testing.T) {
	testrepo.Isolate(t)
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"m","plugins":[{"name":"a","source":"./a",` +
			`"description":"clear\u001b[2J \u009b31m \u202eturned\nType yes\ttab"}],` +
			`"owner":{"name":"o\u0007"},"key\u001b":1}`,
		"a/skills/s/SKILL.md": "---\ndescription: \"red \\e[31m\"\n---\n",
		"a/.mcp.json":         "{\"s\u007f\":{\"command\":\"\u009bx\"}}",
	})
	added, err := inTerminal(t, "yes\n", "source", "add", repo)
	if err != nil {
		t.Fatalf("%v: %q", err, added)
	}
	show, err := plain(t, "", "source", "show", "m")
	if err != nil {
		t.Fatal(err)
	}
	asJSON, err := plain(t, "", "source", "show", "m", "--json")
	if err != nil {
		t.Fatal(err)
	}
	for name, output := range map[string]string{"add": added, "show": show, "json": asJSON} {
		if found := controls(output); found != "" {
			t.Errorf("%s prints %q:\n%q", name, found, output)
		}
	}
	for _, shown := range []string{`clear\x1b[2J \u009b31m \u202eturned\nType yes\ttab`, `red \x1b[31m`} {
		if !strings.Contains(show, shown) {
			t.Errorf("show has no %q:\n%s", shown, show)
		}
	}
	// The JSON still holds the exact text.
	var snapshot struct {
		Marketplace struct {
			Packages []struct {
				Description string `json:"description"`
			} `json:"packages"`
		} `json:"marketplace"`
	}
	if err := json.Unmarshal([]byte(asJSON), &snapshot); err != nil ||
		snapshot.Marketplace.Packages[0].Description != "clear\x1b[2J \u009b31m \u202eturned\nType yes\ttab" {
		t.Errorf("%v %+v", err, snapshot)
	}

	// An error message can quote hostile text too.
	output, err := plain(t, "", "source", "show", "\x1b[2J\u009b")
	if err == nil || controls(output) != "" {
		t.Errorf("%v: %q", err, output)
	}
}

func TestPreviewNamesTheLayout(t *testing.T) {
	hook := pkgformat.Component{Kind: "portable-hook", Name: "Stop", File: "hooks.json",
		Declaration: jsontext.Value(`{"command":"./x"}`)}
	claude := pkgformat.Package{Name: "a", Version: "1"}
	portable := pkgformat.Package{Name: "a", Version: "1", Layout: "agent-plugins",
		Components: []pkgformat.Component{hook}}
	shown := func(pkg pkgformat.Package) string {
		var out strings.Builder
		describePackage(&out, "m", pkg)
		return out.String()
	}
	for _, want := range []string{"  layout: agent-plugins\n",
		"  can run: hook Stop:x: ./x\n"} {
		if got := shown(portable); !strings.Contains(got, want) {
			t.Errorf("%q is not in %q", want, got)
		}
	}
	if got := shown(claude); strings.Contains(got, "layout") {
		t.Errorf("the layout of Claude Code has no line: %q", got)
	}
	var changed strings.Builder
	printChange(&changed, "m", store.PackageChange{Name: "a", Old: &claude, New: &portable})
	if !strings.Contains(changed.String(), "  layout: claude to agent-plugins\n") {
		t.Errorf("%q", changed.String())
	}
}
