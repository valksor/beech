package manage

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/projecthooks"
)

// MirrorsHint tells a person that a mirrored home can help a package or a project.
const MirrorsHint = "names fixed paths of ~/.claude, so a mirrored home can help: --mirror-home"

// fixedPaths finds a text that names a fixed path of the folder of Claude Code.
var fixedPaths = regexp.MustCompile(`\.claude/plugins\b|(?:~|\$HOME|\$\{HOME\})/\.claude\b`)

// NamesFixedPaths reports whether a file of the folder has a fixed path of the folder of Claude Code.
func NamesFixedPaths(root string) bool {
	found := false
	readFiles(root, func(text string, _ bool) { found = found || fixedPaths.MatchString(text) })
	return found
}

// ProjectNamesFixedPaths looks into the commands of the project hooks and into the files that they name.
func ProjectNamesFixedPaths(directory string, project projecthooks.Project) bool {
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

// MirrorNote says what a mirrored home holds, for a person who turns it on.
func MirrorNote(owner string, home config.Mirror) string {
	note := "Mirrored home: " + owner + " get as HOME a folder that links your home folder. Of \".claude\" it has " +
		"the folder of Beech"
	if len(home.Link) > 0 {
		names := slices.Clone(home.Link)
		slices.Sort(names)
		note += " and your " + strings.Join(names, ", ") + ", which they can change"
	}
	return note + ". It confines nothing."
}
