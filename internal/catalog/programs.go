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
}

// Package returns the one package that the name means, if the caller may run its programs.
func (v View) Package(name string) (Package, error) {
	if !v.Write {
		return Package{}, errors.New("the role may not run programs")
	}
	found := map[string]Item{}
	for _, item := range v.Items {
		if item.Allowed && (name == item.Package || name == item.PackageName()) {
			found[item.PackageName()] = item
		}
	}
	keys := slices.Sorted(maps.Keys(found))
	switch len(keys) {
	case 0:
		return Package{}, v.unavailable(name)
	case 1:
	default:
		return Package{}, fmt.Errorf("%q fits more than one package: %s. Give the full name", name, strings.Join(keys, ", "))
	}

	result := Package{
		Name: found[keys[0]].Package, Source: v.packages[keys[0]].source,
		Root: found[keys[0]].Root, Data: found[keys[0]].Data,
	}
	seen := map[string]bool{keys[0]: true}
	// The list grows while it is read, so it also holds the indirect dependencies.
	for i := 0; i < len(keys); i++ {
		entry := v.packages[keys[i]]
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
	return result, nil
}

// runLine is the shell command that runs a program of the package, or nothing when the caller cannot use one.
func (v View) runLine(item Item) (string, error) {
	if !v.Write {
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
