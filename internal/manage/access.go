package manage

import (
	"slices"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/follow"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/store"
)

// accessLines are what next lets run or reach and old did not: first each new dependency and each changed file of a
// package that can run something. A terminal shows these facts in Diff and Lines.
func accessLines(home store.Store, old, next store.Snapshot) (Lines, error) {
	changes, err := store.Compare(old, next)
	if err != nil {
		return nil, err
	}
	// Not the last valid copy, as for a check: it can lack the newest rule.
	settings, _, unread := config.Read(home.Dir())
	result := dependencyAndFileLines(changes)
	// A dependency of another marketplace is a reason too, in the same words.
	for _, reason := range follow.Reasons(old, next, settings, unread) {
		if !slices.Contains(result, reason) {
			result = append(result, reason)
		}
	}
	for _, change := range changes {
		pkg := change.New
		if pkg == nil || pkg.Unavailable != "" {
			continue
		}
		components, inline, programs := change.Components, change.InlineShell, change.Programs
		// Compare gives no difference for a package that is new: all of it is.
		if change.Old == nil || change.Old.Unavailable != "" {
			components.Added = pkg.Components
			for _, item := range pkg.Items {
				if item.InlineShell {
					inline.Added = append(inline.Added, item)
				}
				for _, file := range item.Executables {
					programs.Added = append(programs.Added, store.Program{Item: item, File: file})
				}
			}
		}
		for _, component := range append(slices.Clone(components.Added), newSides(components.Changed)...) {
			if !slices.Contains(runnable, component.Kind) {
				continue
			}
			for _, text := range componentLines(*pkg, component) {
				line(&result, "%s: %s", pkg.Name, text)
			}
		}
		for _, item := range append(slices.Clone(inline.Added), newSides(inline.Changed)...) {
			line(&result, "%s", inlineText(pkg.Name, item))
		}
		for _, program := range append(slices.Clone(programs.Added), newSides(programs.Changed)...) {
			line(&result, "%s", executableText(pkg.Name, program.Item, program.File))
		}
	}
	return append(result, supportLines(old, next)...), nil
}

// dependencyAndFileLines are each new dependency, and then each changed file of a package that can run something.
func dependencyAndFileLines(changes []store.PackageChange) Lines {
	var result, files Lines
	for _, change := range changes {
		pkg := change.New
		if pkg == nil || pkg.Unavailable != "" {
			continue
		}
		var had []pkgformat.Dependency
		if change.Old != nil {
			had = change.Old.Dependencies
		}
		for _, dependency := range pkg.Dependencies {
			if !slices.ContainsFunc(had, func(d pkgformat.Dependency) bool {
				return d.Name == dependency.Name && d.Marketplace == dependency.Marketplace
			}) {
				line(&result, "%s has a new dependency on %s@%s", pkg.Name, dependency.Name, dependency.Marketplace)
			}
		}
		if canRun(*pkg) {
			fileLines(&files, change)
		}
	}
	return append(result, files...)
}

// canRun reports whether the package has something that runs: then each of its files can be a part of it.
func canRun(pkg pkgformat.Package) bool {
	return slices.ContainsFunc(pkg.Components, func(c pkgformat.Component) bool {
		return slices.Contains(runnable, c.Kind)
	}) || slices.ContainsFunc(pkg.Items, func(item pkgformat.Item) bool {
		return item.InlineShell || len(item.Executables) > 0
	})
}

func fileLines(out *Lines, change store.PackageChange) {
	for _, file := range change.Files.Added {
		line(out, "%s: added file: %s%s", change.Name, file.Path, fileKind(file.File))
	}
	for _, file := range change.Files.Removed {
		line(out, "%s: removed file: %s%s", change.Name, file.Path, fileKind(file.File))
	}
	for _, pair := range change.Files.Changed {
		line(out, "%s: changed file: %s (%s)", change.Name, pair.New.Path, fileDifference(pair.Old.File, pair.New.File))
	}
}

func newSides[T any](pairs []store.Pair[T]) []T {
	result := make([]T, 0, len(pairs))
	for _, pair := range pairs {
		result = append(result, pair.New)
	}
	return result
}

// addedSnapshot is what a new marketplace is compared with.
func addedSnapshot(market string) store.Snapshot {
	return store.Snapshot{Marketplace: pkgformat.Marketplace{Name: market}}
}
