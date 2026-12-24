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
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/servers"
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
	case "update", "rollback", "remove", "follow", "unfollow":
		want = 1
	default:
		return errors.New("unknown command\n" + usage)
	}
	values, err := parseWant(flags, args[1:], want)
	if err != nil {
		return err
	}
	switch args[0] {
	case "add":
		return addSource(ctx, values[0], ref)
	case "update":
		return updateSource(ctx, values[0])
	case "rollback":
		return rollbackSource(ctx, values[0])
	case "remove":
		return removeSource(ctx, values[0])
	case "follow":
		return followSource(ctx, values[0], true)
	case "unfollow":
		return followSource(ctx, values[0], false)
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	if args[0] == "list" {
		return listSources(os.Stdout, home, asJSON)
	}
	return showSource(os.Stdout, home, values[0], asJSON)
}

type shownSource struct {
	store.Snapshot
	// Previous is the snapshot that a rollback goes back to.
	Previous  string         `json:"previous,omitempty"`
	Follow    bool           `json:"follow,omitzero"`
	Paused    bool           `json:"paused,omitzero"`
	LastCheck time.Time      `json:"last_check,omitzero"`
	LastError string         `json:"last_error,omitempty"`
	Waiting   *store.Waiting `json:"waiting,omitzero"`
	Applied   []store.Change `json:"applied,omitzero"`
}

func showSource(out io.Writer, home store.Store, name string, asJSON bool) error {
	source, err := home.Source(name)
	if err != nil {
		return err
	}
	snapshot, err := home.Snapshot(name, source)
	if err != nil {
		return err
	}
	if asJSON {
		// This copy is only shown.
		for _, pkg := range snapshot.Marketplace.Packages {
			for i := range pkg.Components {
				if declared := pkg.Components[i].Declaration; declared != nil {
					pkg.Components[i].Declaration = servers.Shown(declared)
				}
			}
		}
		return printJSON(out, shownSource{
			Snapshot: snapshot, Previous: source.Previous, Follow: source.Follow, Paused: source.Paused,
			LastCheck: source.LastCheck, LastError: source.LastError, Waiting: source.Waiting, Applied: source.Applied,
		})
	}
	describe(out, snapshot)
	if source.Previous != "" {
		line(out, "")
		line(out, "Previous snapshot: %s", source.Previous)
	}
	if source.Follow {
		line(out, "")
		line(out, "Followed: a new commit is applied without your approval, except when it needs one.")
	}
	for _, note := range catalog.SourceNotes(name, source) {
		line(out, "%s", note)
	}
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
	printRulesFor(os.Stdout, home, candidate.Snapshot)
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
	cleanup(ctx, home)
	if err := recordRuntimes(ctx, home, found); err != nil {
		return fmt.Errorf("the marketplace is added, but its runtimes are not recorded: %w", err)
	}
	printMissing(os.Stdout, home, name)
	return nil
}

// printRulesFor lists the rules that already name a package of the new marketplace, so that they apply after a yes.
func printRulesFor(out io.Writer, home store.Store, snapshot store.Snapshot) {
	market := snapshot.Marketplace.Name
	mentions := configured(out, home).Mentions(func(ref config.Ref) bool {
		return ref.Marketplace == market && has(snapshot, config.Ref{Package: ref.Package, Marketplace: market})
	})
	mentions = slices.DeleteFunc(mentions, func(m config.Mention) bool { return !m.Rule })
	if len(mentions) == 0 {
		return
	}
	line(out, "")
	line(out, "Rules that already name a package of this marketplace, and apply after a yes:")
	for _, mention := range mentions {
		line(out, "  %s: %s", mention.Where(), strings.Join(mention.Refs, ", "))
	}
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
		if source.Previous != "" {
			ref += "  previous " + source.Previous
		}
		if source.Follow {
			ref += "  followed"
		}
		line(out, "%s  %s  %s%s", source.Marketplace, source.Active, source.Address, ref)
		for _, note := range catalog.SourceNotes(source.Marketplace, source.Source) {
			line(out, "  %s", note)
		}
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

var runnable = []string{
	"hook", "portable-hook", "mcp-server", "mcp-bundle", "lsp-server", "monitor", "program", "workflow", "module",
}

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
		line(out, "")
		describePackage(out, market.Name, pkg)
	}
}

func describePackage(out io.Writer, market string, pkg pkgformat.Package) {
	if pkg.Unavailable != "" {
		line(out, "Package %s@%s is not available: %s", pkg.Name, market, pkg.Unavailable)
		return
	}
	line(out, "Package %s@%s, version %s", pkg.Name, market, pkg.Version)
	if pkg.Description != "" {
		line(out, "  %s", pkg.Description)
	}
	if pkg.Layout != "" {
		line(out, "  layout: %s", pkg.Layout)
	}
	line(out, "  license: %s", declared(pkg.License))
	for _, dependency := range pkg.Dependencies {
		line(out, "  %s", dependencyText(dependency))
	}
	for _, component := range pkg.Components {
		if slices.Contains(runnable, component.Kind) {
			line(out, "  %s", componentText(component, pkg.Layout))
		}
	}
	for _, item := range pkg.Items {
		if item.InlineShell {
			line(out, "  %s", inlineText(pkg.Name, item))
		}
	}
	for _, item := range pkg.Items {
		for _, file := range item.Executables {
			line(out, "  %s", executableText(pkg.Name, item, file))
		}
	}
	for _, item := range pkg.Items {
		line(out, "  %s", itemText(pkg.Name, item))
	}
	for _, component := range pkg.Components {
		if !slices.Contains(runnable, component.Kind) {
			line(out, "  %s", componentText(component, pkg.Layout))
		}
	}
}

func dependencyName(dependency pkgformat.Dependency) string {
	return dependency.Name + "@" + dependency.Marketplace
}

func dependencyText(dependency pkgformat.Dependency) string {
	text := "depends on: " + dependencyName(dependency)
	if dependency.Version != "" {
		text += ", version " + dependency.Version
	}
	return text
}

func componentText(component pkgformat.Component, layout string) string {
	if slices.Contains(runnable, component.Kind) {
		return "can run" + support(component, layout) + ": " + describeComponent(component)
	}
	return "not supported: " + describeComponent(component)
}

func inlineText(pkg string, item pkgformat.Item) string {
	return fmt.Sprintf("can run: inline shell in the %s %s:%s (%s)", item.Kind, pkg, item.Name, item.File)
}

func executableText(pkg string, item pkgformat.Item, file string) string {
	return fmt.Sprintf("can run: executable file %s in the %s %s:%s", file, item.Kind, pkg, item.Name)
}

func itemText(pkg string, item pkgformat.Item) string {
	if item.Broken != "" {
		return fmt.Sprintf("broken, not offered: %s %s:%s (%s): %s", item.Kind, pkg, item.Name, item.File, item.Broken)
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
	return fmt.Sprintf("%s %s:%s%s: %s", item.Kind, pkg, item.Name, marks, item.Description)
}

func support(component pkgformat.Component, layout string) string {
	switch component.Kind {
	case "program":
		return "" // reason: "beech run" starts it
	case pkgformat.KindServer:
		definition, err := servers.Read(component, layout)
		if err == nil && definition.Transport != servers.SSE {
			return ""
		}
	}
	return ", not supported yet"
}

func describeComponent(component pkgformat.Component) string {
	text := component.Kind + " " + component.Name
	if component.File != "" {
		text += " (" + component.File + ")"
	}
	if component.Declaration != nil {
		text += ": " + string(servers.Shown(component.Declaration))
	}
	return text
}

// line prints one line. Text from a package cannot start a new one or control the terminal.
func line(out io.Writer, format string, args ...any) {
	// reason: a terminal that is gone cannot get an error either, and the question after this fails
	_, _ = fmt.Fprintln(out, escape(fmt.Sprintf(format, args...)))
}
