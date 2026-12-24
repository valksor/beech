package catalog

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
)

// Package is one package that the caller gets, with what its programs need.
type Package struct {
	// Name is the name without the marketplace, and Source the address that it came from.
	Name, Source string
	// Root is its copy on disk and Data its data folder.
	Root, Data string
	// Requires are the copies of the packages that it needs, also indirect ones.
	Requires []string
	// Snapshots are the snapshot folders that hold these copies.
	Snapshots []string
	// Env are the values that rules give its programs, and EnvFrom names the rule of each.
	Env, EnvFrom map[string]string
	// SessionID is that of a host, which the programs of the package get.
	SessionID string
	// Key is "<package>@<marketplace>", and empty for a server that a person added.
	Key string
	// Confined means that a matching rule puts its programs into the sandbox, and Grant is what counts for its source.
	Confined bool
	Grant    config.Grant
	// Maximum is set when the host of the session requires the sandbox. A grant above it stops the program.
	Maximum *config.Grant
	// Unconfinable says why Beech cannot tell whether it needs the sandbox. Then nothing of it starts.
	Unconfinable string
	// Options are the userConfig options of the package.
	Options []Option
}

// Package returns the one package that the name means, if the caller may run its programs.
func (v View) Package(name string) (Package, error) {
	switch {
	case v.Session.ReadOnly:
		return Package{}, errors.New("this child session is read-only")
	case !v.Write:
		return Package{}, errors.New("the role may not run programs")
	case v.noPrograms:
		return Package{}, errors.New(byChild)
	}
	found := map[string]Package{}
	for _, item := range v.Items {
		if (item.Allowed || item.byAgent) && (name == item.Package || name == item.PackageName()) {
			found[item.PackageName()] = Package{Name: item.Package, Root: item.Root, Data: item.Data}
		}
	}
	for _, s := range v.Servers {
		if (s.Allowed || s.byAgent) && !s.Own() && (name == s.Package || name == s.PackageName()) {
			found[s.PackageName()] = Package{Name: s.Package, Root: s.Folders.Root, Data: s.Folders.Data}
		}
	}
	v.addWhole(found, name)
	keys := slices.Sorted(maps.Keys(found))
	switch len(keys) {
	case 0:
		return Package{}, v.Unavailable(name)
	case 1:
	default:
		return Package{}, fmt.Errorf("%q fits more than one package: %s. Give the full name", name, strings.Join(keys, ", "))
	}
	result := v.complete(keys[0], found[keys[0]])
	result.Env, result.EnvFrom = v.PackageValues(keys[0])
	return result, nil
}

// addWhole is for a package with only hooks or programs, which has no item and no server.
func (v View) addWhole(found map[string]Package, name string) {
	for key, entry := range v.packages {
		if (name == key || name == entry.pkg.Name) && v.whole(key) {
			found[key] = Package{
				Name: entry.pkg.Name, Root: store.PackageDir(entry.dir, entry.market, entry.pkg.Name, entry.pkg.Version),
				Data: filepath.Join(v.Home, "data", entry.market, entry.pkg.Name),
			}
		}
	}
}

// whole reports whether the rules turn the package on as a whole, and the role allows all of it.
func (v View) whole(key string) bool {
	r := v.resolved
	return r != nil && v.role != nil && r.on[key] && r.off[key] == "" && v.unusable(key) == "" && r.broken(key) == "" &&
		(v.role.All || slices.Contains(v.role.Packages, key))
}

// PackageValues are what the rules give the programs of a package: those that name it or one of its items.
func (v View) PackageValues(key string) (env, from map[string]string) {
	return v.values(func(ref config.Ref) bool { return ref.PackageRef() == key })
}

// ServerPackage is the package of a server, with what its programs need. It checks nothing of the caller. A server
// that a person added has only its data folder.
func (v View) ServerPackage(s Server) Package {
	if s.Own() {
		return Package{Data: s.Folders.Data}
	}
	result := v.complete(s.PackageName(), Package{Name: s.Package, Root: s.Folders.Root, Data: s.Folders.Data})
	// A server that starts no program gets no ID, so that a new one does not end its connection.
	if s.Definition.Transport != servers.Stdio && s.Definition.HeadersHelper == "" {
		result.SessionID = ""
	}
	return result
}

// complete adds the source, and the copies of the packages that this one needs.
func (v View) complete(key string, result Package) Package {
	entry := v.packages[key]
	result.Key, result.Source, result.Options, result.SessionID = key, entry.source, entry.options, v.Session.ID
	keys, seen := []string{key}, map[string]bool{key: true}
	// The list grows while it is read, so it also holds the indirect dependencies.
	for i := 0; i < len(keys); i++ {
		entry, installed := v.packages[keys[i]]
		if !installed {
			continue // reason: it has no folder, and a path without one would be looked up in the project
		}
		if i > 0 {
			result.Requires = append(result.Requires,
				store.PackageDir(entry.dir, entry.market, entry.pkg.Name, entry.pkg.Version))
		}
		if !slices.Contains(result.Snapshots, entry.dir) {
			result.Snapshots = append(result.Snapshots, entry.dir)
		}
		for _, dependency := range entry.pkg.Dependencies {
			if other := dependencyKey(dependency); !seen[other] {
				seen[other] = true
				keys = append(keys, other)
			}
		}
	}
	return v.Confine(result)
}

// runLine is the shell command that runs a program of the package, or nothing when the caller cannot use one.
func (v View) runLine(item Item) (string, error) {
	if !v.MayRun() {
		return "", nil
	}
	runnable := false
	err := store.Executables(item.Root, func(string) error {
		runnable = true
		return fs.SkipAll
	})
	if err != nil || !runnable {
		return "", err
	}
	program, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("find the Beech program: %w", err)
	}
	words := []string{ShellWord(filepath.Clean(program)), "run"}
	// A role that the caller did not give could differ from the one in the environment of its shell.
	if v.roleGiven {
		words = append(words, "--role", ShellWord(v.Role))
	}
	words = append(words, "--project", ShellWord(v.Directory))
	line := strings.Join(append(words, ShellWord(item.PackageName()), "--", "<command>"), " ")
	// An entry can set it for the server only, and the shell of the agent would then use another store.
	if _, set := os.LookupEnv(store.HomeEnv); set {
		line = store.HomeEnv + "=" + ShellWord(v.Home) + " " + line
	}
	return line, nil
}
