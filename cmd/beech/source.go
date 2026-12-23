package main

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/store"
)

func runSource(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("unknown command\n" + usage)
	}
	flags := flag.NewFlagSet("source "+args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var ref string
	var asJSON bool
	var want int
	switch args[0] {
	case "add":
		flags.StringVar(&ref, "ref", "", "")
		want = 1
	case "list":
		flags.BoolVar(&asJSON, "json", false, "")
	case "show":
		flags.BoolVar(&asJSON, "json", false, "")
		want = 1
	default:
		return errors.New("unknown command\n" + usage)
	}
	values, err := parseWant(flags, args[1:], want)
	if err != nil {
		return err
	}
	if args[0] == "add" {
		return addSource(ctx, values[0], ref)
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	if args[0] == "list" {
		return listSources(os.Stdout, home, asJSON)
	}
	snapshot, err := home.Load(values[0])
	if err != nil {
		return err
	}
	if asJSON {
		return printJSON(os.Stdout, snapshot)
	}
	describe(os.Stdout, snapshot)
	return nil
}

// parse reads flags and arguments in any order, because the flag package stops at the first argument.
func parse(flags *flag.FlagSet, args []string) ([]string, error) {
	var values []string
	for rest := args; ; rest = flags.Args()[1:] {
		if err := flags.Parse(rest); err != nil {
			return nil, fmt.Errorf("%w\n%s", err, usage)
		}
		if flags.NArg() == 0 {
			return values, nil
		}
		values = append(values, flags.Arg(0))
	}
}

func parseWant(flags *flag.FlagSet, args []string, want int) ([]string, error) {
	values, err := parse(flags, args)
	if err == nil && len(values) != want {
		err = fmt.Errorf("%s needs %d argument(s), not %d\n%s", flags.Name(), want, len(values), usage)
	}
	return values, err
}

func addSource(ctx context.Context, address, ref string) (err error) {
	if err := requireTerminal(); err != nil {
		return err
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	candidate, err := home.Prepare(ctx, address, ref)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, candidate.Close()) }()

	describe(os.Stdout, candidate.Snapshot)
	name := candidate.Snapshot.Marketplace.Name
	found, err := newRuntimes(ctx, os.Stdout, home, candidate.Snapshot)
	if err != nil {
		return err
	}
	if err := confirm(ctx, "Type yes to approve and activate this snapshot: "); err != nil {
		return err
	}
	if err := home.Activate(ctx, candidate); err != nil {
		return err
	}
	line(os.Stdout, "Added the marketplace %s.", name)
	if err := recordRuntimes(ctx, home, found); err != nil {
		return fmt.Errorf("the marketplace is added, but its runtimes are not recorded: %w", err)
	}
	return nil
}

type listed struct {
	Marketplace string `json:"marketplace"`
	store.Source
}

func listSources(out io.Writer, home store.Store, asJSON bool) error {
	sources, err := home.Sources()
	if err != nil {
		return err
	}
	list := []listed{}
	for name, source := range sources {
		list = append(list, listed{name, source})
	}
	slices.SortFunc(list, func(a, b listed) int { return strings.Compare(a.Marketplace, b.Marketplace) })
	if asJSON {
		return printJSON(out, list)
	}
	if len(list) == 0 {
		line(out, "No marketplace is added.")
	}
	for _, source := range list {
		ref := ""
		if source.Ref != "" {
			ref = " ref " + source.Ref
		}
		line(out, "%s  %s  %s%s", source.Marketplace, source.Active, source.Address, ref)
	}
	return nil
}

func printJSON(out io.Writer, value any) error {
	data, err := json.Marshal(value, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return fmt.Errorf("encode the answer: %w", err)
	}
	if _, err := fmt.Fprintln(out, escapeLines(string(data))); err != nil {
		return fmt.Errorf("print the answer: %w", err)
	}
	return nil
}

var runnable = []string{"hook", "mcp-server", "mcp-bundle", "lsp-server", "monitor", "program", "workflow", "module"}

// describe shows what a person approves: what can run, the licenses and what Beech does not support.
func describe(out io.Writer, snapshot store.Snapshot) {
	market := snapshot.Marketplace
	line(out, "Marketplace %s", market.Name)
	if market.Owner != "" {
		line(out, "  owner: %s", market.Owner)
	}
	if market.Description != "" {
		line(out, "  %s", market.Description)
	}
	line(out, "  source: %s", snapshot.Source)
	for _, commit := range snapshot.Commits {
		line(out, "  commit: %s", commit.Commit)
	}
	line(out, "  snapshot: %s", snapshot.ID)
	for _, component := range market.Unsupported {
		line(out, "  not supported: %s %s", component.Kind, component.Name)
	}
	for _, pkg := range market.Packages {
		describePackage(out, market.Name, pkg)
	}
}

func describePackage(out io.Writer, market string, pkg pkgformat.Package) {
	line(out, "")
	if pkg.Unavailable != "" {
		line(out, "Package %s@%s is not available: %s", pkg.Name, market, pkg.Unavailable)
		return
	}
	line(out, "Package %s@%s, version %s", pkg.Name, market, pkg.Version)
	if pkg.Description != "" {
		line(out, "  %s", pkg.Description)
	}
	license := pkg.License
	if license == "" {
		license = "not declared"
	}
	line(out, "  license: %s", license)
	for _, dependency := range pkg.Dependencies {
		version := ""
		if dependency.Version != "" {
			version = ", version " + dependency.Version
		}
		line(out, "  depends on: %s@%s%s", dependency.Name, dependency.Marketplace, version)
	}
	for _, component := range pkg.Components {
		if slices.Contains(runnable, component.Kind) {
			line(out, "  can run%s: %s", support(component.Kind), describeComponent(component))
		}
	}
	for _, item := range pkg.Items {
		if item.InlineShell {
			line(out, "  can run: inline shell in the %s %s:%s (%s)", item.Kind, pkg.Name, item.Name, item.File)
		}
	}
	for _, item := range pkg.Items {
		for _, file := range item.Executables {
			line(out, "  can run: executable file %s in the %s %s:%s", file, item.Kind, pkg.Name, item.Name)
		}
	}
	for _, item := range pkg.Items {
		if item.Broken != "" {
			line(out, "  broken, not offered: %s %s:%s (%s): %s", item.Kind, pkg.Name, item.Name, item.File, item.Broken)
			continue
		}
		var marks string
		if item.PersonOnly {
			marks += " [only a person can run it]"
		}
		if len(item.AllowedTools) > 0 {
			marks += " [asks for: " + strings.Join(item.AllowedTools, ", ") + "]"
		}
		if len(item.Unsupported) > 0 {
			marks += " [not supported: " + strings.Join(item.Unsupported, ", ") + "]"
		}
		line(out, "  %s %s:%s%s: %s", item.Kind, pkg.Name, item.Name, marks, item.Description)
	}
	for _, component := range pkg.Components {
		if !slices.Contains(runnable, component.Kind) {
			line(out, "  not supported: %s", describeComponent(component))
		}
	}
}

func support(kind string) string {
	if kind == "program" {
		return "" // reason: "beech run" starts it
	}
	return ", not supported yet"
}

func describeComponent(component pkgformat.Component) string {
	text := component.Kind + " " + component.Name
	if component.File != "" {
		text += " (" + component.File + ")"
	}
	if component.Declaration != nil {
		text += ": " + string(component.Declaration)
	}
	return text
}

// line prints one line. Text from a package cannot start a new one or control the terminal.
func line(out io.Writer, format string, args ...any) {
	// reason: a terminal that is gone cannot get an error either, and the question after this fails
	_, _ = fmt.Fprintln(out, escape(fmt.Sprintf(format, args...)))
}
