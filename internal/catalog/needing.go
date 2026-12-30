package catalog

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
)

// Needing says which rules turn on a package that needs target. A source that cannot be read is an error.
func Needing(home store.Store, settings config.Config, target string) ([]string, error) {
	rules := settings.Rules
	sources, err := home.Sources()
	if err != nil {
		return nil, err
	}
	var failed []error
	packages, _, _, _ := installedPackages(home.Snapshot, sources, func(err error) { failed = append(failed, err) })
	if len(failed) > 0 {
		return nil, errors.Join(failed...)
	}
	var result []string
	for _, rule := range rules {
		r := newResolution(packages)
		r.programs = settings.Programs
		r.apply(rulesAt(rule, rules))
		for _, key := range neededByRule(r, rule) {
			entry := packages[key]
			if key != target && entry.pkg.Unavailable == "" && r.broken(key) == "" &&
				r.dependsOn(key, target) {
				result = append(result, fmt.Sprintf("the rule %q turns on %s, which needs it", rule.Name, key))
			}
		}
	}
	return result, nil
}

// rulesAt includes exclusions from rules that apply everywhere this rule applies.
func rulesAt(rule config.Rule, rules []config.Rule) []config.Rule {
	var location scope.Location
	if !rule.Global {
		location, _ = scope.Locate(rule.Directory)
		// A nested Git checkout stops inheritance from the main worktree.
		// Only exclusions that also apply there can prove a dependency unused.
		location.MainDir = ""
	}
	var matching []config.Rule
	for _, other := range rules {
		if other.Name == rule.Name || matchesRule(other, location) {
			matching = append(matching, other)
		}
	}
	return matching
}

func neededByRule(r resolution, rule config.Rule) []string {
	owned := r
	owned.on = map[string]bool{}
	for _, key := range rule.Packages {
		if r.on[key] {
			owned.turnOn(key)
		}
	}
	for _, text := range slices.Concat(rule.Items, rule.RequiredHooks()) {
		if ref, err := config.ParseRef(text); err == nil && r.wantsItem(ref) {
			owned.turnOn(ref.PackageRef())
		}
	}
	return slices.Sorted(maps.Keys(owned.on))
}

func newResolution(packages map[string]installed) resolution {
	return resolution{
		packages: packages, on: map[string]bool{}, off: map[string]string{},
		items: map[string]bool{}, named: map[string]bool{}, reasons: map[string]string{}, required: map[string]string{},
	}
}

// installedPackages keeps the order too, because the server names depend on it. marketOnly are the components that
// belong to no package, by marketplace.
func installedPackages(
	read func(string, store.Source) (store.Snapshot, error), sources map[string]store.Source, problem func(error),
) (
	packages map[string]installed, order []string, marketOnly map[string][]pkgformat.Component, waits map[string][]string,
) {
	packages, marketOnly = map[string]installed{}, map[string][]pkgformat.Component{}
	waits = map[string][]string{}
	for _, market := range slices.Sorted(maps.Keys(sources)) {
		snapshot, err := read(market, sources[market])
		if err != nil {
			problem(err)
			continue
		}
		marketOnly[market], waits[market] = snapshot.Marketplace.Unsupported, snapshot.Waits()
		for _, pkg := range snapshot.Marketplace.Packages {
			key := pkg.Name + "@" + market
			packages[key] = installed{
				market: market, dir: snapshot.Dir, pkg: pkg, source: sources[market].Address,
				revision: snapshot.Revision(pkg.Name), use: sources[market],
			}
			order = append(order, key)
		}
	}
	return packages, order, marketOnly, waits
}

// has reports whether what the reference names in its package is installed, or declared for its source.
func (r *resolution) has(ref config.Ref) bool {
	entry := r.packages[ref.PackageRef()]
	if ref.Kind == config.KindProgram {
		declared, ok := r.programs[ref.Name]
		return ok && declared.Package == ref.PackageRef() && declared.Source == entry.source
	}
	return Has(entry.pkg, ref)
}
