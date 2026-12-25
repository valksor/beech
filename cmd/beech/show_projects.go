package main

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/claudedir"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/launch"
	"github.com/valksor/beech/internal/projecthooks"
	"github.com/valksor/beech/internal/server"
)

// otherName is how Claude Code names the tools of Beech, which a matcher of the whole client still fits.
const otherName = "mcp__beech__call"

type shownProjectHook struct {
	Event   string `json:"event"`
	Matcher string `json:"matcher,omitempty"`
	// File is the settings file of the project that declares it.
	File    string `json:"file"`
	Command string `json:"command,omitempty"`
	// State is "on", or why Beech does not run it in other clients. Claude Code runs its hooks itself.
	State       string     `json:"state"`
	NotEnforced []shownGap `json:"not_enforced,omitempty"`
	// Wrapper says that the shell wrapper of Claude Code does not get the hook.
	Wrapper string `json:"wrapper,omitempty"`
}

// addProjects lists the hooks of the project itself, and what of the plugins of Claude Code does not fit Beech. It
// needs the profiles.
func addProjects(out *shown, view catalog.View) {
	if view.Home == "" || view.Directory == "" {
		return
	}
	// reason: the view has already reported a broken file, and the same copy applies here
	settings, _ := config.Load(view.Home)
	project := projecthooks.Load(settings, view.Directory, view.MainDirectory)
	out.Problems = append(out.Problems, project.Problems...)
	names := server.ClaudeNames(view)
	claude := slices.ContainsFunc(out.Profiles, func(p connect.State) bool { return p.Client == config.ClientClaude })
	for _, h := range project.Hooks {
		entry := projectHook(out.Profiles, view.Directory, project, h, names)
		if claude && h.Type == "command" && h.Command != "" && !projecthooks.Wrapped(h) {
			entry.Wrapper = notWrapped
		}
		out.ProjectHooks = append(out.ProjectHooks, entry)
	}
	for _, h := range project.Elsewhere {
		out.ProjectHooks = append(out.ProjectHooks, shownProjectHook{
			Event: h.Event, Matcher: h.Matcher, File: h.Source, Command: catalog.Short(h.Command, commandStart),
			State: "not enforced here: only the " + projecthooks.LocalFile + " of the main checkout has it",
		})
	}
	addPluginProblems(out, view, settings.Profiles)
	addHomes(out, view, settings, project)
}

func projectHook(
	profiles []connect.State, directory string, project projecthooks.Project, h projecthooks.Hook, names []string,
) shownProjectHook {
	entry := shownProjectHook{
		Event: h.Event, Matcher: h.Matcher, File: h.Source, Command: catalog.Short(h.Command, commandStart),
		State: hookOn,
	}
	switch {
	case h.Unsupported != "":
		entry.State = "not supported: " + h.Unsupported
	case project.Disabled:
		entry.State = `off: "disableAllHooks" is true in the project`
	case !project.On:
		entry.State = "off: \"beech project set " + catalog.ShellWord(directory) + " --hooks on\" runs it in other clients"
	case project.Unapproved(h):
		entry.State = "not approved, so it does not run in other clients: see \"beech project approve " +
			catalog.ShellWord(project.Entry.Directory) + "\""
	}
	// Claude Code does not see a tool of Beech under the name that the matcher is for.
	beechOnly := hooks.Fits(h.Matcher, h.Event, names) && !hooks.Fits(h.Matcher, h.Event, []string{otherName})
	for _, profile := range profiles {
		var reason string
		switch {
		case profile.Client == config.ClientClaude && beechOnly:
			reason = "Claude Code does not see the tools of Beech by this name"
		case profile.Client == config.ClientClaude && project.On && project.Entry.Sandbox:
			reason = outsideBox
		case profile.Client == config.ClientClaude || entry.State != hookOn:
		case !slices.Contains(hooks.Events(profile.Client), h.Event):
			reason = profile.Client + " has no " + h.Event + " event"
		default:
			reason = profile.NotEnforced(h.Event)
		}
		if reason != "" {
			entry.NotEnforced = append(entry.NotEnforced, shownGap{profile.ID, reason})
		}
	}
	return entry
}

// addPluginProblems reports the plugins that hooks would look for in vain or find twice, and a Claude-shaped folder
// that Beech cannot write as it should.
func addPluginProblems(out *shown, view catalog.View, profiles []config.Profile) {
	problem := func(text string) {
		if !slices.Contains(out.Problems, text) {
			out.Problems = append(out.Problems, text)
		}
	}
	check := func(view catalog.View) {
		reports, err := launch.CheckClaudeFolder(view)
		if err != nil {
			problem(err.Error())
		}
		for _, report := range reports {
			problem(report)
		}
	}
	listed := map[string]bool{}
	for _, pkg := range view.Listed() {
		listed[pkg.Name+"@"+pkg.Marketplace] = true
	}
	for _, key := range claudedir.ProjectEnabled(view.Directory) {
		if !listed[key] {
			problem(fmt.Sprintf("the project turns the plugin %s on for Claude Code, and Beech does not provide it here", key))
		}
	}
	check(view)
	for _, profile := range profiles {
		if profile.Client != config.ClientClaude {
			continue
		}
		native, err := claudedir.Native(profile.Directory, view.Directory, view.MainDirectory)
		if err != nil {
			problem(err.Error() + ", so no plugin of this profile counts")
		}
		for _, key := range slices.Sorted(maps.Keys(native.Plugins)) {
			if listed[key] {
				problem(fmt.Sprintf("the plugin %s is active in the profile %s and in Beech, so it is there twice: "+
					"turn one of them off", key, profile.Directory))
			}
		}
		with := view
		with.Profile = profile.ID()
		check(with)
	}
}

func printShownProjectHooks(out io.Writer, list []shownProjectHook) {
	if len(list) > 0 {
		line(out, "project hooks:")
	}
	for _, hook := range list {
		text := hook.Event
		if hook.Matcher != "" {
			text += " on " + hook.Matcher
		}
		text += " (" + hook.File + ")"
		if hook.Command != "" {
			text += " [" + strings.ReplaceAll(hook.Command, "\n", " ") + "]"
		}
		text += ": " + hook.State
		for _, gap := range hook.NotEnforced {
			text += "; not enforced in " + gap.Profile + ": " + gap.Reason
		}
		if hook.Wrapper != "" {
			text += "; " + hook.Wrapper
		}
		line(out, "  %s", text)
	}
}
