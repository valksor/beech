package catalog

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
)

const sseReason = "it uses SSE, which is not supported yet"

// Server is one installed MCP server, and what it is for one caller.
type Server struct {
	// Name is the public name, which no other server of this Beech has.
	Name                 string
	Package, Marketplace string
	// Declared is the name in the package, and Source the address of the marketplace.
	Declared, Source string
	// Definition is as declared, and empty when Broken is set.
	Definition servers.Definition
	// Digest is of the declaration.
	Digest  string
	Folders servers.Folders
	// Broken says why the declaration cannot be used.
	Broken string
	// Allowed, Matched and Reason are as those of an item.
	Allowed, Matched bool
	Reason           string
}

// Offered reports whether an agent gets the server.
func (s Server) Offered() bool { return s.Reason == "" }

// PackageName is "<package>@<marketplace>".
func (s Server) PackageName() string { return s.Package + "@" + s.Marketplace }

// Ref is the reference that rules, roles and approvals use.
func (s Server) Ref() string { return store.ServerRef(s.Package, s.Marketplace, s.Declared) }

// Has reports whether the package has what the reference names in it.
func Has(pkg pkgformat.Package, ref config.Ref) bool {
	switch ref.Kind {
	case "":
		return true
	case config.KindServer:
		return slices.ContainsFunc(pkg.Components, func(c pkgformat.Component) bool {
			return c.Kind == pkgformat.KindServer && c.Name == ref.Name
		})
	}
	return slices.ContainsFunc(pkg.Items, func(i pkgformat.Item) bool {
		return i.Kind == ref.Kind && i.Name == ref.Name
	})
}

// servers lists the installed servers in the order of the packages. refusal is that of Resolve.
func (r *resolution) servers(order []string, home store.Store, project string,
	refusal func(key, ref, broken string) string,
) []Server {
	var result []Server
	for _, key := range order {
		entry := r.packages[key]
		if entry.pkg.Unavailable != "" {
			continue
		}
		for _, component := range entry.pkg.Components {
			if component.Kind != pkgformat.KindServer {
				continue
			}
			found := server(entry, component)
			found.Folders = servers.Folders{
				Root:    store.PackageDir(entry.dir, entry.market, entry.pkg.Name, entry.pkg.Version),
				Data:    home.DataDir(entry.market, entry.pkg.Name),
				Project: project,
			}
			found.Matched = r.named[key]
			found.Reason = refusal(key, found.Ref(), found.Broken)
			if found.Reason == "" {
				found.Allowed = true
				if found.Definition.Transport == servers.SSE {
					found.Reason = sseReason
				}
			}
			result = append(result, found)
		}
	}
	return result
}

// nameServers gives each server its public name, and sorts by it.
func nameServers(found []Server, kept map[string]store.ServerName) {
	listed := make([]store.ServerName, len(found))
	for i, s := range found {
		listed[i] = store.ServerName{Server: s.Ref(), Source: s.Source}
	}
	names := store.NameServers(kept, listed)
	for i := range found {
		found[i].Name = names[listed[i]]
	}
	slices.SortFunc(found, func(a, b Server) int { return strings.Compare(a.Name, b.Name) })
}

// server reads one declaration. The caller of it sets the reason of the rules and the role.
func server(entry installed, component pkgformat.Component) Server {
	sum := sha256.Sum256(component.Declaration)
	result := Server{
		Package: entry.pkg.Name, Marketplace: entry.market, Declared: component.Name, Source: entry.source,
		Digest: hex.EncodeToString(sum[:]),
	}
	definition, err := servers.Read(component, entry.pkg.Layout)
	switch {
	case !pkgformat.ValidName(component.Name):
		result.Broken = fmt.Sprintf("the name %q of the server has a character that no name can have", component.Name)
	case err != nil:
		result.Broken = err.Error()
	default:
		result.Definition = definition
	}
	return result
}

// Server takes a public name or "<package>:<server>"; installed also finds what the caller does not get.
func (v View) Server(name string, installed bool) (Server, error) {
	pkg, declared, qualified := strings.Cut(name, ":")
	var found []Server
	for _, s := range v.Servers {
		if (installed || s.Offered()) &&
			(s.Name == name || qualified && s.Declared == declared && (pkg == s.Package || pkg == s.PackageName())) {
			found = append(found, s)
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		var names []string
		for _, s := range found {
			names = append(names, s.Name)
		}
		return Server{}, fmt.Errorf("%q fits more than one server: %s", name, strings.Join(names, ", "))
	case installed:
		return Server{}, fmt.Errorf("no installed server is %q: \"beech server list\" shows them", name)
	}
	return Server{}, v.Unavailable(name)
}
