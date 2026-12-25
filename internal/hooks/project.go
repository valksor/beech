package hooks

import (
	"slices"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/projecthooks"
)

// projectName stands for the hooks of the project itself in place of a package.
const projectName = "project"

// projectHooks are the hooks of the project directory of the view that a person switched on. A client that runs them
// itself, as Claude Code does, must not get them from Beech too.
func projectHooks(view catalog.View) []catalog.Hook {
	if view.Home == "" || view.Directory == "" {
		return nil
	}
	// reason: the view has reported a broken file, and the last valid copy applies here too
	settings, _ := config.Load(view.Home)
	// The files of a project that is off are not read.
	if _, on := settings.Project(view.Directory, view.MainDirectory); !on {
		return nil
	}
	var result []catalog.Hook
	for i, h := range projecthooks.Load(settings, view.Directory, view.MainDirectory).Runs() {
		result = append(result, catalog.Hook{Handler: h.Handler, Package: projectName, Place: i, Open: true})
	}
	return result
}

// ProjectHooks are the hooks of the project that Beech runs for a client of this name.
func ProjectHooks(view catalog.View, client string) []catalog.Hook {
	if client == ClaudeCode {
		return nil
	}
	return projectHooks(view)
}

// Fits reports whether a matcher of the event takes one of the tool names. No name fits an event without a tool.
func Fits(matcher, event string, names []string) bool {
	return toolEvent(event) && slices.ContainsFunc(names, func(name string) bool {
		return matches(matcher, event, []string{name})
	})
}
