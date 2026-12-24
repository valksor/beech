package main

import (
	"cmp"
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
	"github.com/valksor/beech/internal/hooks"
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
	var ref, name string
	var packages, added, removed []string
	var asJSON bool
	var want int
	switch args[0] {
	case "add":
		flags.StringVar(&ref, "ref", "", "")
		flags.StringVar(&name, "name", "", "")
		repeated(flags, "package", &packages)
		want = 1
	case "choose":
		repeated(flags, "add", &added)
		repeated(flags, "remove", &removed)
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
		return addSource(ctx, values[0], ref, name, packages)
	case "choose":
		return chooseSource(ctx, values[0], added, removed)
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
	// Chosen are the packages of other repositories that a person chose.
	Chosen []string `json:"chosen,omitzero"`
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
		redact(snapshot.Marketplace) // reason: this copy is only shown
		return printJSON(out, shownSource{
			Snapshot: snapshot, Previous: source.Previous, Follow: source.Follow, Paused: source.Paused,
			LastCheck: source.LastCheck, LastError: source.LastError, Waiting: source.Waiting, Applied: source.Applied,
			Chosen: source.Chosen,
		})
	}
	describe(out, snapshot)
	for _, pkg := range snapshot.Marketplace.Packages {
		if pkg.NotChosen {
			line(out, "")
			describePackage(out, name, pkg)
		}
	}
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

// redact changes each declaration to what a person sees.
func redact(market pkgformat.Marketplace) {
	lists := [][]pkgformat.Component{market.Unsupported}
	for _, pkg := range market.Packages {
		lists = append(lists, pkg.Components)
	}
	for _, components := range lists {
		for i := range components {
			if declared := components[i].Declaration; declared != nil {
				components[i].Declaration = servers.Shown(declared)
			}
		}
	}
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

func addSource(ctx context.Context, address, ref, given string, packages []string) (err error) {
	if err := requireTerminal(); err != nil {
		return err
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	candidate, err := home.PrepareNamed(reading(ctx), address, ref, packages, func(proposal string) (string, error) {
		if given != "" {
			return given, nil
		}
		answer, err := ask(ctx, fmt.Sprintf("The source has no marketplace file. Give it a name, or press Enter for %q: ",
			proposal))
		return cmp.Or(answer, proposal), err
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, candidate.Close()) }()
	if market := candidate.Snapshot.Marketplace; given != "" && !market.Loose {
		return fmt.Errorf("--name is only for a source without a marketplace file: this one has the name %q", market.Name)
	}

	if err := candidate.Snapshot.CheckNames(packages, nil); err != nil {
		return err
	}
	describe(os.Stdout, candidate.Snapshot)
	// Without a choice, packages are left out only when there are too many repositories.
	tooMany := len(packages) == 0 && len(candidate.Snapshot.NotChosen()) > 0
	printChoosable(os.Stdout, candidate.Snapshot, tooMany)
	name := candidate.Snapshot.Marketplace.Name
	printRulesFor(os.Stdout, home, candidate.Snapshot)
	found, err := newRuntimes(ctx, os.Stdout, home, candidate.Snapshot)
	if err != nil {
		return err
	}
	question := "Type yes to approve and activate this snapshot: "
	if tooMany {
		question = "Type yes to add the marketplace without them: "
	}
	if err := confirm(ctx, question); err != nil {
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
	if market.Loose {
		line(out, "  The source has no marketplace file. Its skills are one package.")
	}
	if market.Owner != "" {
		line(out, "  owner: %s", market.Owner)
	}
	if market.Description != "" {
		line(out, "  %s", market.Description)
	}
	line(out, "  source: %s", snapshot.Source)
	for _, commit := range snapshot.Commits {
		// The other commits are shown with their packages.
		if commit.Package == "" {
			line(out, "  commit: %s", commit.Commit)
		}
	}
	line(out, "  snapshot: %s", snapshot.ID)
	for _, component := range market.Unsupported {
		line(out, "  not supported: %s %s", component.Kind, component.Name)
	}
	for _, pkg := range market.Packages {
		// A big marketplace has hundreds that are not chosen, so the callers list them in their own way.
		if pkg.NotChosen {
			continue
		}
		line(out, "")
		describePackage(out, market.Name, pkg)
		if pkg.Unavailable == "" {
			printNeeds(out, store.PackageDir(snapshot.Dir, market.Name, pkg.Name, pkg.Version), pkg)
		}
	}
	printUnchosenDependencies(out, snapshot)
}

func describePackage(out io.Writer, market string, pkg pkgformat.Package) {
	if pkg.NotChosen {
		line(out, "Package %s@%s is %s", pkg.Name, market, pkg.Unavailable)
		return
	}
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
	if pkg.Origin != nil {
		line(out, "  %s", originText(pkg.Origin))
	}
	for _, dependency := range pkg.Dependencies {
		line(out, "  %s", dependencyText(dependency))
	}
	describeComponents(out, pkg, true)
	for _, text := range privacyLines(pkg) {
		line(out, "  %s", text)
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
	describeComponents(out, pkg, false)
}

// describeComponents lists those that can run, or all the others.
func describeComponents(out io.Writer, pkg pkgformat.Package, canRun bool) {
	for _, component := range pkg.Components {
		if slices.Contains(runnable, component.Kind) != canRun {
			continue
		}
		for _, text := range componentLines(component, pkg.Layout) {
			line(out, "  %s", text)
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

// componentLines describe a component. A hook has one line for each of its handlers.
func componentLines(component pkgformat.Component, layout string) []string {
	if component.Kind == pkgformat.KindOption {
		return []string{optionLine(component)}
	}
	if component.Kind == "hook" || component.Kind == "portable-hook" {
		single := pkgformat.Package{Layout: layout, Components: []pkgformat.Component{component}}
		var result []string
		for _, handler := range pkgformat.Handlers(single) {
			result = append(result, handlerText(handler))
		}
		if len(result) > 0 {
			return result
		}
		return []string{"not supported: " + describeComponent(component)}
	}
	return []string{componentText(component, layout)}
}

// handlerText is one readable line of a hook: its event, matcher and command.
func handlerText(handler pkgformat.Handler) string {
	text := "hook " + handler.Name
	if handler.Matcher != "" {
		text += " on " + handler.Matcher
	}
	command := handler.Command
	if len(handler.Args) > 0 {
		command = catalog.ShellLine(append([]string{handler.Command}, handler.Args...))
	}
	if command != "" {
		text += ": " + command
	}
	if handler.Unsupported != "" {
		return "not supported: " + text + " (" + handler.Unsupported + ")"
	}
	var marks []string
	if handler.If != "" {
		marks = append(marks, "only if "+handler.If)
	}
	if handler.Timeout > 0 {
		marks = append(marks, fmt.Sprintf("timeout %g s", handler.Timeout))
	}
	if handler.Block {
		marks = append(marks, "blocks when it fails")
	}
	if handler.Async {
		marks = append(marks, asyncNote)
	}
	if len(marks) > 0 {
		text += " [" + strings.Join(marks, "; ") + "]"
	}
	return "can run: " + text
}

// privacyLines say for a package with items that only a person may run which of its hooks do not run.
func privacyLines(pkg pkgformat.Package) []string {
	if !slices.ContainsFunc(pkg.Items, func(i pkgformat.Item) bool { return i.PersonOnly }) {
		return nil
	}
	var withheld []string
	handlers := pkgformat.Handlers(pkg)
	for _, handler := range handlers {
		if handler.Unsupported == "" && hooks.Withheld(catalog.Hook{Handler: handler, Private: true}) {
			withheld = append(withheld, handler.Name)
		}
	}
	if len(handlers) == 0 && !slices.ContainsFunc(pkg.Components, func(c pkgformat.Component) bool {
		return c.Kind == pkgformat.KindServer
	}) {
		return nil
	}
	result := []string{sendsData}
	if len(withheld) > 0 {
		slices.Sort(withheld)
		result = append(result, "Only a person may run some items of this package, so these hooks run only where a "+
			"person can start them (a host with commands, or Claude Code with the entries of Beech), or when a rule names "+
			"them: "+strings.Join(slices.Compact(withheld), ", "))
	}
	return result
}

func componentText(component pkgformat.Component, layout string) string {
	if slices.Contains(runnable, component.Kind) {
		return "can run" + support(component, layout) + ": " + describeComponent(component)
	}
	return "not supported: " + describeComponent(component)
}

func inlineText(pkg string, item pkgformat.Item) string {
	return fmt.Sprintf("can run: inline shell in the %s %s:%s (%s)", item.Kind, pkg, item.Name,
		cmp.Or(item.File, "marketplace entry"))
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
	if len(item.Servers) > 0 {
		marks += " [MCP servers, not started: " + strings.Join(item.Servers, ", ") + "]"
	}
	if len(item.Unsupported) > 0 {
		marks += " [not supported: " + strings.Join(item.Unsupported, ", ") + "]"
	}
	return fmt.Sprintf("%s %s:%s%s: %s", item.Kind, pkg, item.Name, marks, item.Description)
}

func support(component pkgformat.Component, layout string) string {
	if catalog.Runs(component, layout) {
		return ""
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
