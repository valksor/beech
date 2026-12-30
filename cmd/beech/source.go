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
	"github.com/valksor/beech/internal/manage"
	"github.com/valksor/beech/internal/store"
)

func runSource(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("unknown command\n" + usage)
	}
	if args[0] == "validate" {
		return runSourceValidate(ctx, os.Stdout, args[1:])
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
	case "update", "rollback", "rename", "remove", "follow", "unfollow":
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
	case "rename":
		return renamePackages(ctx, values[0], false)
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
	// Unapproved is what this Beech can use only after a new approval of the same commit.
	Unapproved []string `json:"unapproved,omitempty"`
	// Chosen are the packages of other repositories that a person chose.
	Chosen []string `json:"chosen,omitzero"`
}

// shownSourceOf is a source as "source show --json" gives it.
func shownSourceOf(name string, source store.Source, snapshot store.Snapshot) shownSource {
	redact(snapshot.Marketplace) // reason: this copy is only shown
	return shownSource{
		Snapshot: snapshot, Previous: source.Previous, Follow: source.Follow, Paused: source.Paused,
		LastCheck: source.LastCheck, LastError: source.LastError, Waiting: source.Waiting, Applied: source.Applied,
		Chosen: source.Chosen, Unapproved: snapshot.Waits(),
	}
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
		return printJSON(out, shownSourceOf(name, source, snapshot))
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
	for _, note := range catalog.SourceNotes(name, source, snapshot.Waits()) {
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

func addSource(ctx context.Context, address, ref, given string, packages []string) (err error) {
	if err := requireTerminal(); err != nil {
		return err
	}
	m, err := openManager()
	if err != nil {
		return err
	}
	source := manage.NewSource{Address: address, Ref: ref, Name: given, Packages: packages}
	change, err := m.AddSource(reading(ctx), source, func(proposal string) (string, error) {
		answer, err := ask(ctx, fmt.Sprintf("The source has no marketplace file. Give it a name, or press Enter for %q: ",
			proposal))
		return cmp.Or(answer, proposal), err
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, change.Close()) }()
	return settle(ctx, change)
}

type listed struct {
	Marketplace string `json:"marketplace"`
	store.Source
	// Unapproved is that of shownSource.
	Unapproved   []string `json:"unapproved,omitempty"`
	ScanWarnings []string `json:"scan_warnings,omitempty"`
}

func listSources(out io.Writer, home store.Store, asJSON bool) error {
	sources, err := home.Sources()
	if err != nil {
		return err
	}
	list := []listed{}
	for name, source := range sources {
		// reason: "source show" and "show" say why a snapshot cannot be read, and the list still has its source
		snapshot, _ := home.Snapshot(name, source)
		list = append(list, listed{name, source, snapshot.Waits(), snapshot.ScanWarnings})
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
		show(out, func(l *manage.Lines) { manage.PrintScanWarnings(l, source.ScanWarnings) })
		for _, note := range catalog.SourceNotes(source.Marketplace, source.Source, source.Unapproved) {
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

// line prints one line. Text from a package cannot start a new one or control the terminal.
func line(out io.Writer, format string, args ...any) {
	// reason: a terminal that is gone cannot get an error either, and the question after this fails
	_, _ = fmt.Fprintln(out, escape(fmt.Sprintf(format, args...)))
}
