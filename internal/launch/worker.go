package launch

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/sandbox"
)

// workerErrors is what is kept of the standard error of a worker, which only says why it ended.
const workerErrors = 8 << 10

// Worker is a process of Beech that runs one program. Read gives its standard output, and Write its standard input.
type Worker struct {
	process       *exec.Cmd
	box           *sandbox.Started
	input, output *os.File
	stderr        stream
}

// StartWorker starts Beech with one argument, as the worker of a program. It has no variable. Where this computer has
// a sandbox, it is confined to nothing, and a session that requires the sandbox starts none without it.
func StartWorker(view catalog.View, argument string) (_ *Worker, err error) {
	self, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find the program of Beech: %w", err)
	}
	// The sandbox opens the file, and not a link to it.
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return nil, fmt.Errorf("find the program of Beech: %w", err)
	}
	w := &Worker{process: &exec.Cmd{Path: self, Args: []string{self, argument}}}
	switch available := sandbox.Available(); {
	case available == nil:
		if w.box, err = sandbox.Alone(self, argument); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrSandbox, err)
		}
		w.process.Path, w.process.Args = w.box.Path, w.box.Args
	case view.Session.Maximum != nil:
		return nil, fmt.Errorf("%w: %w", ErrSandbox, available)
	}
	return w, w.start()
}

func (w *Worker) start() (err error) {
	var fromParent, toWorker, fromWorker, toParent *os.File
	if fromParent, toWorker, err = os.Pipe(); err != nil {
		return fmt.Errorf("start the worker: %w", err)
	}
	if fromWorker, toParent, err = os.Pipe(); err != nil {
		return errors.Join(fmt.Errorf("start the worker: %w", err), fromParent.Close(), toWorker.Close())
	}
	w.input, w.output = toWorker, fromWorker
	w.stderr.limit = workerErrors
	// An empty list and not nil, which would give the worker the variables of Beech.
	w.process.Env, w.process.Dir = []string{}, "/"
	w.process.Stdin, w.process.Stdout, w.process.Stderr = fromParent, toParent, &w.stderr
	w.process.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	w.process.WaitDelay = time.Second
	err = w.process.Start()
	// The worker has its own, and Beech must not hold the end of its output open.
	closed := errors.Join(fromParent.Close(), toParent.Close())
	if err != nil {
		return errors.Join(fmt.Errorf("start the worker: %w", err), closed, toWorker.Close(), fromWorker.Close())
	}
	return nil
}

// Pid is the process of the worker, or of the sandbox around it.
func (w *Worker) Pid() int { return w.process.Process.Pid }

func (w *Worker) Read(data []byte) (int, error) { return w.output.Read(data) }

func (w *Worker) Write(data []byte) (int, error) { return w.input.Write(data) }

// Stop kills the group of the worker and waits for it. It returns what the worker wrote to standard error, and an
// error when the sandbox did not start it.
func (w *Worker) Stop() (string, error) {
	signalled := signalGroup(w.process.Process.Pid, syscall.SIGKILL)
	waited := w.process.Wait()
	var exit *exec.ExitError
	// A process that ended by the signal, or that left its pipe to another, is no failure here.
	if errors.As(waited, &exit) || errors.Is(waited, exec.ErrWaitDelay) {
		waited = nil
	}
	said := w.stderr.text()
	failed := errors.Join(signalled, waited, closePipe(w.input), closePipe(w.output))
	if w.box.Failed(w.process.ProcessState.ExitCode(), said) {
		return said, errors.Join(fmt.Errorf("%w: it ended with the exit code %d of its own", ErrSandbox,
			w.process.ProcessState.ExitCode()), failed)
	}
	return said, failed
}
