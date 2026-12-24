package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/projecthooks"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
)

const hooksOff = "off"

// shownProject is one entry of "projects" as a person sees it.
type shownProject struct {
	Directory string `json:"directory"`
	Hooks     string `json:"hooks"`
	// Approved counts the approved hooks of "pinned".
	Approved int `json:"approved,omitzero"`
	// Home, Sandbox and Grant are as in config.json.
	Home    *config.Mirror `json:"home,omitzero"`
	Sandbox bool           `json:"sandbox,omitzero"`
	Grant   *config.Grant  `json:"grant,omitzero"`
}

func projectEntry(p config.Project) shownProject {
	result := shownProject{Directory: p.Directory, Hooks: p.Hooks, Home: p.Home, Sandbox: p.Sandbox, Grant: p.Grant}
	if p.Pinned != nil {
		result.Approved = len(p.Pinned.Hooks)
	}
	return result
}

func runProject(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("unknown command\n" + usage)
	}
	flags := flag.NewFlagSet("project "+args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var choice projectChoice
	var asJSON bool
	want := 1
	switch args[0] {
	case "list":
		flags.BoolVar(&asJSON, "json", false, "")
		want = 0
	case "set":
		choice.register(flags)
	case "approve", "remove":
	default:
		return errors.New("unknown command\n" + usage)
	}
	values, err := parseWant(flags, args[1:], want)
	if err != nil {
		return err
	}
	switch args[0] {
	case "list":
		return listProjects(os.Stdout, asJSON)
	case "remove":
		return removeProject(ctx, values[0])
	}
	if err := requireTerminal(); err != nil {
		return err
	}
	directory, err := projectDirectory(values[0])
	if err != nil {
		return err
	}
	if args[0] == "approve" {
		return approveProject(ctx, directory)
	}
	switch choice.hooks {
	case hooksOff:
		if flags.NFlag() > 1 {
			return errors.New("--hooks off removes the entry, so it takes no other flag")
		}
		return removeProject(ctx, directory)
	case config.HooksOn, config.HooksPinned:
		return setProject(ctx, directory, choice)
	}
	return fmt.Errorf("give --hooks %s, %s or %s", config.HooksOn, hooksOff, config.HooksPinned)
}

// projectDirectory is the resolved top of a repository, or a folder with ".claude".
func projectDirectory(name string) (string, error) {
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

// loadProject reads the hooks of the directory, and follows the main checkout of a worktree.
func loadProject(settings config.Config, directory string) (projecthooks.Project, error) {
	location, err := scope.Locate(directory)
	if err != nil {
		return projecthooks.Project{}, err
	}
	return projecthooks.Load(settings, location.Dir, location.MainDir), nil
}

// supported are the hooks that Beech can run.
func supported(project projecthooks.Project) []projecthooks.Hook {
	return slices.DeleteFunc(slices.Clone(project.Hooks), func(h projecthooks.Hook) bool { return h.Unsupported != "" })
}

func setProject(ctx context.Context, directory string, choice projectChoice) error {
	home, err := store.Open()
	if err != nil {
		return err
	}
	entry, err := choice.entry(directory, home.Dir())
	if err != nil {
		return err
	}
	return apply(ctx, func(settings *config.Config) (change, error) {
		project, err := loadProject(*settings, directory)
		if err != nil {
			return change{}, err
		}
		entry := entry
		if entry.Hooks == config.HooksPinned {
			// An approval of a part would drop the rest without a word.
			if len(project.Problems) > 0 {
				return change{}, errors.New(strings.Join(project.Problems, "; "))
			}
			entry.Pinned = projecthooks.Approval(supported(project))
		}
		result := change{title: "project " + directory, new: projectEntry(entry), notes: projectNotes(entry, project)}
		i := slices.IndexFunc(settings.Projects, func(p config.Project) bool { return scope.SameDir(p.Directory, directory) })
		if i < 0 {
			settings.Projects = append(settings.Projects, entry)
			return result, nil
		}
		result.old = projectEntry(settings.Projects[i])
		entry.Directory = settings.Projects[i].Directory
		settings.Projects[i] = entry
		return result, nil
	}, nil)
}

// projectNotes say what a yes starts, and list each hook that would run now.
func projectNotes(entry config.Project, project projecthooks.Project) []string {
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
		notes = append(notes, grantNotes(*entry.Grant)...)
	}
	if entry.Home != nil {
		notes = append(notes, mirrorNote("these hooks", *entry.Home))
	}
	if entry.Hooks == config.HooksPinned {
		notes = append(notes, "A new or changed hook, or a changed file that it names, does not run until "+
			"\"beech project approve\".")
	} else {
		notes = append(notes, "A new or changed hook runs at once.")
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

func approveProject(ctx context.Context, directory string) error {
	settings, err := current()
	if err != nil {
		return err
	}
	project, err := loadProject(settings, directory)
	if err != nil {
		return err
	}
	switch {
	case !project.On || project.Entry.Hooks != config.HooksPinned:
		return fmt.Errorf("the hooks of %q are not pinned: run \"beech project set\" with --hooks pinned", directory)
	case !scope.SameDir(project.Entry.Directory, directory):
		return fmt.Errorf("%q follows %q: run \"beech project set\" with --hooks pinned for it, to approve what it has",
			directory, project.Entry.Directory)
	case len(project.Problems) > 0:
		return errors.New(strings.Join(project.Problems, "; "))
	}
	differences := projecthooks.Differences(project.Entry.Pinned, supported(project))
	if len(differences) == 0 {
		line(os.Stdout, "Nothing changed since the approval.")
		return nil
	}
	return apply(ctx, func(settings *config.Config) (change, error) {
		i := slices.IndexFunc(settings.Projects, func(p config.Project) bool { return p.Directory == project.Entry.Directory })
		if i < 0 {
			return change{}, errors.New("config.json changed: run the command again")
		}
		result := change{title: "project " + directory, old: projectEntry(settings.Projects[i]), notes: differences}
		settings.Projects[i].Pinned = projecthooks.Approval(supported(project))
		result.new = projectEntry(settings.Projects[i])
		return result, nil
	}, nil)
}

// removeProject also takes a directory that is gone.
func removeProject(ctx context.Context, name string) error {
	directory, err := filepath.Abs(name)
	if err != nil {
		return fmt.Errorf("make %s absolute: %w", name, err)
	}
	return apply(ctx, func(settings *config.Config) (change, error) {
		i := slices.IndexFunc(settings.Projects, func(p config.Project) bool {
			return p.Directory == directory || scope.SameDir(p.Directory, directory)
		})
		if i < 0 {
			return change{}, fmt.Errorf("%q has no entry: \"beech project list\" shows them", directory)
		}
		result := change{
			title: "project " + directory, old: projectEntry(settings.Projects[i]),
			notes: []string{"Beech then runs no hook of this project. Claude Code still runs them itself."},
		}
		settings.Projects = slices.Delete(settings.Projects, i, i+1)
		return result, nil
	}, nil)
}

func listProjects(out io.Writer, asJSON bool) error {
	settings, err := current()
	if err != nil {
		return err
	}
	list := []shownProject{}
	for _, p := range settings.Projects {
		list = append(list, projectEntry(p))
	}
	if asJSON {
		return printJSON(out, list)
	}
	if len(list) == 0 {
		line(out, "There is no project whose hooks Beech runs.")
	}
	for _, p := range list {
		text := p.Directory + "  hooks: " + p.Hooks
		if p.Hooks == config.HooksPinned {
			text += fmt.Sprintf(" (%d approved)", p.Approved)
		}
		line(out, "%s", text)
	}
	return nil
}
