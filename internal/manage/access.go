package manage

import (
	"slices"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/follow"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/store"
)

// accessLines are what next lets run or reach and old did not. A terminal shows these facts in Diff and Lines.
func accessLines(home store.Store, old, next store.Snapshot) (Lines, error) {
	changes, err := store.Compare(old, next)
	if err != nil {
		return nil, err
	}
	// Not the last valid copy, as for a check: it can lack the newest rule.
	settings, _, unread := config.Read(home.Dir())
	result := Lines(follow.Reasons(old, next, settings, unread))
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
			for _, text := range componentLines(component, pkg.Layout) {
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
	return result, nil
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
