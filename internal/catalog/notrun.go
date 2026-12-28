package catalog

import (
	"encoding/json/jsontext"
	"maps"
	"slices"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/servers"
)

// NotRun is a component that Beech lists and does not run.
type NotRun struct {
	Marketplace string `json:"marketplace"`
	// Package is empty for a component of the marketplace itself.
	Package     string         `json:"package"`
	Kind        string         `json:"kind"`
	Name        string         `json:"name"`
	File        string         `json:"file"`
	Digest      string         `json:"digest"`
	Declaration jsontext.Value `json:"declaration,omitzero"`
}

// Runs reports whether Beech runs or reads anything of the component.
func Runs(pkg pkgformat.Package, component pkgformat.Component) bool {
	switch component.Kind {
	case "program", pkgformat.KindOption:
		return true
	case pkgformat.KindServer:
		_, err := servers.Read(component, pkg.Layout)
		return err == nil
	case pkgformat.KindLanguage:
		_, err := servers.ReadLanguage(component)
		return err == nil
	case "hook", "portable-hook":
		return slices.ContainsFunc(pkgformat.Handlers(pkg.Only(component)),
			func(h pkgformat.Handler) bool { return h.Unsupported == "" })
	}
	return false
}

// NotRun lists them for each installed marketplace and package, with each declaration as a person sees it.
func (v View) NotRun() []NotRun {
	result := []NotRun{}
	add := func(market, pkg string, c pkgformat.Component) {
		declaration := c.Declaration
		if declaration != nil {
			declaration = servers.Shown(declaration)
		}
		result = append(result, NotRun{market, pkg, c.Kind, c.Name, c.File, c.Digest, declaration})
	}
	for _, market := range slices.Sorted(maps.Keys(v.marketOnly)) {
		for _, component := range v.marketOnly[market] {
			add(market, "", component)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(v.packages)) {
		entry := v.packages[key]
		for _, component := range entry.pkg.Components {
			if !Runs(entry.pkg, component) {
				add(entry.market, key, component)
			}
		}
	}
	return result
}

// NotRunHere are those of the packages that the rules turn on here and of which the role gives something.
func (v View) NotRunHere() []NotRun {
	on := map[string]bool{}
	for _, entry := range v.Listed() {
		key := entry.Name + "@" + entry.Marketplace
		on[key] = v.gives(key)
	}
	return slices.DeleteFunc(v.NotRun(), func(component NotRun) bool { return !on[component.Package] })
}
