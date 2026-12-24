package catalog

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/store"
)

// Needing says which rules turn on a package that needs target. A source that cannot be read is an error.
func Needing(home store.Store, rules []config.Rule, target string) ([]string, error) {
	sources, err := home.Sources()
	if err != nil {
		return nil, err
	}
	var failed []error
	packages := installedPackages(home, sources, func(err error) { failed = append(failed, err) })
	if len(failed) > 0 {
		return nil, errors.Join(failed...)
	}
	// What a global rule turns off is off in each directory.
	var everywhere []string
	for _, rule := range rules {
		if rule.Global {
			everywhere = append(everywhere, rule.Off...)
		}
	}
	var result []string
	for _, rule := range rules {
		rule.Off = slices.Concat(rule.Off, everywhere)
		r := newResolution(packages)
		r.apply([]config.Rule{rule})
		on := maps.Clone(r.on)
		for text := range r.items {
			if ref, err := config.ParseRef(text); err == nil && r.off[text] == "" && r.has(ref) {
				on[ref.PackageRef()] = true
			}
		}
		for _, key := range slices.Sorted(maps.Keys(on)) {
			entry := packages[key]
			if key != target && entry.pkg.Unavailable == "" && r.off[key] == "" && r.broken(key) == "" &&
				r.dependsOn(key, target) {
				result = append(result, fmt.Sprintf("the rule %q turns on %s, which needs it", rule.Name, key))
			}
		}
	}
	return result, nil
}

func newResolution(packages map[string]installed) resolution {
	return resolution{
		packages: packages, on: map[string]bool{}, off: map[string]string{},
		items: map[string]bool{}, named: map[string]bool{}, reasons: map[string]string{},
	}
}

// installedPackages reads each source. problem gets the sources that cannot be read.
func installedPackages(home store.Store, sources map[string]store.Source, problem func(error)) map[string]installed {
	packages := map[string]installed{}
	for _, market := range slices.Sorted(maps.Keys(sources)) {
		snapshot, err := home.Snapshot(market, sources[market])
		if err != nil {
			problem(err)
			continue
		}
		for _, pkg := range snapshot.Marketplace.Packages {
			packages[pkg.Name+"@"+market] = installed{market, snapshot.Dir, pkg, sources[market].Address}
		}
	}
	return packages
}

// has reports whether the item of the reference is installed.
func (r *resolution) has(ref config.Ref) bool {
	return slices.ContainsFunc(r.packages[ref.PackageRef()].pkg.Items, func(i pkgformat.Item) bool {
		return i.Kind == ref.Kind && i.Name == ref.Name
	})
}
