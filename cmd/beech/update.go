package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/store"
)

func updateSource(ctx context.Context, name string) error {
	return switchSource(ctx, name, func(ctx context.Context, home store.Store) (*store.Candidate, error) {
		return home.PrepareUpdate(ctx, name)
	})
}

// switchSource shows what changes in a new candidate of an added marketplace, asks, and activates it.
func switchSource(
	ctx context.Context, name string, prepare func(context.Context, store.Store) (*store.Candidate, error),
) (err error) {
	if err := requireTerminal(); err != nil {
		return err
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	source, err := home.Source(name)
	if err != nil {
		return err
	}
	candidate, err := prepare(reading(ctx), home)
	if err != nil {
		// A new name is a reason that a check can find, and this command cannot show the commit of it.
		printWaiting(os.Stdout, source)
		return err
	}
	defer func() { err = errors.Join(err, candidate.Close()) }()

	before := *candidate.Before
	if candidate.SameChoice() {
		line(os.Stdout, "The marketplace %s is up to date: commit %s.", name, candidate.Snapshot.Commits[0].Commit)
		return nil
	}
	old, err := home.Snapshot(name, before)
	if err != nil {
		return err
	}
	if err := printDiff(ctx, os.Stdout, candidate, old); err != nil {
		return err
	}
	found, err := newRuntimes(ctx, os.Stdout, home, candidate.Snapshot)
	if err != nil {
		return err
	}
	// The summary is last, so that it is on the screen at the question.
	if err := summarize(os.Stdout, home, old, candidate.Snapshot); err != nil {
		return err
	}
	printWaiting(os.Stdout, before)
	if err := confirm(ctx, "Type yes to approve and activate this snapshot: "); err != nil {
		return err
	}
	if err := home.Activate(ctx, candidate); err != nil {
		return err
	}
	line(os.Stdout, "Updated the marketplace %s. To go back, run: beech source rollback %s", name, name)
	cleanup(ctx, home)
	if err := recordRuntimes(ctx, home, found); err != nil {
		return fmt.Errorf("the marketplace is updated, but its runtimes are not recorded: %w", err)
	}
	printMissing(os.Stdout, home, name)
	return nil
}

func rollbackSource(ctx context.Context, name string) error {
	if err := requireTerminal(); err != nil {
		return err
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	source, previous, err := home.Previous(name)
	if err != nil {
		return err
	}
	active, err := home.Snapshot(name, source)
	if err != nil {
		return err
	}
	if err := summarize(os.Stdout, home, active, previous); err != nil {
		return err
	}
	if source.Follow {
		line(os.Stdout, "")
		line(os.Stdout, "The marketplace is followed. A yes also pauses that, until \"beech source follow %s\".", name)
	}
	if err := confirm(ctx, "Type yes to go back to the previous snapshot: "); err != nil {
		return err
	}
	if err := home.Rollback(ctx, name, source); err != nil {
		return err
	}
	line(os.Stdout, "Rolled back the marketplace %s.", name)
	cleanup(ctx, home)
	return nil
}

func printDiff(ctx context.Context, out io.Writer, candidate *store.Candidate, old store.Snapshot) error {
	diff, err := candidate.Diff(ctx, old)
	if err != nil {
		return err
	}
	for text := range bytes.SplitSeq(bytes.TrimSuffix(diff, []byte("\n")), []byte("\n")) {
		line(out, "%s", text)
	}
	return nil
}

// printWaiting shows why a check did not apply a commit.
func printWaiting(out io.Writer, source store.Source) {
	if source.Waiting == nil {
		return
	}
	line(out, "")
	line(out, "A check did not apply commit %s without your approval, because:", source.Waiting.Commit)
	for _, reason := range source.Waiting.Reasons {
		line(out, "  %s", reason)
	}
}

func followSource(ctx context.Context, name string, follow bool) error {
	if err := requireTerminal(); err != nil {
		return err
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	source, err := home.Source(name)
	if err != nil {
		return err
	}
	switch {
	case follow && source.Follow && !source.Paused:
		line(os.Stdout, "The marketplace %s is followed already.", name)
		return nil
	case !follow && !source.Follow:
		line(os.Stdout, "The marketplace %s is not followed.", name)
		return nil
	}
	ref := ""
	if source.Ref != "" {
		ref = ", ref " + source.Ref
	}
	line(os.Stdout, "Marketplace %s, source %s%s", name, source.Address, ref)
	question, done := "Type yes to stop following it: ", "No longer following the marketplace %s."
	if follow {
		line(os.Stdout, "A followed marketplace is updated in the background, while \"beech mcp\" runs.")
		line(os.Stdout, "Each person who can push to the source can change code that runs with your permissions, "+
			"without your approval.")
		if source.Paused {
			line(os.Stdout, "It is paused after a rollback. A yes resumes it, and the next check can apply "+
				"the commit that you rolled back from.")
		}
		question, done = "Type yes to follow this marketplace: ", "Following the marketplace %s."
	}
	if err := confirm(ctx, question); err != nil {
		return err
	}
	if err := home.SetFollow(ctx, name, source, follow); err != nil {
		return err
	}
	line(os.Stdout, done, name)
	return nil
}

// cleanup follows each change of the store. The change has succeeded, so a failure is only a warning.
func cleanup(ctx context.Context, home store.Store) {
	if err := errors.Join(home.Cleanup(ctx), tidy(home)); err != nil {
		// reason: a warning that cannot be printed changes nothing
		_, _ = fmt.Fprintln(os.Stderr, escapeLines("beech: warning: the cleanup failed: "+err.Error()))
	}
}

// configured reads config.json for a message. A broken file is shown, and the last valid copy applies.
func configured(out io.Writer, home store.Store) config.Config {
	settings, err := config.Load(home.Dir())
	if err != nil {
		line(out, "problem: %v", err)
	}
	return settings
}

// summarize shows what changes from old to next, and each rule and role that names what next does not have.
func summarize(out io.Writer, home store.Store, old, next store.Snapshot) error {
	changes, err := store.Compare(old, next)
	if err != nil {
		return err
	}
	market := next.Marketplace.Name
	line(out, "")
	line(out, "Summary of the change of the marketplace %s:", market)
	for _, commit := range old.Commits {
		line(out, "  old commit: %s", commitText(commit))
	}
	for _, commit := range next.Commits {
		line(out, "  new commit: %s", commitText(commit))
	}
	if len(changes) == 0 {
		line(out, "Nothing in the packages changed.")
	}
	for _, change := range changes {
		line(out, "")
		printChange(out, market, change)
	}
	printUnchosenDependencies(out, next)
	missing := func(ref config.Ref) bool { return ref.Marketplace == market && !has(next, ref) }
	mentions := configured(out, home).Mentions(missing)
	if len(mentions) > 0 {
		line(out, "")
	}
	for _, mention := range mentions {
		for _, ref := range mention.Refs {
			line(out, "%s names %s, which the new snapshot does not have", mention.Where(), ref)
		}
	}
	return nil
}

// has reports whether a snapshot has the package or the item of a reference.
func has(snapshot store.Snapshot, ref config.Ref) bool {
	return slices.ContainsFunc(snapshot.Marketplace.Packages, func(pkg pkgformat.Package) bool {
		return pkg.Name == ref.Package && pkg.Unavailable == "" && catalog.Has(pkg, ref)
	})
}

func printChange(out io.Writer, market string, change store.PackageChange) {
	old, next := change.Old, change.New
	switch {
	case old == nil:
		line(out, "Added:")
		describePackage(out, market, *next)
		return
	case next == nil:
		line(out, "Removed: package %s@%s", change.Name, market)
		return
	case next.NotChosen:
		line(out, "Package %s@%s is no longer chosen, and is %s", change.Name, market, next.Unavailable)
		return
	case old.NotChosen && next.Unavailable != "":
		line(out, "Package %s@%s is not available: %s", change.Name, market, next.Unavailable)
		return
	case next.Unavailable != "":
		line(out, "Package %s@%s is no longer available: %s", change.Name, market, next.Unavailable)
		return
	case old.NotChosen:
		line(out, "Chosen:")
		describePackage(out, market, *next)
		return
	case old.Unavailable != "":
		line(out, "Available again:")
		describePackage(out, market, *next)
		return
	}
	line(out, "Changed: package %s@%s", change.Name, market)
	printOrigin(out, old.Origin, next.Origin)
	if old.Version != next.Version {
		line(out, "  version: %s to %s", declared(old.Version), declared(next.Version))
	}
	if old.Layout != next.Layout {
		line(out, "  layout: %s to %s", cmp.Or(old.Layout, "claude"), cmp.Or(next.Layout, "claude"))
	}
	if old.License != next.License {
		line(out, "  license: %s to %s", declared(old.License), declared(next.License))
	}
	printDelta(out, change.Dependencies, oneLine(dependencyText))
	printDelta(out, change.Components, func(component pkgformat.Component) []string {
		return componentLines(component, next.Layout)
	})
	for _, text := range privacyLines(*next) {
		line(out, "  %s", text)
	}
	printDelta(out, change.InlineShell, oneLine(func(item pkgformat.Item) string { return inlineText(change.Name, item) }))
	printDelta(out, change.Programs, oneLine(func(p store.Program) string {
		return executableText(change.Name, p.Item, p.File)
	}))
	for _, pair := range change.Items.Changed {
		if pair.Old.PersonOnly != pair.New.PersonOnly {
			what := "removed"
			if pair.New.PersonOnly {
				what = "added"
			}
			line(out, "  %s the mark [only a person can run it]: %s %s:%s", what, pair.New.Kind, change.Name, pair.New.Name)
		}
	}
	printDelta(out, change.Items, oneLine(func(item pkgformat.Item) string { return itemText(change.Name, item) }))
	for _, file := range change.Files.Added {
		line(out, "  added file: %s%s", file.Path, fileKind(file.File))
	}
	for _, file := range change.Files.Removed {
		line(out, "  removed file: %s%s", file.Path, fileKind(file.File))
	}
	for _, pair := range change.Files.Changed {
		line(out, "  changed file: %s (%s)", pair.New.Path, fileDifference(pair.Old.File, pair.New.File))
	}
}

func printDelta[T any](out io.Writer, delta store.Delta[T], text func(T) []string) {
	each := func(label string, value T) {
		for _, one := range text(value) {
			line(out, "  %s: %s", label, one)
		}
	}
	for _, value := range delta.Added {
		each("added", value)
	}
	for _, value := range delta.Removed {
		each("removed", value)
	}
	for _, pair := range delta.Changed {
		each("changed", pair.New)
		if !slices.Equal(text(pair.Old), text(pair.New)) {
			for _, one := range text(pair.Old) {
				line(out, "    was: %s", one)
			}
		}
	}
}

// oneLine is for what printDelta shows in one line.
func oneLine[T any](text func(T) string) func(T) []string {
	return func(value T) []string { return []string{text(value)} }
}

func commitText(commit store.Commit) string {
	if commit.Package == "" {
		return commit.Commit
	}
	return fmt.Sprintf("%s (package %s, from %s)", commit.Commit, commit.Package, commit.Source)
}

func printOrigin(out io.Writer, old, next *pkgformat.Origin) {
	if was, now := originText(old), originText(next); was != now {
		line(out, "  %s", now)
		line(out, "    was: %s", was)
	}
}

// originText says where the files of a package are from.
func originText(origin *pkgformat.Origin) string {
	if origin == nil {
		return "from: the marketplace folder"
	}
	text := "from: " + origin.Address
	if origin.Path != "" {
		text += ", path " + origin.Path
	}
	if origin.Ref != "" {
		text += ", ref " + origin.Ref
	}
	text += ", commit " + origin.Commit
	if origin.SHA != "" {
		text += " (pinned by the entry)"
	}
	if origin.Fetched != "" {
		text += ", read through " + origin.Fetched
	}
	return text
}

func declared(value string) string {
	if value == "" {
		return "not declared"
	}
	return value
}

func fileKind(file store.File) string {
	switch {
	case file.Target != "":
		return " (link to " + file.Target + ")"
	case file.Executable():
		return " (executable)"
	}
	return ""
}

func fileDifference(old, next store.File) string {
	if old.Target != "" && next.Target != "" {
		return "link from " + old.Target + " to " + next.Target
	}
	var parts []string
	if old.Sum != next.Sum {
		parts = append(parts, "content")
	}
	if old.Mode != next.Mode {
		parts = append(parts, "mode "+old.Mode+" to "+next.Mode)
	}
	return strings.Join(parts, ", ")
}
