package launch

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
)

// scriptValues are the values of the rules and the stored ones for a program of the package, and the program as it
// was checked. Any other command gets none, and the store is not read for it.
func scriptValues(
	ctx context.Context, home string, pkg catalog.Package, command []string,
) ([]string, map[string]string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, nil, fmt.Errorf("find the working directory: %w", err)
	}
	checked, notOfPackage := catalog.ProgramOf(pkg, fromWorkingDir(dir, command))
	if notOfPackage != nil {
		return command, nil, nil
	}
	// A program in place of its name keeps the arguments as they were given.
	if checked[0] != command[0] {
		checked = append([]string{checked[0]}, command[1:]...)
	}
	given, _, err := packageValues(ctx, home, pkg)
	if err != nil {
		return nil, nil, err
	}
	return checked, given, nil
}

// packageValues are the values of the rules, the stored ones and the options for the scripts of the package. options
// are those by key.
func packageValues(ctx context.Context, home string, pkg catalog.Package) (given, options map[string]string, err error) {
	// reason: the view has reported a broken file, and the last valid copy applies here too
	settings, _ := config.Load(home)
	opened, err := store.Open()
	if err != nil {
		return nil, nil, err
	}
	values, err := secrets.Open(opened, settings.SecretStore).
		Values(ctx, secrets.Binding{Source: pkg.Source, Package: pkg.Name})
	if err != nil {
		return nil, nil, fmt.Errorf("the program did not start, because the stored values of %s cannot be read: %w",
			pkg.Name, err)
	}
	if options, _, err = OptionValues(ctx, opened, settings.SecretStore, pkg); err != nil {
		return nil, nil, fmt.Errorf("the program did not start, because its options cannot be read: %w", err)
	}
	given = maps.Clone(pkg.Env)
	if given == nil {
		given = map[string]string{}
	}
	maps.Copy(given, values) // a stored value wins
	maps.Copy(given, OptionEnv(options))
	return given, options, nil
}

// fromWorkingDir makes the word that names a file absolute. ProgramOf reads a relative one from the package, and
// "beech run" starts it where the caller is.
func fromWorkingDir(dir string, command []string) []string {
	result := slices.Clone(command)
	word := 0
	if !strings.Contains(command[0], "/") {
		if len(command) < 2 || !slices.Contains(catalog.Interpreters, command[0]) {
			return result
		}
		word = 1
	}
	if !filepath.IsAbs(result[word]) {
		// Not Join, which would remove a ".." before the link in front of it is followed.
		result[word] = dir + "/" + result[word]
	}
	return result
}

// withValues replaces each entry that has the name of a value.
func withValues(env []string, values map[string]string) []string {
	env = slices.DeleteFunc(env, func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		_, stored := values[name]
		return stored
	})
	for _, name := range slices.Sorted(maps.Keys(values)) {
		env = append(env, name+"="+values[name])
	}
	return env
}
