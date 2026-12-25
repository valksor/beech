package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"slices"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/manage"
)

var errProgramForm = errors.New("program add takes a name and a package, then \"--\" and a command\n" + usage)

func runPrograms(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("unknown command\n" + usage)
	}
	// Its words after "--" belong to the program, so it reads them itself.
	if args[0] == "add" {
		return addProgram(ctx, args[1:])
	}
	flags := flag.NewFlagSet("program "+args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var asJSON bool
	want := 1
	switch args[0] {
	case "list":
		flags.BoolVar(&asJSON, "json", false, "")
		want = 0
	case "remove":
	default:
		return errors.New("unknown command\n" + usage)
	}
	values, err := parseWant(flags, args[1:], want)
	if err != nil {
		return err
	}
	if args[0] == "list" {
		return listPrograms(os.Stdout, asJSON)
	}
	return removeProgram(ctx, values[0])
}

// addProgram declares a program as read-only, or changes the declaration.
func addProgram(ctx context.Context, args []string) error {
	split := slices.Index(args, "--")
	if split < 0 || split+1 == len(args) {
		return errProgramForm
	}
	flags := flag.NewFlagSet("program add", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var declared config.Program
	flags.StringVar(&declared.Description, "description", "", "")
	flags.BoolVar(&declared.Arguments, "arguments", false, "")
	values, err := parseWant(flags, args[:split], 2)
	if err != nil {
		return err
	}
	name := values[0]
	declared.Command = args[split+1:]
	return decide(ctx, func(m manage.Manager) (*manage.Change, error) {
		return m.AddProgram(ctx, name, values[1], declared)
	})
}

func removeProgram(ctx context.Context, name string) error {
	return decide(ctx, func(m manage.Manager) (*manage.Change, error) { return m.RemoveProgram(ctx, name) })
}

type listedProgram struct {
	Name      string   `json:"name"`
	Package   string   `json:"package"`
	Source    string   `json:"source"`
	Command   []string `json:"command"`
	Arguments bool     `json:"arguments"`
	// Description is the one that the person gave.
	Description string `json:"description,omitempty"`
	// Problem says why the program cannot be used, whatever the rules and the role say.
	Problem string `json:"problem,omitempty"`
}

type programList struct {
	Programs []listedProgram `json:"programs"`
	Problems []string        `json:"problems"`
}

// readPrograms is all that "program list" says.
func readPrograms(view catalog.View) programList {
	list := programList{Programs: []listedProgram{}, Problems: append([]string{}, view.Problems...)}
	for _, p := range view.Programs {
		list.Programs = append(list.Programs, listedProgram{
			Name: p.Name, Package: p.Package, Source: p.Source, Command: p.Command, Arguments: p.Arguments,
			Description: p.Description, Problem: p.Problem,
		})
	}
	return list
}

func listPrograms(out io.Writer, asJSON bool) error {
	list := readPrograms(catalog.Resolve(callerFrom(nil)))
	if asJSON {
		return printJSON(out, list)
	}
	for _, problem := range list.Problems {
		line(out, "problem: %s", problem)
	}
	if len(list.Programs) == 0 {
		line(out, "You declared no program.")
	}
	for _, p := range list.Programs {
		line(out, "%s (%s): %s", p.Name, p.Package, commandText(p.Command, p.Arguments))
		if p.Description != "" {
			line(out, "  %s", p.Description)
		}
		if p.Problem != "" {
			line(out, "  problem: %s", p.Problem)
		}
	}
	return nil
}

// commandText is the declared command in a line, and whether an agent can add to it.
func commandText(command []string, arguments bool) string {
	text := catalog.ShellLine(command)
	if arguments {
		text += ", and arguments of the agent"
	}
	return text
}
