package main

import (
	"cmp"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
)

// shownSandbox is one package whose programs run in the sandbox here.
type shownSandbox struct {
	Package string `json:"package"`
	// Grant is what counts, and OtherSource says that there is one for another source.
	Grant       *config.Grant `json:"grant,omitzero"`
	OtherSource bool          `json:"other_source,omitzero"`
	SeemsToNeed []string      `json:"seems_to_need,omitempty"`
}

// addSandbox lists the confined packages of the matching rules, and says when nothing of them can start.
func addSandbox(out *shown, view catalog.View) {
	packages := map[string]bool{}
	for _, key := range valuedPackages(view) {
		packages[key] = true
	}
	for _, hook := range view.Hooks() {
		if hook.Matched {
			packages[hook.Package] = true
		}
	}
	// reason: the view has already reported a broken file, and the same copy applies here
	settings, _ := config.Load(view.Home)
	for _, key := range slices.Sorted(maps.Keys(packages)) {
		pkg, declared, ok := view.Installed(key)
		if !ok || !pkg.Confined {
			continue
		}
		entry := shownSandbox{Package: key, SeemsToNeed: seemsToNeed(pkg.Root, declared)}
		if grant, ok := settings.Grants[key]; ok {
			if grant.Source == pkg.Source {
				entry.Grant = &grant
			} else {
				entry.OtherSource = true
			}
		}
		out.Sandbox = append(out.Sandbox, entry)
	}
	addProjectSandbox(out, view, settings)
	if len(out.Sandbox) == 0 {
		return
	}
	if err := sandbox.Available(); err != nil {
		out.Problems = append(out.Problems, "nothing of a package in the sandbox starts: "+err.Error())
	}
}

func printShownSandbox(out io.Writer, entries []shownSandbox) {
	if len(entries) > 0 {
		line(out, "in the sandbox:")
	}
	for _, entry := range entries {
		text := "  " + entry.Package + ": "
		switch {
		case entry.Grant != nil:
			text += "grants " + cmp.Or(entry.Grant.Flags(), "nothing")
		case entry.OtherSource:
			text += "no grant" + otherSource
		default:
			text += "no grant"
		}
		if len(entry.SeemsToNeed) > 0 {
			text += "; seems to need " + strings.Join(entry.SeemsToNeed, " ")
		}
		line(out, "%s", text)
	}
}

// addProjectSandbox lists the hooks of the project, which are no package.
func addProjectSandbox(out *shown, view catalog.View, settings config.Config) {
	if entry, on := settings.Project(view.Directory, view.MainDirectory); on && entry.Sandbox {
		out.Sandbox = append(out.Sandbox, shownSandbox{Package: config.ProjectKey, Grant: entry.Grant})
	}
}
