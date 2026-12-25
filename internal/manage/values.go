package manage

import (
	"context"
	"fmt"
	"slices"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/upstream"
)

func PrintValues(out *Lines, entries []secrets.Entry) {
	for _, entry := range entries {
		what := "value " + entry.Variable
		if entry.Login {
			what = "login at " + entry.Service
		}
		line(out, "  stored %s for %s%s", what, Holder(entry.Package, entry.Binding), SourceText(entry.Binding))
	}
}

func SourceText(binding secrets.Binding) string {
	if binding.Own() {
		return ""
	}
	return ", source " + binding.Source
}

// Holder names the part of a package that gets a value.
func Holder(pkg string, binding secrets.Binding) string {
	switch {
	case binding.Own() && binding.Origin == "":
		return "the server " + binding.Server + " that you added"
	case binding.Own():
		return "the server " + binding.Server + " that you added, at " + binding.Origin
	case binding.Option:
		return pkg + ", option"
	case binding.Server == "":
		return pkg + ", scripts"
	case binding.Origin == "":
		return pkg + ", server " + binding.Server
	}
	return pkg + ", server " + binding.Server + " at " + binding.Origin
}

// GoneValues are the stored values that go with a marketplace, or with its package pkg. A value stays when another
// added marketplace with the same address has its package.
func GoneValues(home store.Store, sources map[string]store.Source, market, pkg string) ([]secrets.Entry, error) {
	source, added := sources[market]
	entries, err := secrets.Open(home, "").Entries()
	if err != nil || !added {
		return nil, err
	}
	entries = slices.DeleteFunc(entries, func(e secrets.Entry) bool {
		return e.Source != source.Address || (pkg != "" && e.Package != pkg)
	})
	for other, shared := range sources {
		if len(entries) == 0 || other == market || shared.Address != source.Address {
			continue
		}
		snapshot, err := home.Snapshot(other, shared)
		if err != nil {
			return nil, fmt.Errorf("the marketplace %s has the same address, and it cannot be read: %w", other, err)
		}
		entries = slices.DeleteFunc(entries, func(e secrets.Entry) bool {
			return slices.ContainsFunc(snapshot.Marketplace.Packages, func(p pkgformat.Package) bool {
				return p.Name == e.Package
			})
		})
	}
	return entries, nil
}

func RemoveValues(ctx context.Context, home store.Store, entries []secrets.Entry) error {
	if len(entries) == 0 {
		return nil
	}
	return secrets.Open(home, "").Remove(ctx, func(b secrets.Binding) bool {
		return slices.ContainsFunc(entries, func(e secrets.Entry) bool { return e.Binding == b })
	})
}

type Missing struct {
	Package  string `json:"package"`
	Server   string `json:"server"`
	Variable string `json:"variable"`
	// Command sets the value. It is empty for a name that is refused.
	Command string `json:"command,omitempty"`
}

func PrintMissingValues(out *Lines, missing []Missing) {
	if len(missing) == 0 {
		return
	}
	line(out, "missing:")
	for _, value := range missing {
		how := value.Command
		if how == "" {
			how = "Beech does not fill this name, and no value can be stored for it"
		}
		if value.Package == "" {
			line(out, "  %s for the server %s that you added: %s", value.Variable, value.Server, how)
			continue
		}
		line(out, "  %s for %s, server %s: %s", value.Variable, value.Package, value.Server, how)
	}
}

// missingOf is a missing value with the command that sets it. target is what the command names.
func missingOf(pkg, server, target, variable string) Missing {
	value := Missing{Package: pkg, Server: server, Variable: variable}
	if secrets.CheckName(variable) == nil {
		value.Command = "beech secret set " + catalog.ShellWord(target) + " " + catalog.ShellWord(variable)
	}
	return value
}

// MissingValues are the values that the servers of the packages need, and that are neither stored nor given here by
// a rule.
func MissingValues(packages []Installed, entries []secrets.Entry, view catalog.View) (
	missing []Missing, problems []error,
) {
	given := map[string]map[string]string{}
	for _, server := range view.Servers {
		given[server.Ref()] = server.Env
	}
	stored := map[secrets.Binding]bool{}
	for _, entry := range entries {
		stored[entry.Binding] = true
	}
	for _, p := range packages {
		for _, component := range p.Pkg.Components {
			if component.Kind != pkgformat.KindServer {
				continue
			}
			definition, err := servers.Read(component, p.Pkg.Layout)
			if err != nil {
				problems = append(problems, fmt.Errorf("%s: %w", p.Key(), err))
				continue
			}
			binding := secrets.Binding{
				Source: p.Source, Package: p.Pkg.Name, Server: component.Name, Origin: definition.Origin(),
			}
			ruled := given[store.ServerRef(p.Pkg.Name, p.Market, component.Name)]
			for _, name := range definition.Missing(func(name string) bool {
				binding.Variable = name
				_, ok := ruled[name]
				return ok || stored[binding]
			}) {
				missing = append(missing, missingOf(p.Key(), component.Name, p.Key()+":"+component.Name, name))
			}
		}
	}
	return missing, problems
}

// AddedMissing are the values that the servers that a person added need.
func AddedMissing(view catalog.View, entries []secrets.Entry) (missing []Missing, problems []error) {
	for _, server := range view.Servers {
		if !server.Own() {
			continue
		}
		if server.Broken != "" {
			problems = append(problems, fmt.Errorf("%s: %s", server.Ref(), server.Broken))
		}
		for _, name := range upstream.Missing(server, entries) {
			missing = append(missing, missingOf("", server.Name, server.Name, name))
		}
	}
	return missing, problems
}

// printMissing ends the change of a marketplace with what its servers still need.
func (m Manager) printMissing(out *Lines, market string) {
	home := m.Home
	source, err := home.Source(market)
	var snapshot store.Snapshot
	var entries []secrets.Entry
	if err == nil {
		snapshot, err = home.Snapshot(market, source)
	}
	if err == nil {
		entries, err = secrets.Open(home, "").Entries()
	}
	// The change is made, so this is only a report.
	if err != nil {
		line(out, "problem: the missing values cannot be listed: %v", err)
		return
	}
	view := catalog.Resolve(m.Caller)
	for _, text := range view.MissingOptions(market) {
		line(out, "%s", text)
	}
	missing, problems := MissingValues(PackagesOf(market, source, snapshot), entries, view)
	for _, err := range problems {
		line(out, "problem: %v", err)
	}
	PrintMissingValues(out, missing)
}
