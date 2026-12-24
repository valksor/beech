package projecthooks

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
)

// Project is what Beech knows of the hooks of one project directory.
type Project struct {
	Files
	// Entry is the choice of a person, and On says that there is one.
	Entry config.Project
	On    bool
	// Elsewhere are the hooks that only the local file of the main checkout of a worktree has, which do not run here.
	Elsewhere []Hook
}

// Load reads the choice and the hooks of the project directory. main is the same directory in the main checkout of a
// worktree, or empty.
func Load(settings config.Config, directory, main string) Project {
	result := Project{Files: Read(directory)}
	result.Entry, result.On = settings.Project(directory, main)
	if main == "" || scope.SameDir(directory, main) {
		return result
	}
	if _, err := os.Lstat(filepath.Join(directory, folder, LocalFile)); !errors.Is(err, fs.ErrNotExist) {
		return result
	}
	// reason: a broken file of the main checkout has no hooks here either way
	local, _, _ := readFile(main, LocalFile)
	for _, h := range local {
		if !slices.ContainsFunc(result.Hooks, func(own Hook) bool { return own.Pin.Digest == h.Pin.Digest }) {
			result.Elsewhere = append(result.Elsewhere, h)
		}
	}
	return result
}

// Unapproved reports whether the hook waits for "beech project approve".
func (p Project) Unapproved(h Hook) bool {
	return p.On && p.Entry.Hooks == config.HooksPinned && !Approved(p.Entry.Pinned, h)
}

// Runs are the hooks that Beech runs in a client that does not run them itself.
func (p Project) Runs() []Hook {
	if !p.On || p.Disabled {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(p.Hooks), func(h Hook) bool { return h.Unsupported != "" || p.Unapproved(h) })
}
