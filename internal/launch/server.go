package launch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
)

// stderrKept is more than a person sees, so that a value to redact is not cut in two.
const stderrKept = 16 << 10

var errRelativeProgram = errors.New("the program is a relative path, and a server that you added has no folder for it")

// ownVariables are the folders that a declared environment cannot replace.
var ownVariables = []string{
	"PLUGIN_ROOT", "PLUGIN_DATA", "CLAUDE_PLUGIN_ROOT", "CLAUDE_PLUGIN_DATA", "CLAUDE_PROJECT_DIR", "CLAUDE_CONFIG_DIR",
}

// ServerProgram is a program that Beech starts for an MCP server: the server itself, or its headersHelper.
type ServerProgram struct {
	Package catalog.Package
	// Command is the program and its arguments. A relative path starts at the package folder.
	Command []string
	// Values are those of the rules and the stored ones, and Env is what the definition declares. Env wins, as it is
	// often made of them.
	Values, Env map[string]string
	// Dir is the declared working folder.
	Dir string
}

// PrepareServer checks nothing of the caller, because "server check" also starts what no rule gives. A server that a
// person added has a package with only a data folder.
func PrepareServer(view catalog.View, client []string, program ServerProgram) (Command, error) {
	if len(program.Command) == 0 || program.Command[0] == "" {
		return Command{}, errors.New("the command is empty")
	}
	own := program.Package.Root == ""
	if own && servers.RelativeProgram(program.Command[0]) {
		// The command is filled in, so it is not named.
		return Command{}, errRelativeProgram
	}
	client = trustedPath(client, view.Directory, view.MainDirectory)
	// A server of a package is for each client, so it lists no plugin of one of them.
	view.Profile = ""
	result, paths, identity, err := environment(view, program.Package, client)
	if err != nil {
		return Command{}, err
	}
	env := result.Env
	result.Path, result.Args = program.Command[0], program.Command
	result.Snapshots, result.Dir = program.Package.Snapshots, program.Dir
	if result.Dir == "" {
		// Programs such as npx, uvx and bun run what a file of their working folder names. An agent can write that
		// file in the project, so only a program of the package starts there.
		result.Dir = paths.Data
		if found, notOfPackage := catalog.ProgramOf(program.Package, program.Command); !own && notOfPackage == nil {
			result.Dir = view.Directory
			// The script by its absolute path: a relative one would name a file of the project.
			result.Args = append([]string{program.Command[0]}, found[1:]...)
		}
	}
	switch {
	case !strings.Contains(result.Path, "/"):
		// Before the declared environment, whose PATH can name a folder of the project.
		for _, entry := range env {
			if path, ok := strings.CutPrefix(entry, "PATH="); ok {
				if result.Path, err = Find(program.Command[0], path); err != nil {
					return Command{}, err
				}
				result.found = result.Path
			}
		}
	case !filepath.IsAbs(result.Path):
		result.Path = filepath.Join(program.Package.Root, result.Path)
	case own:
		// The sandbox opens its runtime, as for a program that was looked up by name.
		result.found = result.Path
	}
	declared := maps.Clone(program.Env)
	for _, name := range ownVariables {
		delete(declared, name)
	}
	result.Env = withSession(withValues(withValues(env, program.Values), declared), program.Package)
	result.makeFolders(paths, identity)
	return result, nil
}

// hold keeps the snapshots from a cleanup until release.
func (c Command) hold() (release func() error) {
	var locks []*os.File
	for _, snapshot := range c.Snapshots {
		if lock, err := store.Share(snapshot); err == nil { // reason: the program runs also without the lock
			locks = append(locks, lock)
		}
	}
	return func() (err error) {
		for _, lock := range locks {
			err = errors.Join(err, lock.Close())
		}
		return err
	}
}

// Output runs the command to its end and returns its standard output. No error has a part of an output.
func (c Command) Output(ctx context.Context, limit time.Duration) (_ string, err error) {
	release := c.hold()
	defer func() { err = errors.Join(err, release()) }()
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	result, err := c.wait(ctx, context.Background(), c.Dir, Call{Timeout: limit})
	if err != nil {
		return "", err
	}
	switch {
	case result.NoHereDocument != "":
		return "", errors.New(result.NoHereDocument)
	case result.ExitCode != 0:
		return "", fmt.Errorf("the program ended with the exit code %d%s", result.ExitCode, refusedText(result.Refused))
	}
	return result.Stdout, nil
}

// Process is a program that runs in its own process group, and that Beech talks to.
type Process struct {
	// Stdin and Stdout are the other ends of its standard input and output.
	Stdin, Stdout *os.File

	group   int
	box     *sandbox.Started
	exited  chan struct{}
	errors  *os.File
	drained chan error
	release func() error

	lock sync.Mutex
	kept []byte

	once    sync.Once
	stopped error
}

// Start starts the command. The caller has to call Stop.
func (c Command) Start() (_ *Process, err error) {
	inner, box, err := c.inside()
	if err != nil {
		return nil, err
	}
	var pipes [3]struct{ read, write *os.File }
	closeAll := func() (err error) {
		for _, p := range pipes {
			if p.read != nil {
				err = errors.Join(err, closePipe(p.read), closePipe(p.write))
			}
		}
		return errors.Join(err, box.Close())
	}
	for i := range pipes {
		if pipes[i].read, pipes[i].write, err = os.Pipe(); err != nil {
			return nil, errors.Join(err, closeAll())
		}
	}
	input, output, problems := pipes[0], pipes[1], pipes[2]
	command := &exec.Cmd{
		Path: inner.Path, Args: inner.Args, Env: inner.Env, Dir: c.Dir,
		Stdin: input.read, Stdout: output.write, Stderr: problems.write,
		SysProcAttr: &syscall.SysProcAttr{Setpgid: true}, ExtraFiles: box.Files(),
	}
	held := c.hold()
	release := func() error { return errors.Join(held(), box.Close()) }
	if err := command.Start(); err != nil {
		return nil, errors.Join(err, closeAll(), held())
	}
	process := &Process{
		Stdin: input.write, Stdout: output.read, group: command.Process.Pid, box: box,
		exited: make(chan struct{}), errors: problems.read, drained: make(chan error, 1), release: release,
	}
	// A read ends only when no writer is left, so Beech must not be one.
	err = errors.Join(closePipe(input.read), closePipe(output.write), closePipe(problems.write))
	go func() {
		// reason: how the program ended does not matter, because Beech ends it
		_ = command.Wait()
		close(process.exited)
	}()
	var into io.Writer = tail{process}
	if box != nil && c.Report != nil {
		into = io.MultiWriter(&watch{report: func() { c.Report(c.HereDocument()) }}, into)
	}
	go func() {
		_, err := io.Copy(into, problems.read)
		process.drained <- err
	}()
	if err != nil {
		return nil, errors.Join(err, process.Stop())
	}
	return process, nil
}

// tail keeps the end of standard error.
type tail struct{ process *Process }

func (t tail) Write(data []byte) (int, error) {
	p := t.process
	p.lock.Lock()
	defer p.lock.Unlock()
	p.kept = append(p.kept, data...)
	if over := len(p.kept) - stderrKept; over > 0 {
		p.kept = append(p.kept[:0], p.kept[over:]...)
	}
	return len(data), nil
}

// Stderr is the end of what the program wrote to standard error.
func (p *Process) Stderr() string {
	p.lock.Lock()
	defer p.lock.Unlock()
	return strings.ToValidUTF8(string(p.kept), "\uFFFD")
}

// refusedText adds the refused hosts to an error.
func refusedText(hosts []string) string {
	text := ""
	for _, host := range hosts {
		text += ": " + Refused(host)
	}
	return text
}

// Exited reports whether the program has ended, and waits at most that long for it.
func (p *Process) Exited(within time.Duration) bool {
	// First without a wait: with both ready, a select takes either one.
	select {
	case <-p.exited:
		return true
	default:
	}
	select {
	case <-p.exited:
		return true
	case <-time.After(within):
		return false
	}
}

// Stop returns only when the whole group is gone, so that nothing of a server stays behind.
func (p *Process) Stop() error {
	p.once.Do(func() { p.stopped = p.stop() })
	return p.stopped
}

func (p *Process) stop() error {
	failed := []error{closePipe(p.Stdin)}
	if !p.Exited(StopGrace) {
		failed = append(failed, terminate(p.group, p.box))
		p.Exited(StopGrace)
	}
	// What the program left of its group ends too.
	failed = append(failed, signalGroup(p.group, syscall.SIGKILL))
	<-p.exited
	// A signal is sent before its process has ended.
	for limit := time.Now().Add(drainLimit); syscall.Kill(-p.group, 0) == nil; time.Sleep(time.Millisecond) {
		if time.Now().After(limit) {
			failed = append(failed, fmt.Errorf("a process of the group %d did not end", p.group))
			break
		}
	}
	select {
	case err := <-p.drained:
		failed = append(failed, err)
	case <-time.After(drainLimit):
		failed = append(failed, closePipe(p.errors), errors.New(
			"a process left the process group of the program, still runs and holds its output"))
		<-p.drained // reason: the close ends the read, and its error says only that
	}
	return errors.Join(append(failed, closePipe(p.errors), closePipe(p.Stdout), p.release())...)
}
