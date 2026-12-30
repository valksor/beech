package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"strings"
	"time"

	"github.com/valksor/beech/internal/store"
)

func runHistory(ctx context.Context, args []string) error {
	action := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action, args = args[0], args[1:]
	}
	flags := flag.NewFlagSet("history", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	asJSON := flags.Bool("json", false, "")
	if _, err := parseWant(flags, args, 0); err != nil {
		return err
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	switch action {
	case "on", "off":
		enabled := action == "on"
		if err := home.SetRecording(ctx, enabled); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(os.Stdout, struct {
				Recording bool `json:"recording"`
			}{enabled})
		}
		line(os.Stdout, "Recording %s", action)
		return nil
	case "clear":
		err = home.ClearHistory(ctx)
	case "list":
	default:
		return errors.New("use beech history [list|on|off|clear]")
	}
	if err != nil {
		return err
	}
	history, err := home.History()
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(os.Stdout, history)
	}
	state := "off"
	if history.Recording {
		state = "on"
	}
	line(os.Stdout, "Recording %s", state)
	for _, event := range history.Events {
		line(os.Stdout, "%s  %s  %s  %d ms", event.Time.Format(time.RFC3339), event.Kind, event.Outcome, event.DurationMS)
	}
	return nil
}
