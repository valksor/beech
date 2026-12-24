package launch

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/store"
)

// ErrSandbox says that a program cannot be confined, so it does not start.
var ErrSandbox = errors.New("the program cannot start in its sandbox")

// limits are what a confined package gets. env is that of its programs, whose PATH finds the programs of the grant.
func limits(
	view catalog.View, pkg catalog.Package, paths Paths, env []string, identity []byte,
) (*sandbox.Limits, []string, error) {
	if !pkg.Confined {
		return nil, nil, nil
	}
	if pkg.Unconfinable != "" {
		return nil, nil, fmt.Errorf("%w: %s", ErrSandbox, pkg.Unconfinable)
	}
	// Before anything is made: a grant is not cut down, so the program does not start at all.
	if above := sandbox.Above(pkg, view.Directory).Flags(); above != "" {
		return nil, nil, fmt.Errorf("%w: it needs more than the host of the session accepts: %s", ErrSandbox, above)
	}
	name, market, _ := strings.Cut(pkg.Key, "@")
	state, data := store.SandboxDir(view.Home, market, name), pkg.Data
	switch pkg.Key {
	case config.ProjectKey:
		// The hooks of a project are in no package, so each project has its own private folders.
		state = store.ProjectSandboxDir(view.Home, view.Directory)
		data = filepath.Join(state, "data")
	case "":
		// A server that a person added has no package, and its data folder has its name.
		state = store.SandboxServerDir(view.Home, filepath.Base(pkg.Data))
	}
	result := &sandbox.Limits{
		Home: view.Home, State: state, Root: pkg.Root, Requires: pkg.Requires,
		Data: data, Project: view.Directory, Grant: pkg.Grant, Identity: identity,
		Fill: fillPrivate(view, pkg),
	}
	// reason: the view has reported a broken file, and the last valid copy applies here too
	settings, _ := config.Load(view.Home)
	for _, key := range slices.Sorted(maps.Keys(settings.Runtimes)) {
		result.Runtimes = append(result.Runtimes, settings.Runtimes[key].Path)
	}
	warnings := result.Missing()
	for _, program := range pkg.Grant.Programs {
		found := ""
		for _, entry := range env {
			if path, ok := strings.CutPrefix(entry, "PATH="); ok {
				found, _ = Find(program, path) // reason: a program that is not there is reported below
			}
		}
		if found == "" {
			warnings = append(warnings, fmt.Sprintf("the granted program %q is not on PATH, so it opens nothing", program))
			continue
		}
		result.Programs = append(result.Programs, found)
	}
	return result, warnings, nil
}

// inside is the one way to the start of a program: Exec, wait and Start go through it. The caller closes the result.
func (c Command) inside() (Command, *sandbox.Started, error) {
	if c.limits == nil {
		return c, nil, nil
	}
	command := sandbox.Command{Path: c.Path, Args: c.Args, Env: c.Env, Found: c.found}
	if c.Report != nil {
		command.Refused = func(host string) { c.Report(Refused(host)) }
	}
	started, err := sandbox.Wrap(command, *c.limits)
	if err != nil {
		return c, nil, fmt.Errorf("%w: %w", ErrSandbox, err)
	}
	c.Path, c.Args, c.Env = started.Path, started.Args, started.Env
	return c, started, nil
}

// Decides reports whether the program can allow a call and change it. A confined one needs the grant "decide".
func (c Command) Decides() bool { return c.limits == nil || c.limits.Grant.Decide }
