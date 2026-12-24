package launch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/store"
)

// outputLimit is what the run tool keeps of each output stream.
const outputLimit = 40 << 10

var (
	// StopGrace is the time between SIGTERM and SIGKILL for a call that ends. A test shortens this.
	StopGrace = 2 * time.Second
	// EndGrace is that time when the server ends, because clients do not wait long. A test shortens this.
	EndGrace = 200 * time.Millisecond
	// drainLimit is how long the output of an ended group is read. Only a process that left the group needs it.
	drainLimit = time.Second
	// sharedTemporary is a folder that a sandboxed agent can write, next to TMPDIR and its project.
	sharedTemporary = "/tmp"
)

// ErrNotStarted says that a program never ran.
var ErrNotStarted = errors.New("the program did not start")

// Call is one start of a program by the run tool.
type Call struct {
	Package   string
	Command   []string
	Directory string
	Input     string
	Timeout   time.Duration

	// keep is what is kept of each output stream, when it is not outputLimit.
	keep int
	// background lets what a program leaves of its group stay after a normal end, as a hook may.
	background bool
	// Before, when set, runs after the gates and before the program starts. Its error refuses the call.
	Before func() error
}

// Result is what a program did. ExitCode is -1 when the program did not end by itself.
type Result struct {
	ExitCode       int
	Stdout, Stderr string
	Warnings       []string
	// Dropped is the number of bytes of both outputs that were cut.
	Dropped int64
	// Refused are the hosts that a confined program could not reach, and NoHereDocument says why it did not work.
	Refused        []string
	NoHereDocument string
}

// Run starts a program for the run tool and waits for its process group. The result is nil when the call is refused.
func Run(ctx, ending context.Context, view catalog.View, client []string, call Call) (*Result, error) {
	pkg, err := view.Package(call.Package)
	if err != nil {
		return nil, err
	}
	return start(ctx, ending, view, pkg, client, call)
}

// RunDeclared starts a program that a person declared as read-only, as Run does, but also for a role that may not
// write. args are what the caller adds behind the declared command.
func RunDeclared(
	ctx, ending context.Context, view catalog.View, client []string, program catalog.Program, args []string, call Call,
) (*Result, error) {
	if !program.Offered() {
		return nil, view.Unavailable(program.Tool())
	}
	if args != nil && !program.Arguments {
		return nil, fmt.Errorf("%q takes no \"args\": a person declared its whole command", program.Tool())
	}
	call.Command = slices.Concat(program.Command, args)
	return start(ctx, ending, view, view.ProgramPackage(program.Package), client, call)
}

// start is the one way of both. The caller of it has checked who may run what of the package.
func start(
	ctx, ending context.Context, view catalog.View, pkg catalog.Package, client []string, call Call,
) (_ *Result, err error) {
	command, err := catalog.ProgramOf(pkg, call.Command)
	if err != nil {
		return nil, err
	}
	directory, err := folderBelow(view.Directory, call.Directory)
	if err != nil {
		return nil, err
	}
	client = trustedPath(client, view.Directory, view.MainDirectory)
	prepared, err := prepare(ctx, view, pkg, command, client)
	if err != nil {
		return nil, err
	}
	for _, snapshot := range prepared.Snapshots {
		if lock, lockErr := store.Share(snapshot); lockErr == nil { // reason: the program runs also without the lock
			defer func() { err = errors.Join(err, lock.Close()) }()
		}
	}
	// Before the time limit starts, which is for the program alone.
	if call.Before != nil {
		if err := call.Before(); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, call.Timeout)
	defer cancel()
	return prepared.wait(ctx, ending, directory, call)
}

// folderBelow is the working folder of a call: the project directory, or a folder below it.
func folderBelow(project, name string) (string, error) {
	if name == "" {
		return project, nil
	}
	dir := name
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(project, dir)
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("resolve the directory %q: %w", name, err)
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", fmt.Errorf("resolve the directory %q: %w", name, err)
	}
	if !info.IsDir() || !catalog.Contains(project, resolved) {
		return "", fmt.Errorf("the directory %q is not a folder below the project directory %q", name, project)
	}
	return resolved, nil
}

// UnattendedPath is the PATH of what Beech starts on its own: what trustedPath keeps of the client, and the system.
func UnattendedPath(client []string, project, mainDirectory string) string {
	trusted := strings.TrimPrefix(trustedPath(client, project, mainDirectory)[0], "PATH=")
	return strings.Join(append(filepath.SplitList(trusted), systemDirs...), string(filepath.ListSeparator))
}

// trustedPath drops what a sandboxed agent can write, and resolves links so that none can move after the check.
func trustedPath(client []string, project, mainDirectory string) []string {
	value := func(name string) string {
		for _, entry := range client {
			if found, ok := strings.CutPrefix(entry, name+"="); ok {
				return found
			}
		}
		return ""
	}
	writable := []string{project, mainDirectory, value("TMPDIR"), sharedTemporary}
	var kept []string
	for _, dir := range filepath.SplitList(value("PATH")) {
		if !filepath.IsAbs(dir) {
			continue
		}
		resolved, err := filepath.EvalSymlinks(dir)
		// reason: an entry that cannot be resolved holds no program now, and could get one during the call
		if err != nil || strings.ContainsRune(resolved, filepath.ListSeparator) ||
			slices.ContainsFunc(writable, func(w string) bool { return w != "" && catalog.Contains(w, resolved) }) {
			continue
		}
		kept = append(kept, resolved)
	}
	// Environment takes the first value of a name.
	return append([]string{"PATH=" + strings.Join(kept, string(filepath.ListSeparator))}, client...)
}

// stream is one output pipe of a program, read here so that the end of the program is seen apart from it.
type stream struct {
	read, write *os.File
	limit       int
	kept        []byte
	dropped     int64
	done        chan error
	// watch, when set, gets all of the output, also what is not kept.
	watch *watch
}

// Write keeps the start of the output and counts the rest.
func (s *stream) Write(p []byte) (int, error) {
	n := min(s.limit-len(s.kept), len(p))
	s.kept = append(s.kept, p[:n]...)
	s.dropped += int64(len(p) - n)
	return len(p), nil
}

func (s *stream) text() string { return strings.ToValidUTF8(string(s.kept), "\uFFFD") }

// closePipe closes an end that can already be closed.
func closePipe(file *os.File) error {
	if err := file.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
		return fmt.Errorf("close a pipe: %w", err)
	}
	return nil
}

// wait runs the command in its own process group. Nothing of the group stays when it returns, but for what a program
// with "background" leaves behind when it ends by itself.
func (c Command) wait(ctx, ending context.Context, directory string, call Call) (_ *Result, err error) {
	result := &Result{ExitCode: -1, Warnings: c.Warnings}
	warn := func(err error) {
		if err != nil {
			result.Warnings = append(result.Warnings, err.Error())
		}
	}
	notStarted := func(err error) (*Result, error) { return result, fmt.Errorf("%w: %w", ErrNotStarted, err) }
	inner, box, err := c.inside()
	if err != nil {
		return notStarted(err)
	}
	// Not an error of the call, which has its result by then.
	defer func() { warn(box.Close()) }()

	var stdout stream
	stderr := stream{watch: watchFor(box)}
	streams := []*stream{&stdout, &stderr}
	for _, s := range streams {
		s.limit = cmp.Or(call.keep, outputLimit)
		if s.read, s.write, err = os.Pipe(); err != nil {
			return notStarted(err)
		}
		s.done = make(chan error, 1)
		defer func() { err = errors.Join(err, closePipe(s.read), closePipe(s.write)) }()
	}
	process := &exec.Cmd{
		Path: inner.Path, Args: inner.Args, Env: inner.Env, Dir: directory, Stdout: stdout.write, Stderr: stderr.write,
		SysProcAttr: &syscall.SysProcAttr{Setpgid: true}, ExtraFiles: box.Files(),
	}
	if ctx.Err() != nil || ending.Err() != nil {
		return notStarted(stopReason(ctx, ending, call.Timeout))
	}
	var stdin io.WriteCloser
	if call.Input != "" {
		if stdin, err = process.StdinPipe(); err != nil {
			return notStarted(err)
		}
	}
	if err := process.Start(); err != nil {
		return notStarted(err)
	}
	for _, s := range streams {
		// The read ends only when no writer is left, so Beech must not be one.
		warn(closePipe(s.write))
		var into io.Writer = s
		if s.watch != nil {
			into = io.MultiWriter(s.watch, s)
		}
		go func() {
			_, err := io.Copy(into, s.read)
			s.done <- err
		}()
	}
	if stdin != nil {
		go func() {
			// reason: a program need not read its input, and Wait closes the pipe when the program has ended
			_, _ = io.WriteString(stdin, call.Input)
			_ = stdin.Close()
		}()
	}

	group := process.Process.Pid
	waited := make(chan error, 1)
	go func() { waited <- process.Wait() }()
	var waitErr, stopped error
	select {
	case waitErr = <-waited:
	case <-ctx.Done():
		stopped = stopReason(ctx, ending, call.Timeout)
	case <-ending.Done():
		stopped = stopReason(ctx, ending, call.Timeout)
	}
	if stopped != nil {
		var signalErr error
		waitErr, signalErr = stop(group, box, waited, ending)
		warn(signalErr)
	}
	// A program that ended by itself has an exit code.
	left := call.background && stopped == nil && process.ProcessState.ExitCode() >= 0
	for _, err := range endGroup(group, left, streams) {
		warn(err)
	}
	result.Stdout, result.Stderr, result.Dropped = stdout.text(), stderr.text(), stdout.dropped+stderr.dropped
	c.note(result, box, stderr.watch)

	if stopped != nil {
		return result, stopped
	}
	result.ExitCode, err = exitCode(process.ProcessState, waitErr)
	if box.Failed(result.ExitCode, result.Stderr) {
		code := result.ExitCode
		result.ExitCode = -1
		return notStarted(fmt.Errorf("%w: it ended with the exit code %d of its own. The program may be in a folder "+
			"that is closed", ErrSandbox, code))
	}
	return result, err
}

// endGroup kills what is left of a group and reads the rest of its output, and returns what a person should know.
// What the program left must not stay outside the sandbox, but a hook already runs outside it, so it can leave.
func endGroup(group int, left bool, streams []*stream) []error {
	if !left {
		return append([]error{signalGroup(group, syscall.SIGKILL)}, collect(streams)...)
	}
	// A process that was left behind is expected to hold the output.
	return slices.DeleteFunc(collect(streams), func(err error) bool { return errors.Is(err, errHeld) })
}

var errHeld = errors.New("a process left the process group of the program, still runs and holds its output")

// collect waits for the outputs of an ended group, and returns what a person should know about them.
func collect(streams []*stream) (warnings []error) {
	limit, done := context.WithTimeout(context.Background(), drainLimit)
	defer done()
	held := false
	for _, s := range streams {
		var err error
		select {
		case err = <-s.done:
		case <-limit.Done():
			held = true
			warnings = append(warnings, closePipe(s.read))
			err = <-s.done
		}
		if err != nil && !errors.Is(err, os.ErrClosed) {
			warnings = append(warnings, fmt.Errorf("read the output of the program: %w", err))
		}
	}
	if held {
		warnings = append(warnings, errHeld)
	}
	return warnings
}

// exitCode is the exit code of a program that ended by itself, or -1 with the reason why there is none.
func exitCode(state *os.ProcessState, waitErr error) (int, error) {
	var exit *exec.ExitError
	if state == nil || waitErr != nil && !errors.As(waitErr, &exit) {
		return -1, fmt.Errorf("wait for the program: %w", waitErr)
	}
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return -1, fmt.Errorf("a signal ended the program: %s", status.Signal())
	}
	return state.ExitCode(), nil
}

// stopReason says why a program that still ran was stopped.
func stopReason(ctx, ending context.Context, limit time.Duration) error {
	switch {
	case ending.Err() != nil:
		return errors.New("the program was stopped, because the server ends")
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("the program did not end in %g seconds and was stopped", limit.Seconds())
	}
	return errors.New("the program was stopped, because the call was cancelled")
}

// stop ends the group of a program that still runs, and returns what Wait returns and each failed signal.
func stop(group int, box *sandbox.Started, waited <-chan error, ending context.Context) (waitErr, signalErr error) {
	signalErr = terminate(group, box)
	grace := time.After(StopGrace)
	closing := ending.Done()
	var short <-chan time.Time
	for {
		select {
		case waitErr = <-waited:
			return waitErr, signalErr
		case <-closing:
			closing, short = nil, time.After(EndGrace)
			continue
		case <-short:
		case <-grace:
		}
		signalErr = errors.Join(signalErr, signalGroup(group, syscall.SIGKILL))
	}
}

// signalGroup signals each process of a group. A group that has ended is no error.
func signalGroup(group int, signal syscall.Signal) error {
	err := syscall.Kill(-group, signal)
	// macOS answers EPERM for a group that has only ended processes.
	if err == nil || errors.Is(err, syscall.ESRCH) || errors.Is(err, syscall.EPERM) {
		return nil
	}
	return fmt.Errorf("signal the process group %d: %w", group, err)
}
