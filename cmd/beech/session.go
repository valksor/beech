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

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/host"
	sessions "github.com/valksor/beech/internal/session"
)

// bound gives the caller the session of the handle in --session or BEECH_SESSION.
func bound(caller catalog.Caller, flags *flag.FlagSet, value *string) catalog.Caller {
	var flagValue, envValue *string
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "session" {
			flagValue = value
		}
	})
	if found, ok := os.LookupEnv(sessions.Env); ok {
		envValue = &found
	}
	return sessions.Bind(caller, flagValue, envValue)
}

// runHost serves a program that hosts agents, on standard input and output.
func runHost(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("host", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("%w\n%s", err, usage)
	}
	if flags.NArg() > 0 {
		return errors.New("host takes no argument\n" + usage)
	}
	// As for "mcp": neither a gone host nor a closed terminal may end Beech before the hooks that it runs.
	broken := make(chan os.Signal, 1)
	signal.Notify(broken, syscall.SIGPIPE)
	defer signal.Stop(broken)
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGHUP, syscall.SIGQUIT)
	defer stop()
	return host.Run(ctx, os.Environ(), escapeLines, uiConfig(), os.Stdin, os.Stdout)
}
