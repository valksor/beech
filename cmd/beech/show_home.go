package main

import (
	"io"
	"slices"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/manage"
	"github.com/valksor/beech/internal/mirror"
	"github.com/valksor/beech/internal/projecthooks"
)

const (
	notWrapped  = "the wrapper does not cover this hook"
	outsideBox  = "Claude Code runs it itself, outside the sandbox"
	mirrorsHint = manage.MirrorsHint
)

// addHomes reports what is wrong in the mirrored homes, and lists what may need one.
func addHomes(out *shown, view catalog.View, settings config.Config, project projecthooks.Project) {
	problems, err := mirror.Problems(view.Home)
	slices.Sort(problems)
	out.Problems = append(out.Problems, problems...)
	if err != nil {
		out.Problems = append(out.Problems, err.Error())
	}
	for _, key := range valuedPackages(view) {
		pkg, _, ok := view.Installed(key)
		if _, mirrored := view.MirrorHome(key); ok && !mirrored && !pkg.Confined && namesFixedPaths(pkg.Root) {
			out.FixedPaths = append(out.FixedPaths, key)
		}
	}
	entry, _ := settings.Project(view.Directory, view.MainDirectory)
	if entry.Home == nil && projectNamesFixedPaths(view.Directory, project) {
		out.FixedPaths = append(out.FixedPaths, config.ProjectKey)
	}
}

func printShownFixedPaths(out io.Writer, names []string) {
	for _, name := range names {
		line(out, "note: %s: %s", name, mirrorsHint)
	}
}
