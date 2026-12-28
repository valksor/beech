package catalog

import (
	"fmt"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/store"
)

// SourceNotes says what a person should know about following a source. An agent cannot act on it.
// waits is Snapshot.Waits of the active snapshot.
func SourceNotes(name string, source store.Source, waits []string) []string {
	var notes []string
	if len(waits) > 0 {
		notes = append(notes, fmt.Sprintf("this Beech can also use %s. You approved the marketplace %s before that. "+
			"Run: beech source update %s", strings.Join(waits, ", "), name, name))
	}
	if source.Waiting != nil {
		notes = append(notes, fmt.Sprintf("the marketplace %s waits for approval of commit %s, because: %s. "+
			"Run: beech source update %s", name, source.Waiting.Commit, strings.Join(source.Waiting.Reasons, "; "), name))
	}
	if source.Paused {
		notes = append(notes, fmt.Sprintf("the marketplace %s is paused after a rollback. To resume, run: "+
			"beech source follow %s", name, name))
	}
	if source.LastError != "" {
		notes = append(notes, fmt.Sprintf("the last check of the marketplace %s failed: %s", name, source.LastError))
	}
	return notes
}

// Offers tells what one marketplace offers on its own, so a dependency on another one is not looked at.
// The reference is to this marketplace, under whatever name it had.
func Offers(market pkgformat.Marketplace) func(config.Ref) bool {
	packages := map[string]installed{}
	for _, pkg := range market.Packages {
		pkg.Dependencies = slices.DeleteFunc(slices.Clone(pkg.Dependencies), func(d pkgformat.Dependency) bool {
			return d.Marketplace != market.Name
		})
		packages[pkg.Name+"@"+market.Name] = installed{pkg: pkg}
	}
	r := newResolution(packages)
	return func(ref config.Ref) bool {
		key := ref.Package + "@" + market.Name
		entry, ok := r.packages[key]
		return ok && entry.pkg.Unavailable == "" && r.broken(key) == "" && offers(entry, ref)
	}
}

// offers reports whether what the reference names in the package can be used.
func offers(entry installed, ref config.Ref) bool {
	switch ref.Kind {
	case "", config.KindProgram:
		return true
	case config.KindHook:
		return Has(entry.pkg, ref)
	case config.KindServer:
		return slices.ContainsFunc(entry.pkg.Components, func(c pkgformat.Component) bool {
			if c.Kind != pkgformat.KindServer || c.Name != ref.Name {
				return false
			}
			return server(entry, c).Broken == ""
		})
	}
	return slices.ContainsFunc(entry.pkg.Items, func(i pkgformat.Item) bool {
		return i.Kind == ref.Kind && i.Name == ref.Name && i.Broken == ""
	})
}
