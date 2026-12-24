package launch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/store"
)

// Ended is how the program of a "beech run" ended that Beech stayed the parent of. The caller ends the same way.
type Ended struct {
	Code int
	// Signal is set when a signal ended the program.
	Signal syscall.Signal
}

func (e *Ended) Error() string {
	if e.Signal != 0 {
		return "a signal ended the program: " + e.Signal.String()
	}
	return fmt.Sprintf("the program ended with the exit code %d", e.Code)
}

// Exit ends this process as the program ended.
func (e *Ended) Exit() {
	switch e.Signal {
	case 0:
		os.Exit(e.Code)
	case syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM, syscall.SIGKILL:
		signal.Reset(e.Signal)
		// reason: without the signal, the exit code below says the same
		_ = syscall.Kill(os.Getpid(), e.Signal)
		time.Sleep(time.Second)
	}
	os.Exit(128 + int(e.Signal))
}

// supervise runs a confined program as a child, for "beech run". It returns an *Ended when the program ran.
func (c Command) supervise() (err error) {
	inner, box, err := c.inside()
	if err != nil {
		return fmt.Errorf("start %q: %w%s", c.Path, err, runToolHint)
	}
	defer func() { err = errors.Join(err, box.Close()) }()
	if err := box.Check(context.Background()); err != nil {
		return fmt.Errorf("%w: %w%s", ErrSandbox, err, runToolHint)
	}
	for _, snapshot := range c.Snapshots {
		_ = store.Hold(snapshot) // reason: the program runs also without the lock
	}
	process := &exec.Cmd{
		Path: inner.Path, Args: inner.Args, Env: inner.Env, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		ExtraFiles: box.Files(),
	}
	// On Linux the signals go through the sandbox, so those of a terminal must not reach it from outside.
	apart := runtime.GOOS == "linux"
	if apart {
		process.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	// A reader of the standard error that is gone must not end Beech before the program.
	broken := make(chan os.Signal, 1)
	signal.Notify(broken, syscall.SIGPIPE)
	defer signal.Stop(broken)

	said := &watch{}
	read, write, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("start %q: %w", c.Path, err)
	}
	defer func() { err = errors.Join(err, closePipe(read), closePipe(write)) }()
	process.Stderr = write

	signals := passedSignals()
	defer signal.Stop(signals)
	if err := process.Start(); err != nil {
		return fmt.Errorf("start %q: %w", c.Path, err)
	}
	if err := closePipe(write); err != nil {
		return errors.Join(err, process.Process.Kill(), process.Wait())
	}
	drain := passStderr(read, said, os.Stderr, drainLimit)
	waited := make(chan error, 1)
	go func() { waited <- process.Wait() }()
	var waitErr error
	for running := true; running; {
		select {
		case waitErr = <-waited:
			running = false
		case passed := <-signals:
			passOn(passed, box, process.Process)
		}
	}
	// A signal from now on ends Beech, as it would end a program that still writes.
	signal.Stop(signals)
	err = drain()
	result := &Result{}
	c.note(result, box, said)
	for _, text := range result.Warnings {
		// reason: a warning that cannot be printed changes nothing of the result
		_, _ = fmt.Fprintln(os.Stderr, "beech: warning:", text)
	}

	var exit *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exit) {
		return errors.Join(fmt.Errorf("wait for %q: %w", c.Path, waitErr), err)
	}
	ended := &Ended{Code: process.ProcessState.ExitCode()}
	if status, ok := process.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		ended.Signal = status.Signal()
	}
	return errors.Join(ended, err)
}

// passedSignals are those that come for Beech and belong to the program. What the caller ignores stays ignored in it.
func passedSignals() chan os.Signal {
	signals := make(chan os.Signal, 16)
	for _, passed := range sandbox.Passed {
		if !signal.Ignored(passed) {
			signal.Notify(signals, passed)
		}
	}
	return signals
}

// passOn gives one signal of Beech to the program.
func passOn(passed os.Signal, box *sandbox.Started, program *os.Process) {
	number, ok := passed.(syscall.Signal)
	// A terminal sends these to the whole group.
	typed := (number == syscall.SIGINT || number == syscall.SIGQUIT || number == syscall.SIGWINCH) && foreground()
	// Without a group of its own, the program has what the terminal sent already.
	if ok && !box.Signal(number, typed) && !typed {
		_ = program.Signal(number) // reason: a program that has ended takes no signal
	}
}

// passStderr copies the standard error of the program. The caller calls drain when the program has ended.
func passStderr(read *os.File, said *watch, out io.Writer, limit time.Duration) (drain func() error) {
	source := &rest{file: read, left: limit}
	copied := make(chan struct{})
	go func() {
		defer close(copied)
		// First the watch, which takes all, so that a caller that is gone does not hide the message.
		_, _ = io.Copy(io.MultiWriter(said, out), source) // reason: then the program gets the broken pipe
		_ = read.Close()                                  // reason: the caller closes it too
	}()
	return func() (err error) {
		source.ended.Store(true)
		// This ends a read that waits already. It fails when the copy has closed the pipe.
		if read.SetReadDeadline(time.Now().Add(limit)) != nil {
			err = closePipe(read)
		}
		<-copied
		return err
	}
}

// rest reads the standard error of a program. A process that the program left can hold the pipe, so after the end of
// the program the reads wait only as long as left in total. The time that a slow reader of the copy takes is not in it.
type rest struct {
	file  *os.File
	ended atomic.Bool
	left  time.Duration
}

func (r *rest) Read(buffer []byte) (int, error) {
	if !r.ended.Load() {
		return r.file.Read(buffer)
	}
	start := time.Now()
	if err := r.file.SetReadDeadline(start.Add(r.left)); err != nil {
		return 0, fmt.Errorf("read the rest of a pipe: %w", err)
	}
	count, err := r.file.Read(buffer)
	r.left -= time.Since(start)
	return count, err
}

const runToolHint = ". If this shell is in the sandbox of a client, use the run tool instead: " +
	"\"beech mcp --run-tool\""

// foreground reports whether this process group is the one that the terminal sends its signals to.
func foreground() bool {
	terminal, err := os.Open("/dev/tty")
	if err != nil {
		return false
	}
	defer func() { _ = terminal.Close() }() // reason: nothing is written
	var group int32
	_, _, failed := syscall.Syscall(syscall.SYS_IOCTL, terminal.Fd(), syscall.TIOCGPGRP,
		uintptr(unsafe.Pointer(&group)))
	return failed == 0 && int(group) == syscall.Getpgrp()
}
