package launch

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/claudedir"
	"github.com/valksor/beech/internal/store"
)

// hookOutputLimit is what is kept of each output stream of a hook.
const hookOutputLimit = 1 << 20

// Hook is the command of one hook handler.
type Hook struct {
	Package catalog.Package
	Command string
	// Args is nil for a command of a shell.
	Args []string
	// Portable is a hook of the Agent Plugins format.
	Portable bool
	// EnvFile lets CLAUDE_ENV_FILE of the client pass.
	EnvFile bool
}

// PrepareHook builds the start of a hook. The rules have decided that it runs, so no role is checked. view is that of
// the project directory, and client the environment of the client.
func PrepareHook(ctx context.Context, view catalog.View, client []string, hook Hook) (Command, error) {
	result, paths, identity, options, err := forHook(ctx, view, client, hook.Package)
	if err != nil {
		return Command{}, err
	}
	if hook.EnvFile {
		if i := slices.IndexFunc(client, func(e string) bool { return strings.HasPrefix(e, envFile+"=") }); i >= 0 {
			result.Env = append(result.Env, client[i])
		}
	}
	fixed := claudedir.FixedPaths(view.Listed())
	if hook.Args == nil {
		result.Path, result.Args = "/bin/sh", []string{"sh", "-c", fixed.Shell(hook.Command)}
	} else {
		hook.Command, hook.Args = fixedWords(fixed, hook.Command, hook.Args)
		if err := result.direct(hook, paths, options); err != nil {
			return Command{}, err
		}
	}
	result.makeFolders(paths, identity)
	return result, nil
}

// forHook is what each hook of the package gets, without what it starts.
func forHook(
	ctx context.Context, view catalog.View, client []string, pkg catalog.Package,
) (_ Command, _ Paths, identity []byte, options map[string]string, err error) {
	values, options, err := packageValues(ctx, view.Home, pkg)
	if err != nil {
		return Command{}, Paths{}, nil, nil, err
	}
	result, paths, identity, err := environment(view, pkg, trustedPath(client, view.Directory, view.MainDirectory))
	if err != nil {
		return Command{}, Paths{}, nil, nil, err
	}
	result.Env, result.Snapshots = withSession(withValues(result.Env, values), pkg), pkg.Snapshots
	return result, paths, identity, options, nil
}

// direct starts the command of a hook with "args" without a shell, so Beech fills in the folders and options itself.
func (c *Command) direct(hook Hook, paths Paths, options map[string]string) error {
	pairs := []string{"${PLUGIN_ROOT}", paths.Root, "${PLUGIN_DATA}", paths.Data}
	if !hook.Portable {
		pairs = append(pairs, "${CLAUDE_PLUGIN_ROOT}", paths.Root, "${CLAUDE_PLUGIN_DATA}", paths.Data,
			"${CLAUDE_PROJECT_DIR}", paths.Project)
	}
	// One pass, so that a value is never read again.
	named, filled := pairs, pairs
	if !hook.Portable {
		named = slices.Concat(pairs, optionPairs(hook.Package, options, false))
		filled = slices.Concat(pairs, optionPairs(hook.Package, options, true))
	}
	name := hook.Command
	if !hook.Portable {
		name = strings.NewReplacer(named...).Replace(name)
	}
	c.Args = []string{name}
	replacer := strings.NewReplacer(filled...)
	for _, arg := range hook.Args {
		c.Args = append(c.Args, replacer.Replace(arg))
	}
	switch {
	case name == "":
		return errors.New("the command is empty")
	case hook.Portable && strings.HasPrefix(name, "./"):
		c.Path = filepath.Join(paths.Root, name)
	case strings.Contains(name, "/"):
		c.Path = name
	default:
		for _, entry := range c.Env {
			if path, ok := strings.CutPrefix(entry, "PATH="); ok {
				var err error
				c.Path, err = Find(name, path)
				c.found = c.Path
				return err
			}
		}
	}
	return nil
}

// RunHook starts a prepared hook, gives it its input and waits for it. ctx ends it at its time limit, and ending when
// Beech itself must end. A process that it leaves behind after a normal end stays.
func RunHook(
	ctx, ending context.Context, command Command, directory, input string,
) (_ *Result, err error) {
	for _, snapshot := range command.Snapshots {
		if lock, lockErr := store.Share(snapshot); lockErr == nil { // reason: the hook runs also without the lock
			defer func() { err = errors.Join(err, lock.Close()) }()
		}
	}
	return command.wait(ctx, ending, directory, Call{Input: input, keep: hookOutputLimit, background: true})
}
