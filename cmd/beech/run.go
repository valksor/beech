package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/launch"
)

// runProgram ends only with an error: on success the program replaces this process.
func runProgram(ctx context.Context, args []string) error {
	split := slices.Index(args, "--")
	if split < 0 || split+1 == len(args) {
		return errors.New("run needs a package, then \"--\" and a command\n" + usage)
	}
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	role := flags.String("role", "", "")
	project := flags.String("project", "", "")
	handle := flags.String("session", "", "")
	// All that follows "--" belongs to the program, so only the part before it is read.
	values, err := parseWant(flags, args[:split], 1)
	if err != nil {
		return err
	}
	var givenRole, givenProject *string
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "role":
			givenRole = role
		case "project":
			givenProject = project
		}
	})
	caller := callerFrom(givenRole)
	// An agent can change the folder of its shell, and the project stays the same.
	if givenProject != nil {
		if *givenProject == "" {
			return errors.New("the project directory is empty")
		}
		caller.Dir, caller.DirErr = filepath.Abs(*givenProject)
	}
	view := catalog.Resolve(bound(caller, flags, handle))
	command, err := launch.Prepare(ctx, view, values[0], args[split+1:], os.Environ())
	if err != nil {
		for _, problem := range view.Problems {
			err = errors.Join(err, errors.New(problem))
		}
		return err
	}
	for _, warning := range command.Warnings {
		// reason: a warning that cannot be printed must not stop the program
		_, _ = fmt.Fprintln(os.Stderr, escape("beech: warning: "+warning))
	}
	return command.Exec()
}
