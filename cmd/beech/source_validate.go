package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/valksor/beech/internal/store"
)

func runSourceValidate(ctx context.Context, out io.Writer, args []string) error {
	flags := flag.NewFlagSet("source validate", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var ref string
	var asJSON bool
	flags.StringVar(&ref, "ref", "", "")
	flags.BoolVar(&asJSON, "json", false, "")
	values, err := parseWant(flags, args, 1)
	if err != nil {
		return errors.New("invalid source validation arguments")
	}
	result := store.ValidateSource(ctx, values[0], ref)
	if asJSON {
		if err := printJSON(out, result); err != nil {
			return errors.New("cannot print validation result")
		}
	} else if len(result.Diagnostics) == 0 {
		if _, err := fmt.Fprintln(out, "Source validation passed."); err != nil {
			return errors.New("cannot print validation result")
		}
	} else {
		for _, d := range result.Diagnostics {
			if _, err := fmt.Fprintf(out, "%s  %s  %s  %s\n", d.Severity, d.Code, d.Location, d.Message); err != nil {
				return errors.New("cannot print validation result")
			}
		}
	}
	if !result.OK {
		return errors.New("source validation failed")
	}
	return nil
}
