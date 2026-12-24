package catalog

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/store"
)

// ProgramPrefix starts the tool name of a declared program. It has no "__", as each tool of a server has.
const ProgramPrefix = "program_"

// Program is one program that a person declared as read-only, and what it is for one caller.
type Program struct {
	Name string
	config.Program
	// Problem says why it cannot be used, whatever the rules and the role say.
	Problem string
	// Reason is as that of an item.
	Reason string
}

// Offered reports whether an agent gets the program.
func (p Program) Offered() bool { return p.Reason == "" }

// Tool is the name that an agent uses.
func (p Program) Tool() string { return ProgramPrefix + p.Name }

// Program returns the offered program with that tool name.
func (v View) Program(tool string) (Program, bool) {
	i := slices.IndexFunc(v.Programs, func(p Program) bool { return p.Offered() && p.Tool() == tool })
	if i < 0 {
		return Program{}, false
	}
	return v.Programs[i], true
}

// ProgramPackage is the package of a declared program, with what its programs need. It checks nothing of the caller.
// key is "<package>@<marketplace>" of an installed package whose dependencies are installed.
func (v View) ProgramPackage(key string) Package {
	entry := v.packages[key]
	result := v.complete(key, Package{
		Name: entry.pkg.Name,
		Root: store.PackageDir(entry.dir, entry.market, entry.pkg.Name, entry.pkg.Version),
		Data: filepath.Join(v.Home, "data", entry.market, entry.pkg.Name),
	})
	result.Env, result.EnvFrom = v.PackageValues(key)
	return result
}

// Declarable finds the installed package that a program can be declared for, by its name or
// "<package>@<marketplace>".
func (v View) Declarable(name string) (string, Package, error) {
	var keys []string
	for _, key := range slices.Sorted(maps.Keys(v.packages)) {
		if name == key || name == v.packages[key].pkg.Name {
			keys = append(keys, key)
		}
	}
	switch len(keys) {
	case 0:
		return "", Package{}, fmt.Errorf("no installed package is %q: \"beech source show <marketplace>\" lists them", name)
	case 1:
	default:
		return "", Package{}, fmt.Errorf("%q fits more than one package: %s. Give the full name",
			name, strings.Join(keys, ", "))
	}
	if reason := v.unusable(keys[0]); reason != "" {
		return "", Package{}, fmt.Errorf("you cannot declare a program of %s: %s", keys[0], reason)
	}
	return keys[0], v.ProgramPackage(keys[0]), nil
}

// unusable says why an installed package has no program to start, whatever the rules say, or nothing.
func (v View) unusable(key string) string {
	if reason := v.packages[key].pkg.Unavailable; reason != "" {
		return "the package is not available: " + reason
	}
	// Without rules, so that only a dependency that is missing or in a cycle counts.
	r := newResolution(v.packages)
	if reason := r.broken(key); reason != "" {
		return "the package is off: " + reason
	}
	return ""
}

// programs lists each declared program. refusal is that of Resolve.
func (v View) programs(r *resolution, refusal func(key, ref, broken string) string) []Program {
	var result []Program
	for _, name := range slices.Sorted(maps.Keys(r.programs)) {
		found := Program{Name: name, Program: r.programs[name]}
		key := found.Package
		entry, installed := r.packages[key]
		switch {
		case !installed:
			found.Problem = fmt.Sprintf("the package %s is not installed", key)
		case entry.source != found.Source:
			found.Problem = "it is declared for another source of the marketplace: " + found.Source
		default:
			found.Problem = v.unusable(key)
		}
		// The gate needs each dependency, so it comes only after the checks of the package.
		if found.Problem == "" {
			if _, err := ProgramOf(v.ProgramPackage(key), found.Command); err != nil {
				found.Problem = "its command cannot start: " + err.Error()
			}
		}
		if found.Reason = found.Problem; found.Reason == "" {
			found.Reason = refusal(key, found.Ref(name), "")
		}
		result = append(result, found)
	}
	return result
}
