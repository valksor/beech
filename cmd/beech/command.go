package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"syscall"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/hooks"
)

const noSessionNote = "No session was given. A choice for one session was not applied."

// runCommand starts a command for a person in a terminal. It has no session, so a session handle does not count.
func runCommand(ctx context.Context, args []string) error {
	var typed []string
	if split := slices.Index(args, "--"); split >= 0 {
		args, typed = args[:split], args[split+1:]
	}
	flags := flag.NewFlagSet("command", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	role := flags.String("role", "", "")
	values, err := parseWant(flags, args, 1)
	if err != nil {
		return err
	}
	var given *string
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "role" {
			given = role
		}
	})
	// An agent must not start what only a person may run.
	if err := requireTerminal(); err != nil {
		return err
	}
	// A closed terminal sends SIGHUP, and a hook in its own process group does not get it.
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGHUP)
	defer stop()
	answer, err := hooks.Command(ctx, hooks.CommandRequest{
		Caller: callerFrom(given), Env: os.Environ(), Clean: escapeLines, Name: values[0],
		Arguments: catalog.JoinArguments(typed),
	})
	if err != nil {
		return err
	}
	text := answer.Text
	switch answer.Status {
	case hooks.CommandHandled:
		text = *answer.Reply
	case hooks.CommandFailed:
		text = answer.Reason
	}
	var shown []string
	for _, part := range []string{answer.Message, text} {
		if part != "" {
			shown = append(shown, escapeLines(part))
		}
	}
	for _, part := range append(shown, noSessionNote) {
		if _, err := fmt.Println(part); err != nil {
			return fmt.Errorf("print the answer: %w", err)
		}
	}
	if answer.Status == hooks.CommandFailed {
		return errors.New("the command failed")
	}
	return nil
}
