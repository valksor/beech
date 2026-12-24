package launch

import (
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

// interpreters can start a script of a package that is not executable.
var interpreters = []string{"node", "python3", "python", "ruby", "php", "sh", "bash"}

// Call is one start of a program by the run tool.
type Call struct {
	Package   string
	Command   []string
	Directory string
	Input     string
	Timeout   time.Duration
}

// Result is what a program did. ExitCode is -1 when the program did not end by itself.
type Result struct {
	ExitCode       int
	Stdout, Stderr string
	Warnings       []string
	// Dropped is the number of bytes of both outputs that were cut.
	Dropped int64
}

// Run starts a program for the run tool and waits for its process group. The result is nil when the call is refused.
func Run(ctx, ending context.Context, view catalog.View, client []string, call Call) (_ *Result, err error) {
	pkg, err := view.Package(call.Package)
	if err != nil {
		return nil, err
	}
	command, err := programOf(pkg, call.Command)
	if err != nil {
		return nil, err
	}
	directory, err := folderBelow(view.Directory, call.Directory)
	if err != nil {
		return nil, err
	}
	client = trustedPath(client, view.Directory, view.MainDirectory)
	prepared, err := Prepare(ctx, view, call.Package, command, client)
	if err != nil {
		return nil, err
	}
	for _, snapshot := range prepared.Snapshots {
		if lock, lockErr := store.Share(snapshot); lockErr == nil { // reason: the program runs also without the lock
			defer func() { err = errors.Join(err, lock.Close()) }()
		}
	}
	ctx, cancel := context.WithTimeout(ctx, call.Timeout)
	defer cancel()
	return prepared.wait(ctx, ending, directory, call)
}

// programOf is the gate of the run tool, which starts only programs of the package and of those that it needs.
func programOf(pkg catalog.Package, command []string) ([]string, error) {
	if len(command) == 0 || command[0] == "" {
		return nil, errors.New("the command is empty")
	}
	roots := append([]string{pkg.Root}, pkg.Requires...)
	inPackage := func(path string) string {
		if filepath.IsAbs(path) {
			return path
		}
		return filepath.Join(pkg.Root, path)
	}

	first, file := command[0], ""
	if strings.Contains(first, "/") {
		file = packageFile(roots, inPackage(first), true)
	} else {
		for _, root := range roots {
			if bin := filepath.Join(root, "bin", first); packageFile(roots, bin, true) != "" {
				file = bin // the name in bin, as a lookup on PATH starts it
				break
			}
		}
		if file == "" && len(command) > 1 && slices.Contains(interpreters, first) {
			// The absolute path cannot be read as an option.
			if script := packageFile(roots, inPackage(command[1]), false); script != "" {
				return append([]string{first, script}, command[2:]...), nil
			}
		}
	}
	if file == "" {
		return nil, fmt.Errorf("%q is not a program of the package. Use the name of a program in its bin folder, "+
			"a path to an executable file of the package, or %s with the path of a script of the package as the next word. "+
			"A package that it needs counts too. A relative path starts at %q",
			strings.Join(command[:min(2, len(command))], " "), strings.Join(interpreters, ", "), pkg.Root)
	}
	name, err := interpreter(file)
	if err != nil {
		return nil, err
	}
	// bun runs what bunfig.toml in the working folder names, and that folder is in the project.
	if filepath.Base(name) == "bun" {
		return nil, fmt.Errorf("the tool does not run %q, because bun runs code that a bunfig.toml of the project names. "+
			"Use beech run in your shell", first)
	}
	return append([]string{file}, command[1:]...), nil
}

// packageFile returns the file with its links resolved, if one of the roots holds it, and else nothing.
func packageFile(roots []string, name string, executable bool) string {
	file, err := filepath.EvalSymlinks(name)
	if err != nil {
		return "" // reason: a name that cannot be resolved names no file of the package
	}
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() || (executable && info.Mode()&0o111 == 0) {
		return ""
	}
	if !slices.ContainsFunc(roots, func(root string) bool { return catalog.Contains(root, file) }) {
		return ""
	}
	return file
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
	kept        []byte
	dropped     int64
	done        chan error
}

// Write keeps the start of the output and counts the rest.
func (s *stream) Write(p []byte) (int, error) {
	n := min(outputLimit-len(s.kept), len(p))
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

// wait runs the command in its own process group. Nothing of the group stays when it returns.
func (c Command) wait(ctx, ending context.Context, directory string, call Call) (_ *Result, err error) {
	result := &Result{ExitCode: -1, Warnings: c.Warnings}
	warn := func(err error) {
		if err != nil {
			result.Warnings = append(result.Warnings, err.Error())
		}
	}
	notStarted := func(err error) (*Result, error) { return result, fmt.Errorf("the program did not start: %w", err) }

	var stdout, stderr stream
	streams := []*stream{&stdout, &stderr}
	for _, s := range streams {
		if s.read, s.write, err = os.Pipe(); err != nil {
			return notStarted(err)
		}
		s.done = make(chan error, 1)
		defer func() { err = errors.Join(err, closePipe(s.read), closePipe(s.write)) }()
	}
	process := &exec.Cmd{
		Path: c.Path, Args: c.Args, Env: c.Env, Dir: directory, Stdout: stdout.write, Stderr: stderr.write,
		SysProcAttr: &syscall.SysProcAttr{Setpgid: true},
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
		go func() {
			_, err := io.Copy(s, s.read)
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
		waitErr, signalErr = stop(group, waited, ending)
		warn(signalErr)
	}
	// What the program left of its group must not stay outside the sandbox.
	warn(signalGroup(group, syscall.SIGKILL))

	for _, err := range collect(streams) {
		warn(err)
	}
	result.Stdout, result.Stderr, result.Dropped = stdout.text(), stderr.text(), stdout.dropped+stderr.dropped

	if stopped != nil {
		return result, stopped
	}
	result.ExitCode, err = exitCode(process.ProcessState, waitErr)
	return result, err
}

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
		warnings = append(warnings, errors.New("a process left the process group of the program, still runs and holds its output"))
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
func stop(group int, waited <-chan error, ending context.Context) (waitErr, signalErr error) {
	signalErr = signalGroup(group, syscall.SIGTERM)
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
