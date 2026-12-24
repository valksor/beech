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

	"github.com/valksor/beech/internal/hooks"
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
	ask := flags.Bool("ask", false, "")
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
	out, err := hooks.Run(ctx, hooks.Request{
		Client: args[0], Ask: *ask, Caller: caller, Env: os.Environ(), Input: input, Clean: escapeLines,
	})
	if err != nil {
		return err
	}
	if _, err := os.Stdout.Write(out); err != nil {
		return fmt.Errorf("write the answer: %w", err)
	}
	return nil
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
