package config

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/valksor/beech/internal/scope"
)

// The states of the hooks of a project. An entry without one is not kept.
const (
	HooksOn     = "on"
	HooksPinned = "pinned"
)

// Project is the choice of a person about the hooks of the project itself.
type Project struct {
	// Directory is the top of a repository, or a folder with ".claude".
	Directory string `json:"directory"`
	Hooks     string `json:"hooks"`
	// Pinned is what was approved, only with "pinned".
	Pinned *Approval `json:"pinned,omitzero"`
}

// Approval holds the hooks that run.
type Approval struct {
	Hooks []PinnedHook `json:"hooks,omitzero"`
}

// PinnedHook is one approved hook. Command is there so that a person can see what a change replaced.
type PinnedHook struct {
	Event   string `json:"event"`
	Matcher string `json:"matcher,omitzero"`
	Command string `json:"command"`
	// Digest is of the event, the matcher and the whole declaration.
	Digest string `json:"digest"`
	// Files are the digests of the files of the project that the command names, by their path in the project.
	Files map[string]string `json:"files,omitzero"`
}

// Project is the entry for a project directory, and main is the same directory in the main checkout of a worktree, or
// empty. A worktree follows its main checkout. A directory below the one of an entry is another project.
func (c Config) Project(directory, main string) (Project, bool) {
	for _, path := range []string{directory, main} {
		i := slices.IndexFunc(c.Projects, func(p Project) bool { return path != "" && scope.SameDir(p.Directory, path) })
		if i >= 0 {
			return c.Projects[i], true
		}
	}
	return Project{}, false
}

func checkProjects(projects []Project) error {
	seen := map[string]bool{}
	for i, project := range projects {
		key := fmt.Sprintf("projects[%d]", i)
		switch {
		case !filepath.IsAbs(project.Directory) || seen[project.Directory]:
			return fmt.Errorf("%q: %q is not an absolute path that is there once", key+".directory", project.Directory)
		case project.Hooks != HooksOn && project.Hooks != HooksPinned:
			return fmt.Errorf("%q: %q is not %q or %q", key+".hooks", project.Hooks, HooksOn, HooksPinned)
		case project.Pinned != nil && project.Hooks != HooksPinned:
			return fmt.Errorf("%q: only %q has \"pinned\"", key, HooksPinned)
		}
		seen[project.Directory] = true
	}
	return nil
}
