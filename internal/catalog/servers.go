package catalog

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
)

const sseReason = "it uses SSE, which is not supported yet"

// Server is one installed MCP server or one that a person added, and what it is for one caller.
type Server struct {
	// Name is the public name, which no other server of this Beech has.
	Name string
	// Package, Marketplace and Source are empty for a server that a person added.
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
	// Env are the values that rules give the server, and EnvFrom names the rule of each.
	Env, EnvFrom map[string]string
	// Lacks says why the userConfig options of the declaration cannot be filled in, or is empty.
	Lacks string
	// only and denied are the tools that the agents of a child session give and take, as Claude writes them. A nil
	// only means all, and byAgent that only an agent takes the server away.
	only, denied []string
	byAgent      bool
}

// Offered reports whether an agent gets the server.
func (s Server) Offered() bool { return s.Reason == "" }

// Own reports whether a person added the server.
func (s Server) Own() bool { return s.Package == "" }

// PackageName is "<package>@<marketplace>", or nothing for a server that a person added.
func (s Server) PackageName() string {
	if s.Own() {
		return ""
	}
	return s.Package + "@" + s.Marketplace
}

// Of says where the server is from, for a text.
func (s Server) Of() string {
	if s.Own() {
		return "that you added"
	}
	return "of " + s.PackageName()
}

// Ref is the reference that rules, roles and approvals use.
func (s Server) Ref() string {
	if s.Own() {
		return store.OwnRef(s.Name)
	}
	return store.ServerRef(s.Package, s.Marketplace, s.Declared)
}

// Has reports whether the package has what the reference names in it. A declared program is in config.json, so the
// package has it as long as the package is there.
func Has(pkg pkgformat.Package, ref config.Ref) bool {
	switch ref.Kind {
	case "", config.KindProgram:
		return true
	case config.KindServer:
		return slices.ContainsFunc(pkg.Components, func(c pkgformat.Component) bool {
			return c.Kind == pkgformat.KindServer && c.Name == ref.Name
		})
	case config.KindHook:
		return slices.ContainsFunc(pkgformat.Handlers(pkg), func(h pkgformat.Handler) bool { return h.Fits(ref.Name) })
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
			found.Lacks = entry.unfilled(key, found.Definition.Options)
			result = append(result, found.judge(cmp.Or(refusal(key, found.Ref(), found.Broken), found.Lacks)))
		}
	}
	return result
}

// judge takes the reason of the rules and the role.
func (s Server) judge(reason string) Server {
	s.Reason = reason
	if reason == "" {
		s.Allowed = true
		if s.Definition.Transport == servers.SSE {
			s.Reason = sseReason
		}
	}
	return s
}

// own lists the servers that a person added, and keeps their names away from the servers of packages. A name that
// config.json got by hand can be the one of another server, and then the server is broken.
func (r *resolution) own(
	settings config.Config, kept map[string]store.ServerName, home store.Store, project string,
	refusal func(key, ref, broken string) string,
) []Server {
	var result []Server
	for _, name := range slices.Sorted(maps.Keys(settings.OwnServers)) {
		found := Server{
			Name: name, Declared: name,
			Folders: servers.Folders{Data: home.ServerDir(name), Project: project},
		}
		declaration, err := settings.Declaration(name)
		if err == nil {
			found.Definition, err = servers.ReadOwn(OwnComponent(name, declaration))
			if err == nil && len(found.Definition.Options) > 0 {
				err = fmt.Errorf("${user_config.%s}: only a server of a package has options", found.Definition.Options[0])
			}
			sum := sha256.Sum256(declaration)
			found.Digest = hex.EncodeToString(sum[:])
		}
		if taken := store.NameTaken(kept, name); taken != nil {
			err = taken
		} else {
			kept[name] = store.ServerName{Server: found.Ref()}
		}
		if err != nil {
			found.Broken, found.Definition = err.Error(), servers.Definition{}
		}
		found.Matched = r.items[found.Ref()] || r.off[found.Ref()] != ""
		result = append(result, found.judge(refusal("", found.Ref(), found.Broken)))
	}
	return result
}

// OwnComponent gives a declaration of a person the form that the declarations of packages have.
func OwnComponent(name string, declaration jsontext.Value) pkgformat.Component {
	return pkgformat.Component{Kind: pkgformat.KindServer, Name: name, Declaration: declaration}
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
		inPackage := qualified && !s.Own() && s.Declared == declared && (pkg == s.Package || pkg == s.PackageName())
		if (installed || s.Offered()) && (s.Name == name || inPackage) {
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
