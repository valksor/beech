package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/server"
	"github.com/valksor/beech/internal/store"
)

// runHook answers one event of a client. It never ends with exit code 2, which the clients read as a block.
func runHook(ctx context.Context, args []string) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("beech hook failed by a fault of its own")
		}
	}()
	if len(args) == 0 {
		return errors.New("unknown command\n" + usage)
	}
	flags := flag.NewFlagSet("hook "+args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	role := flags.String("role", "", "")
	profile := flags.String("profile", "", "")
	handle := flags.String("session", "", "")
	ask := flags.Bool("ask", false, "")
	list := flags.Bool("catalog", false, "")
	if err := flags.Parse(args[1:]); err != nil {
		return fmt.Errorf("%w\n%s", err, usage)
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q\n%s", flags.Arg(0), usage)
	}
	var given *string
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "role" {
			given = role
		}
	})
	caller := callerFrom(given)
	// The handle is for the project, which is not always the folder that the client starts the hook in.
	caller.Dir = hooks.ProjectDirectory(args[0], os.Environ(), caller.Dir)
	caller = bound(caller, flags, handle)
	caller.Profile = *profile

	// Go ends with exit code 2 at SIGQUIT, and a write to a client that is gone must not end Beech, which has hooks
	// to end.
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGHUP, syscall.SIGQUIT)
	defer stop()
	broken := make(chan os.Signal, 1)
	signal.Notify(broken, syscall.SIGPIPE)
	defer signal.Stop(broken)

	input, err := readEvent(ctx, os.Stdin)
	if err != nil {
		return err
	}
	tools := server.NewHookTools()
	// reason: the client has its answer, and a server that does not end well changes nothing
	defer func() { _ = tools.Close() }()
	request := hooks.Request{
		Client: args[0], Ask: *ask, Caller: caller, Env: os.Environ(), Input: input, Clean: escapeLines, Call: tools.Call,
	}
	// A person can start the person-only commands as prompts of the client, so its events keep the session ID.
	request.Prompts = func() bool {
		home, err := store.Open()
		if err != nil || args[0] != hooks.ClaudeCode || *profile == "" {
			return false
		}
		hooked, entry := connect.PersonPrompts(home.Dir(), *profile)
		return hooked && entry
	}
	if *list {
		return writeAnswer(hooks.Catalog(ctx, request))
	}
	var event string
	var failed *hooks.Failure
	request.Ran = func(name string, failure *hooks.Failure) { event, failed = name, failure }
	err = writeAnswer(hooks.Run(ctx, request))
	if event != "" && *profile != "" {
		// reason: the record is only for "beech show", and the answer of a hook must not depend on it
		_ = connect.RecordHook(*profile, event, failed)
	}
	return err
}

// writeAnswer prints what the client gets.
func writeAnswer(out []byte, err error) error {
	if err != nil {
		return err
	}
	if _, err := os.Stdout.Write(out); err != nil {
		return fmt.Errorf("write the answer: %w", err)
	}
	return nil
}

// runHookWorker runs the async hooks of one queue. It has no terminal, so what it returns reaches nobody.
func runHookWorker(ctx context.Context, args []string) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("beech hook-worker failed by a fault of its own")
		}
	}()
	bundleLock := len(args) == 2 && args[1] == hooks.WorkerBundleLock
	if len(args) != 1 && !bundleLock {
		return errors.New("unknown command\n" + usage)
	}
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGHUP, syscall.SIGQUIT)
	defer stop()
	return hooks.Work(ctx, args[0], bundleLock)
}

func readEvent(ctx context.Context, from io.Reader) ([]byte, error) {
	type read struct {
		data []byte
		err  error
	}
	done := make(chan read, 1)
	// The read cannot be stopped, so a stop signal ends the wait and then the process.
	go func() {
		data, err := io.ReadAll(from)
		done <- read{data, err}
	}()
	select {
	case got := <-done:
		if got.err != nil {
			return nil, fmt.Errorf("read the event: %w", got.err)
		}
		return got.data, nil
	case <-ctx.Done():
		return nil, errors.New("stopped before the event was read")
	}
}
