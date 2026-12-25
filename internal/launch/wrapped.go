package launch

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
)

// Wrapped is what a hook of the project gets that Claude Code runs itself. An empty field stays as it is.
type Wrapped struct {
	// Config is the Claude-shaped folder, Home a mirrored home and Command the command with its fixed paths changed.
	Config, Home, Command string
}

// PrepareWrapped builds what the shell wrapper changes for a hook command of the project. view is that of the project.
// No sandbox applies, because Claude Code starts the hook.
func PrepareWrapped(view catalog.View, client []string, command string) (Wrapped, error) {
	result, err := prepareProject(view, client, catalog.Package{Key: config.ProjectKey}, command, nil)
	if err != nil {
		return Wrapped{}, err
	}
	var wrapped Wrapped
	for _, entry := range result.Env {
		switch name, value, _ := cutEntry(entry); name {
		case "CLAUDE_CONFIG_DIR":
			wrapped.Config = value
		case "HOME":
			if result.mirrored != nil && value != result.mirrored.home.Real {
				wrapped.Home = value
			}
		}
	}
	// A hook that looks into an empty folder would block, so it keeps that of Claude Code.
	if _, err := os.Stat(filepath.Join(wrapped.Config, "plugins", "installed_plugins.json")); err != nil {
		return Wrapped{}, errors.Join(errors.New("the Claude folder of the project cannot be written"), err)
	}
	if changed := result.Args[len(result.Args)-1]; changed != command {
		wrapped.Command = changed
	}
	return wrapped, nil
}
