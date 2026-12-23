package main

import (
	"bufio"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/valksor/beech/internal/testrepo"
)

// mcpProcess is "beech mcp" as a real process, with its pipes.
type mcpProcess struct {
	t      *testing.T
	run    *exec.Cmd
	input  io.WriteCloser
	output io.ReadCloser
	lines  *bufio.Reader
	ended  chan error
}

func startMCP(t *testing.T, dir string, args ...string) *mcpProcess {
	t.Helper()
	p := &mcpProcess{t: t, run: command(t, append([]string{"mcp"}, args...)...), ended: make(chan error, 1)}
	p.run.Dir = dir
	var err error
	if p.input, err = p.run.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	// Wait must not close the pipe, because a test closes it at its own time.
	output, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	p.output, p.run.Stdout, p.lines = output, write, bufio.NewReader(output)
	if err := p.run.Start(); err != nil {
		t.Fatal(err)
	}
	if err := write.Close(); err != nil {
		t.Fatal(err)
	}
	go func() { p.ended <- p.run.Wait() }()
	t.Cleanup(func() {
		_ = p.run.Process.Kill() // reason: it has mostly ended
		_ = p.output.Close()     // reason: a test can have closed it
	})
	return p
}

func (p *mcpProcess) send(method string, params map[string]any) {
	p.t.Helper()
	params["_meta"] = map[string]any{
		"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "t", "version": "0"},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}
	message, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": method, "method": method, "params": params})
	if err != nil {
		p.t.Fatal(err)
	}
	if _, err := p.input.Write(append(message, '\n')); err != nil {
		p.t.Fatal(err)
	}
}

func (p *mcpProcess) tools() []string {
	p.t.Helper()
	p.send("tools/list", map[string]any{})
	line, err := p.lines.ReadString('\n')
	if err != nil {
		p.t.Fatal(err)
	}
	var got struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(line), &got); err != nil {
		p.t.Fatalf("%v: %s", err, line)
	}
	var names []string
	for _, tool := range got.Result.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func (p *mcpProcess) wait() error {
	p.t.Helper()
	select {
	case err := <-p.ended:
		return err
	case <-time.After(10 * time.Second):
		p.t.Fatal("beech did not end")
		return nil
	}
}

func TestRunToolOption(t *testing.T) {
	_, dir := sown(t, "")
	for _, test := range []struct {
		args []string
		want bool
	}{
		{[]string{"--run-tool"}, true}, // and no role, which must stay the default one
		{[]string{"--run-tool", "--role", "default"}, true},
		{nil, false},
		{[]string{"--run-tool=false"}, false},
	} {
		p := startMCP(t, dir, test.args...)
		if got := p.tools(); slices.Contains(got, "run") != test.want {
			t.Errorf("%v: %v", test.args, got)
		}
		if err := p.input.Close(); err != nil {
			t.Fatal(err)
		}
		if err := p.wait(); err != nil {
			t.Errorf("%v: %v", test.args, err)
		}
	}
}

// The programs ignore SIGTERM, so only Beech can end them, and it must live long enough to do so.
func TestRunToolEndsItsProgramsWithTheProcess(t *testing.T) {
	_, dir := sown(t, "")
	folder := testrepo.Dir(t)
	// The script of the example package starts no child, so the test adds a package that has one.
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"shed","plugins":[{"name":"beds","source":"./beds"}]}`,
		"beds/skills/s/SKILL.md":          "Beds.\n",
		"beds/hold.sh": "trap '' TERM\nsleep 30 &\necho \"$$ $!\" > \"$1/new\" && mv \"$1/new\" \"$1/$2\"\n" +
			"wait\n",
	})
	install(t, repo)
	testrepo.Write(t, os.Getenv("BEECH_HOME"), map[string]string{
		"config.json": `{"version":1,"rules":[{"name":"r","global":true,"packages":["beds@shed"]}]}`,
	})

	for name, end := range map[string]func(t *testing.T, p *mcpProcess){
		"SIGTERM":   func(t *testing.T, p *mcpProcess) { signalProcess(t, p, syscall.SIGTERM) },
		"SIGHUP":    func(t *testing.T, p *mcpProcess) { signalProcess(t, p, syscall.SIGHUP) },
		"interrupt": func(t *testing.T, p *mcpProcess) { signalProcess(t, p, syscall.SIGINT) },
		// The client stops reading, so the next answer cannot be written, and then it goes away.
		"a client that is gone": func(t *testing.T, p *mcpProcess) {
			if err := p.output.Close(); err != nil {
				t.Fatal(err)
			}
			p.send("tools/list", map[string]any{})
			select {
			case err := <-p.ended:
				t.Fatalf("beech ended at a write that failed: %v", err)
			case <-time.After(200 * time.Millisecond):
			}
			if err := p.input.Close(); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := startMCP(t, dir, "--run-tool")
			file := name // each case has its own, or it would read the processes of another one
			var pids []int
			t.Cleanup(func() {
				for _, pid := range pids {
					_ = syscall.Kill(pid, syscall.SIGKILL) // reason: it has mostly ended
				}
			})
			p.send("tools/call", map[string]any{"name": "run", "arguments": map[string]any{
				"package": "beds", "command": []string{"sh", "hold.sh", folder, file},
			}})
			for deadline := time.Now().Add(10 * time.Second); len(pids) == 0; time.Sleep(5 * time.Millisecond) {
				for word := range strings.FieldsSeq(testrepo.Read(t, filepath.Join(folder, file))) {
					pid, err := strconv.Atoi(word)
					if err != nil || pid <= 1 {
						t.Fatalf("%q is no process ID", word)
					}
					pids = append(pids, pid)
				}
				if time.Now().After(deadline) {
					t.Fatal("the program did not start")
				}
			}
			end(t, p)
			// A stop signal is a normal end. A write that failed is an error, but no signal ends Beech there.
			err := p.wait()
			if !p.run.ProcessState.Exited() || (err != nil && name != "a client that is gone") {
				t.Errorf("beech: %v", err)
			}
			for _, pid := range pids {
				for deadline := time.Now().Add(5 * time.Second); !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH); time.Sleep(5 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatalf("the process %d still runs", pid)
					}
				}
			}
		})
	}
}

func signalProcess(t *testing.T, p *mcpProcess, signal syscall.Signal) {
	t.Helper()
	if err := p.run.Process.Signal(signal); err != nil {
		t.Fatal(err)
	}
}
