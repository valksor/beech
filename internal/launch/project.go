package launch

import (
	"errors"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/claudedir"
)

// PrepareProjectHook builds the start of a hook of the project itself. It gets no value of a rule and no stored one,
// and of the client only the basic variables and the trusted PATH.
func PrepareProjectHook(view catalog.View, client []string, command string, args []string) (Command, error) {
	return prepareProject(view, client, view.ProjectPackage(), command, args)
}

// prepareProject builds it with the sandbox that pkg has.
func prepareProject(
	view catalog.View, client []string, pkg catalog.Package, command string, args []string,
) (Command, error) {
	trusted := trustedPath(client, view.Directory, view.MainDirectory)
	result, paths, identity, err := environment(view, pkg, trusted)
	if err != nil {
		return Command{}, err
	}
	fixed := claudedir.FixedPaths(view.Listed())
	if args == nil {
		result.Path, result.Args = "/bin/sh", []string{"sh", "-c", fixed.Shell(command)}
		result.makeFolders(paths, identity)
		return result, nil
	}
	command, args = fixedWords(fixed, command, args)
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
				result.found = result.Path
			}
		}
	}
	result.makeFolders(paths, identity)
	return result, nil
}

// fixedWords are the command and the arguments of the exec form with their fixed paths changed.
func fixedWords(fixed claudedir.Fixed, command string, args []string) (string, []string) {
	words := make([]string, len(args))
	for i, arg := range args {
		words[i] = fixed.Arg(arg)
	}
	return fixed.Arg(command), words
}
