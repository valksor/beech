package launch

import (
	"errors"
	"strings"

	"github.com/valksor/beech/internal/catalog"
)

// PrepareProjectHook builds the start of a hook of the project itself. It gets no value of a rule and no stored one,
// and of the client only the basic variables and the trusted PATH.
func PrepareProjectHook(view catalog.View, client []string, command string, args []string) (Command, error) {
	trusted := trustedPath(client, view.Directory, view.MainDirectory)
	result, paths, identity, err := environment(view, catalog.Package{}, trusted)
	if err != nil {
		return Command{}, err
	}
	if args == nil {
		result.Path, result.Args = "/bin/sh", []string{"sh", "-c", command}
		result.makeFolders(paths, identity)
		return result, nil
	}
	fill := strings.NewReplacer("${CLAUDE_PROJECT_DIR}", paths.Project)
	name := fill.Replace(command)
	if name == "" {
		return Command{}, errors.New("the command is empty")
	}
	result.Path, result.Args = name, []string{name}
	for _, arg := range args {
		result.Args = append(result.Args, fill.Replace(arg))
	}
	if !strings.Contains(name, "/") {
		for _, entry := range result.Env {
			if path, ok := strings.CutPrefix(entry, "PATH="); ok {
				if result.Path, err = Find(name, path); err != nil {
					return Command{}, err
				}
			}
		}
	}
	result.makeFolders(paths, identity)
	return result, nil
}
