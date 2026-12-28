package manage

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/store"
)

func PrintDiff(ctx context.Context, out *Lines, candidate *store.Candidate, old store.Snapshot) error {
	diff, err := candidate.Diff(ctx, old)
	if err != nil {
		return err
	}
	diffLines(out, diff)
	return nil
}

func diffLines(out *Lines, diff []byte) {
	for text := range bytes.SplitSeq(bytes.TrimSuffix(diff, []byte("\n")), []byte("\n")) {
		line(out, "%s", text)
	}
}

// PrintWaiting shows why a check did not apply a commit.
func PrintWaiting(out *Lines, source store.Source) {
	if source.Waiting == nil {
		return
	}
	line(out, "")
	line(out, "A check did not apply commit %s without your approval, because:", source.Waiting.Commit)
	for _, reason := range source.Waiting.Reasons {
		line(out, "  %s", reason)
	}
}

// configured reads config.json for a message. A broken file is shown, and the last valid copy applies.
func configured(out *Lines, home store.Store) config.Config {
	settings, err := config.Load(home.Dir())
	if err != nil {
		line(out, "problem: %v", err)
	}
	return settings
}

// Summarize shows what changes from old to next, and each rule and role that names what next does not have.
func Summarize(out *Lines, home store.Store, old, next store.Snapshot) error {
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
	PrintScanWarnings(out, next.ScanWarnings)
	if len(changes) == 0 {
		line(out, "Nothing in the packages changed.")
	}
	for _, change := range changes {
		line(out, "")
		PrintChange(out, market, change)
	}
	*out = append(*out, supportLines(old, next)...)
	PrintUnchosenDependencies(out, next)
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

// supportLines are the hooks of unchanged declarations that run on only one side of the change, because one of the
// approvals is of an older Beech.
func supportLines(old, next store.Snapshot) (result Lines) {
	before := map[string]pkgformat.Package{}
	for _, pkg := range old.Marketplace.Packages {
		before[pkg.Name] = pkg
	}
	for _, pkg := range next.Marketplace.Packages {
		was := before[pkg.Name]
		for _, component := range pkg.Components {
			if !slices.ContainsFunc(was.Components, component.SameDeclaration) {
				continue
			}
			// The same declaration gives the same handlers in the same order.
			earlier := pkgformat.Handlers(was.Only(component))
			for i, handler := range pkgformat.Handlers(pkg.Only(component)) {
				if earlier[i].Unsupported != handler.Unsupported {
					line(&result, "%s: %s", pkg.Name, handlerText(handler))
				}
			}
		}
	}
	return result
}

// has reports whether a snapshot has the package or the item of a reference.
func has(snapshot store.Snapshot, ref config.Ref) bool {
	return slices.ContainsFunc(snapshot.Marketplace.Packages, func(pkg pkgformat.Package) bool {
		return pkg.Name == ref.Package && pkg.Unavailable == "" && catalog.Has(pkg, ref)
	})
}

func PrintChange(out *Lines, market string, change store.PackageChange) {
	old, next := change.Old, change.New
	switch {
	case old == nil:
		line(out, "Added:")
		DescribePackage(out, market, *next)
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
		DescribePackage(out, market, *next)
		return
	case old.Unavailable != "":
		line(out, "Available again:")
		DescribePackage(out, market, *next)
		return
	}
	line(out, "Changed: package %s@%s", change.Name, market)
	printOrigin(out, old.Origin, next.Origin)
	if old.Version != next.Version {
		line(out, "  version: %s to %s", Declared(old.Version), Declared(next.Version))
	}
	if old.Layout != next.Layout {
		line(out, "  layout: %s to %s", cmp.Or(old.Layout, "claude"), cmp.Or(next.Layout, "claude"))
	}
	if old.License != next.License {
		line(out, "  license: %s to %s", Declared(old.License), Declared(next.License))
	}
	printDelta(out, change.Dependencies, oneLine(dependencyText))
	printSides(out, change.Components,
		func(component pkgformat.Component) []string { return componentLines(*old, component) },
		func(component pkgformat.Component) []string { return componentLines(*next, component) })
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

func printDelta[T any](out *Lines, delta store.Delta[T], text func(T) []string) {
	printSides(out, delta, text, text)
}

// printSides is printDelta for what the two sides describe in their own way.
func printSides[T any](out *Lines, delta store.Delta[T], before, after func(T) []string) {
	each := func(label string, lines []string) {
		for _, one := range lines {
			line(out, "  %s: %s", label, one)
		}
	}
	for _, value := range delta.Added {
		each("added", after(value))
	}
	for _, value := range delta.Removed {
		each("removed", before(value))
	}
	for _, pair := range delta.Changed {
		was, is := before(pair.Old), after(pair.New)
		each("changed", is)
		if !slices.Equal(was, is) {
			for _, one := range was {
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
	switch {
	case commit.Package == "":
		return commit.Commit
	case commit.Bundle:
		return fmt.Sprintf("SHA-256 %s (MCP bundle of the package %s, from %s)", commit.Commit, commit.Package, commit.Source)
	}
	return fmt.Sprintf("%s (package %s, from %s)", commit.Commit, commit.Package, commit.Source)
}

func printOrigin(out *Lines, old, next *pkgformat.Origin) {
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
	ref, commit := ", ref ", ", commit "
	if origin.Kind != "" {
		ref, commit = ", version ", ", SHA-256 "
	}
	if origin.Ref != "" {
		text += ref + origin.Ref
	}
	text += commit + origin.Commit
	if origin.SHA != "" {
		text += " (pinned by the entry)"
	}
	if origin.Fetched != "" {
		text += ", read through " + origin.Fetched
	}
	return text
}

func Declared(value string) string {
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
