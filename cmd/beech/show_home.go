package main

import (
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/mirror"
	"github.com/valksor/beech/internal/projecthooks"
)

const (
	notWrapped  = "the wrapper does not cover this hook"
	outsideBox  = "Claude Code runs it itself, outside the sandbox"
	mirrorsHint = "names fixed paths of ~/.claude, so a mirrored home can help: --mirror-home"
)

// fixedPaths finds a text that names a fixed path of the folder of Claude Code.
var fixedPaths = regexp.MustCompile(`\.claude/plugins\b|(?:~|\$HOME|\$\{HOME\})/\.claude\b`)

// namesFixedPaths reports whether a file of the folder has a fixed path of the folder of Claude Code.
func namesFixedPaths(root string) bool {
	found := false
	readFiles(root, func(text string, _ bool) { found = found || fixedPaths.MatchString(text) })
	return found
}

// projectNamesFixedPaths looks into the commands of the project hooks and into the files that they name.
func projectNamesFixedPaths(directory string, project projecthooks.Project) bool {
	return slices.ContainsFunc(project.Hooks, func(h projecthooks.Hook) bool {
		if fixedPaths.MatchString(strings.Join(append([]string{h.Command}, h.Args...), " ")) {
			return true
		}
		return slices.ContainsFunc(slices.Collect(maps.Keys(h.Pin.Files)), func(name string) bool {
			// reason: a file that cannot be read gives no hint
			data, err := os.ReadFile(filepath.Join(directory, name))
			return err == nil && len(data) <= scannedSize && fixedPaths.Match(data)
		})
	})
}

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
