package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
)

type shown struct {
	Directory     string      `json:"directory"`
	MainDirectory string      `json:"main_directory"`
	Role          string      `json:"role"`
	Rules         []string    `json:"rules"`
	Problems      []string    `json:"problems"`
	Offered       []shownItem `json:"offered"`
	NotOffered    []shownItem `json:"not_offered"`
}

type shownItem struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Package     string `json:"package"`
	Description string `json:"description"`
	Reason      string `json:"reason,omitempty"`
}

// runShow needs no terminal, because it changes no configuration.
func runShow(args []string) error {
	flags := flag.NewFlagSet("show", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	role := flags.String("role", "", "")
	asJSON := flags.Bool("json", false, "")
	values, err := parse(flags, args)
	if err != nil {
		return err
	}
	if len(values) > 1 {
		return fmt.Errorf("show takes one directory, not %d\n%s", len(values), usage)
	}
	var given *string
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "role" {
			given = role
		}
	})
	// The flag asks about that role, so the environment of this shell must not make it a conflict.
	caller := callerWith(given, nil)
	if given == nil {
		caller = callerFrom(nil)
	}
	if len(values) == 1 {
		if values[0] == "" {
			return errors.New("the directory is empty")
		}
		caller.Dir, caller.DirErr = values[0], nil
	}

	view := catalog.Resolve(caller)
	out := shownFrom(view)
	if *asJSON {
		return printJSON(os.Stdout, out)
	}
	printShown(os.Stdout, out)
	return nil
}

func shownFrom(view catalog.View) shown {
	out := shown{
		Directory: view.Directory, MainDirectory: view.MainDirectory, Role: view.Role,
		Rules:    append([]string{}, view.Rules...),
		Problems: append([]string{}, slices.Concat(view.Problems, view.Notes, view.RuntimeProblems)...),
		Offered:  []shownItem{}, NotOffered: []shownItem{},
	}
	for _, item := range view.Items {
		entry := shownItem{item.Name, item.Info.Kind, item.PackageName(), item.Info.Description, item.Reason}
		switch {
		case item.Offered():
			out.Offered = append(out.Offered, entry)
		case item.Matched:
			out.NotOffered = append(out.NotOffered, entry)
		}
	}
	return out
}

func printShown(out io.Writer, view shown) {
	line(out, "directory: %s", view.Directory)
	if view.MainDirectory != "" {
		line(out, "main checkout: %s", view.MainDirectory)
	}
	line(out, "role: %s", view.Role)
	rules := strings.Join(view.Rules, ", ")
	if rules == "" {
		rules = "none"
	}
	line(out, "matching rules: %s", rules)
	for _, problem := range view.Problems {
		line(out, "problem: %s", problem)
	}
	line(out, "offered:")
	for _, item := range view.Offered {
		line(out, "  %s %s (%s): %s", item.Kind, item.Name, item.Package, item.Description)
	}
	line(out, "not offered:")
	for _, item := range view.NotOffered {
		line(out, "  %s %s (%s): %s", item.Kind, item.Name, item.Package, item.Reason)
	}
}
