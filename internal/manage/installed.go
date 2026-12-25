package manage

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
)

// OwnDefinition reads the declaration of a server that a person added.
func OwnDefinition(settings config.Config, name string) (servers.Definition, error) {
	if _, ok := settings.OwnServers[name]; !ok {
		return servers.Definition{}, fmt.Errorf("no server that you added has the name %q: \"beech server list\" shows "+
			"the servers", name)
	}
	declaration, err := settings.Declaration(name)
	if err != nil {
		return servers.Definition{}, err
	}
	return servers.ReadOwn(catalog.OwnComponent(name, declaration))
}

// Installed is one available package of an added marketplace.
type Installed struct {
	Market, Source string
	Pkg            pkgformat.Package
}

// Key is "<package>@<marketplace>".
func (p Installed) Key() string { return p.Pkg.Name + "@" + p.Market }

// InstalledIn lists the packages of each added marketplace that can be read.
func InstalledIn(home store.Store) ([]Installed, []error) {
	sources, err := home.Sources()
	if err != nil {
		return nil, []error{err}
	}
	var result []Installed
	var problems []error
	for _, market := range slices.Sorted(maps.Keys(sources)) {
		snapshot, err := home.Snapshot(market, sources[market])
		if err != nil {
			problems = append(problems, err)
			continue
		}
		result = append(result, PackagesOf(market, sources[market], snapshot)...)
	}
	return result, problems
}

// PackagesOf are the packages of one marketplace that are available.
func PackagesOf(market string, source store.Source, snapshot store.Snapshot) []Installed {
	var result []Installed
	for _, pkg := range snapshot.Marketplace.Packages {
		if pkg.Unavailable == "" {
			result = append(result, Installed{market, source.Address, pkg})
		}
	}
	return result
}

// FindPackage returns the one installed package that "<package>" or "<package>@<marketplace>" names.
func FindPackage(home store.Store, name string) (Installed, error) {
	packages, problems := InstalledIn(home)
	packages = slices.DeleteFunc(packages, func(p Installed) bool { return name != p.Pkg.Name && name != p.Key() })
	switch len(packages) {
	case 1:
		return packages[0], nil
	case 0:
		return Installed{}, errors.Join(append(problems, fmt.Errorf("no package %q is installed", name))...)
	}
	var keys []string
	for _, p := range packages {
		keys = append(keys, p.Key())
	}
	return Installed{}, fmt.Errorf("%q fits more than one package: %s. Give the full name", name, strings.Join(keys, ", "))
}

func DefinitionOf(found Installed, server string) (servers.Definition, error) {
	var names []string
	for _, component := range found.Pkg.Components {
		if component.Kind != pkgformat.KindServer {
			continue
		}
		if component.Name == server {
			return servers.Read(component, found.Pkg.Layout)
		}
		names = append(names, component.Name)
	}
	has := "none"
	if len(names) > 0 {
		has = strings.Join(names, ", ")
	}
	return servers.Definition{}, fmt.Errorf("%s has no MCP server %q. Its servers: %s", found.Key(), server, has)
}
