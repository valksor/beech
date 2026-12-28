package manage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/projecthooks"
	"github.com/valksor/beech/internal/scope"
)

// ShownProject is one entry of "projects" as a person sees it.
type ShownProject struct {
	Directory string `json:"directory"`
	Hooks     string `json:"hooks"`
	// Approved counts the approved hooks of "pinned".
	Approved int `json:"approved,omitzero"`
	// Home, Sandbox and Grant are as in config.json.
	Home    *config.Mirror `json:"home,omitzero"`
	Sandbox bool           `json:"sandbox,omitzero"`
	Grant   *config.Grant  `json:"grant,omitzero"`
}

// ShownProjectOf leaves out the approval itself, and counts it.
func ShownProjectOf(p config.Project) ShownProject {
	result := ShownProject{Directory: p.Directory, Hooks: p.Hooks, Home: p.Home, Sandbox: p.Sandbox, Grant: p.Grant}
	if p.Pinned != nil {
		result.Approved = len(p.Pinned.Hooks)
	}
	return result
}

// ProjectDirectory is the resolved top of a repository, or a folder with ".claude".
func ProjectDirectory(name string) (string, error) {
	location, err := scope.Locate(name)
	if err != nil {
		return "", err
	}
	if _, err := os.Lstat(filepath.Join(location.Dir, ".git")); err == nil {
		return location.Dir, nil
	}
	if info, err := os.Stat(filepath.Join(location.Dir, ".claude")); err == nil && info.IsDir() {
		return location.Dir, nil
	}
	return "", fmt.Errorf("%q is not the top of a repository and has no folder \".claude\"", location.Dir)
}

// LoadProject reads the hooks of the directory, and follows the main checkout of a worktree.
func LoadProject(settings config.Config, directory string) (projecthooks.Project, error) {
	location, err := scope.Locate(directory)
	if err != nil {
		return projecthooks.Project{}, err
	}
	return projecthooks.Load(settings, location.Dir, location.MainDir), nil
}

// Supported are the hooks that Beech can run.
func Supported(project projecthooks.Project) []projecthooks.Hook {
	return slices.DeleteFunc(slices.Clone(project.Hooks), func(h projecthooks.Hook) bool { return h.Unsupported != "" })
}

// ProjectNotes say what a yes starts, and list each hook that would run now.
func ProjectNotes(entry config.Project, project projecthooks.Project) []string {
	runs := "In clients other than Claude Code, Beech runs these hooks with your rights and outside any sandbox."
	if entry.Sandbox {
		runs = "In clients other than Claude Code, Beech runs these hooks in its sandbox. Claude Code runs them " +
			"itself, outside of it."
	}
	notes := []string{
		runs,
		"In Claude Code, the shell wrapper of \"beech connect\" gives these hooks the packages of Beech.",
		"They are code of the branch that is checked out, so another branch can run other code.",
	}
	if entry.Grant != nil {
		notes = append(notes, GrantNotes(*entry.Grant)...)
	}
	if entry.Home != nil {
		notes = append(notes, MirrorNote("these hooks", *entry.Home))
	}
	if entry.Hooks == config.HooksPinned {
		notes = append(notes, "A new or changed hook, or a changed file that it names, does not run until "+
			"\"beech project approve\".")
	} else {
		notes = append(notes, "A new or changed hook runs at once, and one that only a newer Beech supports.")
	}
	notes = append(notes, project.Problems...)
	if project.Disabled {
		notes = append(notes, "\"disableAllHooks\" is true in the project, so no hook runs.")
	}
	notes = append(notes, "Hooks now:")
	if len(project.Hooks) == 0 {
		notes = append(notes, "  none")
	}
	for _, h := range project.Hooks {
		text := fmt.Sprintf("  %s (%s)", projecthooks.Text(h.Pin), h.Source)
		if h.Unsupported != "" {
			text += ", not supported: " + h.Unsupported
		}
		notes = append(notes, text)
		if entry.Hooks == config.HooksPinned && len(h.Pin.Files) > 0 {
			notes = append(notes, "    files: "+strings.Join(slices.Sorted(maps.Keys(h.Pin.Files)), ", "))
		}
	}
	for _, h := range project.Elsewhere {
		notes = append(notes, "  not here, only in the "+projecthooks.LocalFile+" of the main checkout: "+
			projecthooks.Text(h.Pin))
	}
	return notes
}

// ProjectChoice is what a person gives a project beside the directory.
type ProjectChoice struct {
	Hooks   string
	Home    *config.Mirror
	Sandbox bool
	Grant   config.Grant
	Network []string
}

// entry is the entry of the directory, without the approval of "pinned".
func (c ProjectChoice) entry(directory, beech string) (config.Project, error) {
	result := config.Project{Directory: directory, Hooks: c.Hooks, Home: c.Home, Sandbox: c.Sandbox}
	if c.Grant.Flags() == "" && len(c.Network) == 0 {
		return result, nil
	}
	if !c.Sandbox {
		return config.Project{}, errors.New("a grant is for the hooks in the sandbox: give --sandbox too")
	}
	grant, err := CheckedGrant(c.Grant, c.Network, beech)
	result.Grant = &grant
	return result, err
}

// SetProject makes or replaces the entry of a project, and approves the hooks that a "pinned" one has now.
func (m Manager) SetProject(ctx context.Context, name string, choice ProjectChoice) (*Change, error) {
	return m.Config(ctx, func(settings *config.Config) (Edit, error) {
		directory, err := ProjectDirectory(name)
		if err != nil {
			return Edit{}, err
		}
		entry, err := choice.entry(directory, m.Home.Dir())
		if err != nil {
			return Edit{}, err
		}
		project, err := LoadProject(*settings, directory)
		if err != nil {
			return Edit{}, err
		}
		if entry.Hooks == config.HooksPinned {
			// An approval of a part would drop the rest without a word.
			if len(project.Problems) > 0 {
				return Edit{}, errors.New(strings.Join(project.Problems, "; "))
			}
			entry.Pinned = projecthooks.Approval(Supported(project))
		}
		result := Edit{Title: "project " + directory, New: ShownProjectOf(entry), Notes: ProjectNotes(entry, project)}
		i := slices.IndexFunc(settings.Projects, func(p config.Project) bool { return scope.SameDir(p.Directory, directory) })
		if i < 0 {
			settings.Projects = append(settings.Projects, entry)
			return result, nil
		}
		old := settings.Projects[i]
		result.Old = ShownProjectOf(old)
		// The new entry takes the place of the approval, so a yes also approves what changed since.
		if old.Hooks == config.HooksPinned {
			if differences := projecthooks.Differences(old.Pinned, Supported(project)); len(differences) > 0 {
				result.Notes = append(append(result.Notes, "A yes also approves these changed hooks:"), differences...)
			}
		}
		entry.Directory = settings.Projects[i].Directory
		settings.Projects[i] = entry
		return result, nil
	})
}

// ApproveProject approves the hooks that a "pinned" project has now.
func (m Manager) ApproveProject(ctx context.Context, name string) (*Change, error) {
	return repeatable(ctx, func(context.Context) (*Change, error) {
		directory, err := ProjectDirectory(name)
		if err != nil {
			return nil, err
		}
		settings, _, err := config.Read(m.Home.Dir())
		if err != nil {
			return nil, err
		}
		project, err := LoadProject(settings, directory)
		if err != nil {
			return nil, err
		}
		switch {
		case !project.On || project.Entry.Hooks != config.HooksPinned:
			return nil, fmt.Errorf("the hooks of %q are not pinned: run \"beech project set\" with --hooks pinned", directory)
		case !scope.SameDir(project.Entry.Directory, directory):
			return nil, fmt.Errorf("%q follows %q: run \"beech project set\" with --hooks pinned for it, to approve "+
				"what it has", directory, project.Entry.Directory)
		case len(project.Problems) > 0:
			return nil, errors.New(strings.Join(project.Problems, "; "))
		}
		differences := projecthooks.Differences(project.Entry.Pinned, Supported(project))
		if len(differences) == 0 {
			return &Change{Preview: Preview{Lines: Lines{"Nothing changed since the approval."}, Nothing: true}}, nil
		}
		return m.edit(func(settings *config.Config) (Edit, error) {
			i := slices.IndexFunc(settings.Projects, func(p config.Project) bool {
				return p.Directory == project.Entry.Directory
			})
			if i < 0 {
				return Edit{}, errors.New("config.json changed: run the command again")
			}
			result := Edit{Title: "project " + directory, Old: ShownProjectOf(settings.Projects[i]), Notes: differences}
			settings.Projects[i].Pinned = projecthooks.Approval(Supported(project))
			result.New = ShownProjectOf(settings.Projects[i])
			return result, nil
		})
	})
}

// RemoveProject also takes a directory that is gone.
func (m Manager) RemoveProject(ctx context.Context, name string) (*Change, error) {
	directory, err := filepath.Abs(name)
	if err != nil {
		return nil, fmt.Errorf("make %s absolute: %w", name, err)
	}
	return m.Config(ctx, func(settings *config.Config) (Edit, error) {
		i := slices.IndexFunc(settings.Projects, func(p config.Project) bool {
			return p.Directory == directory || scope.SameDir(p.Directory, directory)
		})
		if i < 0 {
			return Edit{}, fmt.Errorf("%q has no entry: \"beech project list\" shows them", directory)
		}
		result := Edit{
			Title: "project " + directory, Old: ShownProjectOf(settings.Projects[i]),
			Notes: Lines{"Beech then runs no hook of this project. Claude Code still runs them itself."},
		}
		settings.Projects = slices.Delete(settings.Projects, i, i+1)
		return result, nil
	})
}
