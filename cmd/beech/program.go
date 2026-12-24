package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/store"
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
	if err := requireTerminal(); err != nil {
		return err
	}
	if err := store.CheckProgramName(name); err != nil {
		return err
	}
	view := catalog.Resolve(callerFrom(nil))
	key, pkg, err := view.Declarable(values[1])
	if err != nil {
		for _, problem := range view.Problems {
			err = errors.Join(err, errors.New(problem))
		}
		return err
	}
	declared.Package, declared.Source = key, pkg.Source
	// The gate of the run tool, so that what it refuses cannot be declared.
	found, err := catalog.ProgramOf(pkg, declared.Command)
	if err != nil {
		return err
	}
	return apply(ctx, func(settings *config.Config) (change, error) {
		result := change{title: "program " + name + ", reference " + declared.Ref(name), new: declared}
		for other := range settings.Programs {
			if other != name && strings.EqualFold(other, name) {
				return result, fmt.Errorf("the name %q is taken: %q is a program that you declared", name, other)
			}
		}
		if old, ok := settings.Programs[name]; ok {
			result.old = old
		}
		result.notes = programNotes(found, declared.Arguments)
		if settings.Programs == nil {
			settings.Programs = map[string]config.Program{}
		}
		settings.Programs[name] = declared
		return result, nil
	}, nil)
}

// programNotes say what a person approves with a declared program.
func programNotes(command []string, arguments bool) []string {
	notes := []string{
		"It starts: " + catalog.ShellLine(command),
		"An agent can run it without a question, outside the sandbox of its client, also with a role that may not write.",
		"An update of the package can change what it does.",
		"It gets the values that you store for the scripts of the package, and its output can show them to an agent.",
	}
	if arguments {
		notes = append(notes, "An agent can add any argument, also one that makes the program write.")
	}
	return notes
}

// removeProgram takes a declared program out of config.json and of the rules and roles that name it.
func removeProgram(ctx context.Context, name string) error {
	if err := requireTerminal(); err != nil {
		return err
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	settings, before, err := config.Read(home.Dir())
	if err != nil {
		return err
	}
	declared, ok := settings.Programs[name]
	if !ok {
		for other := range settings.Programs {
			if strings.EqualFold(other, name) {
				return fmt.Errorf("%q is written %s", name, other)
			}
		}
		return fmt.Errorf("no program that you declared has the name %q: \"beech program list\" shows them", name)
	}
	fits := func(ref config.Ref) bool { return ref.Kind == config.KindProgram && ref.Name == name }
	line(os.Stdout, "Program %s, reference %s", name, declared.Ref(name))
	line(os.Stdout, "  its declaration in config.json")
	for _, mention := range settings.Mentions(fits) {
		line(os.Stdout, "  %s loses %s", mention.Where(), strings.Join(mention.Refs, ", "))
	}
	if err := confirm(ctx, "Type yes to remove the program: "); err != nil {
		return err
	}
	if err := config.Write(ctx, home, before, settings.Without(fits)); err != nil {
		return err
	}
	line(os.Stdout, "Removed the program %s.", name)
	return nil
}

// declaredPrograms are the names of the declared programs whose reference fits.
func declaredPrograms(settings config.Config, fits func(config.Ref) bool) []string {
	var found []string
	for _, name := range slices.Sorted(maps.Keys(settings.Programs)) {
		if ref, err := config.ParseRef(settings.Programs[name].Ref(name)); err == nil && fits(ref) {
			found = append(found, name)
		}
	}
	return found
}

func printPrograms(out io.Writer, names []string) {
	for _, name := range names {
		line(out, "  the program %s that you declared", name)
	}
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

func listPrograms(out io.Writer, asJSON bool) error {
	view := catalog.Resolve(callerFrom(nil))
	list := programList{Programs: []listedProgram{}, Problems: append([]string{}, view.Problems...)}
	for _, p := range view.Programs {
		list.Programs = append(list.Programs, listedProgram{
			Name: p.Name, Package: p.Package, Source: p.Source, Command: p.Command, Arguments: p.Arguments,
			Description: p.Description, Problem: p.Problem,
		})
	}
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
