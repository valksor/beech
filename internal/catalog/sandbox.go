package catalog

import (
	"maps"
	"path/filepath"
	"slices"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/store"
)

// Confine adds the sandbox that the rules of this view give a package. It never takes one away, so a caller that has
// two views gets the sandbox of each.
func (v View) Confine(pkg Package) Package {
	pkg = v.required(pkg)
	if pkg.Key == "" {
		return pkg // reason: a server that a person added is in no package, and a rule confines only packages
	}
	if v.blind != "" {
		pkg.Confined, pkg.Unconfinable = true, v.blind
	}
	if slices.ContainsFunc(v.rules, func(rule config.Rule) bool { return v.Sandboxes(rule, pkg.Key) }) {
		pkg.Confined = true
	}
	if grant, ok := v.grants[pkg.Key]; ok && pkg.Confined && grant.Source == pkg.Source {
		pkg.Grant = grant
	}
	return pkg
}

// Sandboxed are the installed packages that the rule puts in the sandbox.
func (v View) Sandboxed(rule config.Rule) []string {
	keys := slices.Sorted(maps.Keys(v.packages))
	return slices.DeleteFunc(keys, func(key string) bool { return !v.Sandboxes(rule, key) })
}

// Sandboxes reports whether the rule names the package in "sandbox", also with "*" for all that it turns on.
func (v View) Sandboxes(rule config.Rule, key string) bool {
	if slices.Contains(rule.Sandbox, key) {
		return true
	}
	if !slices.Contains(rule.Sandbox, config.EachPackage) {
		return false
	}
	return slices.ContainsFunc(slices.Concat(rule.Packages, rule.Items, rule.RequiredHooks()), func(text string) bool {
		ref, err := config.ParseRef(text)
		return err == nil && !ref.Own() && (ref.PackageRef() == key || v.resolved.dependsOn(ref.PackageRef(), key))
	})
}

// Installed is the installed package of the key with its sandbox, and what it declares. ok is false for another key.
func (v View) Installed(key string) (result Package, declared pkgformat.Package, ok bool) {
	entry, ok := v.packages[key]
	if !ok || entry.pkg.Unavailable != "" {
		return Package{}, pkgformat.Package{}, false
	}
	result = v.complete(key, Package{
		Name: entry.pkg.Name,
		Root: store.PackageDir(entry.dir, entry.market, entry.pkg.Name, entry.pkg.Version),
		Data: filepath.Join(v.Home, "data", entry.market, entry.pkg.Name),
	})
	return result, entry.pkg, true
}
