package catalog

import (
	"maps"
	"slices"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/servers"
)

// LanguageServer is one language server that the caller gets.
type LanguageServer struct {
	Name string
	// Package is what its program needs, and its Key "<package>@<marketplace>".
	Package    Package
	Definition servers.Language
	Digest     string
	Folders    servers.Folders
	// Lacks says why it cannot start: an option without a value.
	Lacks string
}

// Ref names the server. It is no reference for a rule, because a rule turns on the whole package.
func (s LanguageServer) Ref() string { return s.Package.Key + "#" + s.Name }

// Confined reports whether the sandbox keeps the server from changing anything outside of its own folders. Without
// that it is a program as each other: a language server can run the build of the project.
func (s LanguageServer) Confined() bool {
	return s.Package.Confined && len(s.Package.Grant.Write) == 0 &&
		!s.Package.Grant.Network.All && len(s.Package.Grant.Network.Origins) == 0
}

// LanguageServers are those of the packages that the rules turn on as a whole and that the role gives. A caller that
// may not run programs gets only the confined ones.
func (v View) LanguageServers() []LanguageServer {
	var result []LanguageServer
	if v.noLanguages || v.Session.Err != nil {
		return nil
	}
	for _, key := range slices.Sorted(maps.Keys(v.packages)) {
		entry := v.packages[key]
		for _, component := range entry.pkg.Components {
			if component.Kind != pkgformat.KindLanguage || !v.whole(key) {
				continue
			}
			definition, err := servers.ReadLanguage(component)
			if err != nil {
				continue // reason: NotRun lists it
			}
			pkg := v.ProgramPackage(key)
			found := LanguageServer{
				Name: component.Name, Package: pkg, Definition: definition, Digest: component.Digest,
				Folders: servers.Folders{Root: pkg.Root, Data: pkg.Data, Project: v.Directory},
				Lacks:   entry.unfilled(key, definition.UserOptions()),
			}
			if v.Write || found.Confined() {
				result = append(result, found)
			}
		}
	}
	return result
}
