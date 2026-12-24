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

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/launch"
	"github.com/valksor/beech/internal/store"
)

func runRuntime(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("unknown command\n" + usage)
	}
	flags := flag.NewFlagSet("runtime "+args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var minimum string
	var asJSON bool
	want := 1
	switch args[0] {
	case "list":
		flags.BoolVar(&asJSON, "json", false, "")
		want = 0
	case "set":
		flags.StringVar(&minimum, "minimum", "", "")
		want = 2
	case "remove":
	default:
		return errors.New("unknown command\n" + usage)
	}
	values, err := parseWant(flags, args[1:], want)
	if err != nil {
		return err
	}
	switch args[0] {
	case "list":
		return listRuntimes(ctx, os.Stdout, asJSON)
	case "set":
		return setRuntime(ctx, values[0], values[1], minimum)
	}
	name := values[0]
	return apply(ctx, func(settings *config.Config) (change, error) {
		old, ok := settings.Runtimes[name]
		if !ok {
			return change{}, fmt.Errorf("no runtime has the name %q: \"beech runtime list\" shows the names", name)
		}
		delete(settings.Runtimes, name)
		return change{title: "runtime " + name, old: old}, nil
	}, nil)
}

func setRuntime(ctx context.Context, name, path, minimum string) error {
	// Before the program runs, so that nothing runs for a change that cannot be made.
	if err := requireTerminal(); err != nil {
		return err
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("make the path absolute: %w", err)
	}
	version, err := launch.Version(ctx, name, path)
	if err != nil {
		return err
	}
	next := config.Runtime{Path: path, Version: version, Minimum: minimum}
	return apply(ctx, func(settings *config.Config) (change, error) {
		result := change{title: "runtime " + name, new: next}
		if old, ok := settings.Runtimes[name]; ok {
			result.old = old
		}
		if settings.Runtimes == nil {
			settings.Runtimes = map[string]config.Runtime{}
		}
		settings.Runtimes[name] = next
		if next.Below(version) {
			result.notes = []string{fmt.Sprintf("The version %s is below the minimum %s.", version, minimum)}
		}
		return result, nil
	}, nil)
}

type listedRuntime struct {
	Name string `json:"name"`
	config.Runtime
	Current      string   `json:"current_version,omitempty"`
	BelowMinimum bool     `json:"below_minimum"`
	Problems     []string `json:"problems,omitempty"`
}

// listRuntimes needs no terminal, because it changes no configuration.
func listRuntimes(ctx context.Context, out io.Writer, asJSON bool) error {
	home, err := store.Open()
	if err != nil {
		return err
	}
	settings, err := current()
	if err != nil {
		return err
	}
	list := []listedRuntime{}
	for _, name := range slices.Sorted(maps.Keys(settings.Runtimes)) {
		entry := listedRuntime{Name: name, Runtime: settings.Runtimes[name]}
		if problem := config.LinkProblem(home.Dir(), name, entry.Runtime); problem != "" {
			entry.Problems = append(entry.Problems, problem)
		}
		checked := entry.Version
		if version, err := launch.Version(ctx, name, entry.Path); err != nil {
			entry.Problems = append(entry.Problems, err.Error())
		} else {
			entry.Current, checked = version, version
		}
		entry.BelowMinimum = entry.Below(checked)
		list = append(list, entry)
	}
	if asJSON {
		return printJSON(out, list)
	}
	if len(list) == 0 {
		line(out, "No runtime is recorded.")
	}
	for _, entry := range list {
		now := entry.Current
		if now == "" {
			now = "unknown"
		}
		below := ""
		if entry.BelowMinimum {
			below = "  below the minimum " + entry.Minimum
		}
		line(out, "%s  %s  recorded %s  now %s%s", entry.Name, entry.Path, entry.Version, now, below)
		for _, problem := range entry.Problems {
			line(out, "  problem: %s", problem)
		}
	}
	return nil
}

// newRuntimes finds and shows the runtimes that the packages need and that config.json does not have.
func newRuntimes(
	ctx context.Context, out io.Writer, home store.Store, snapshot store.Snapshot,
) (map[string]config.Runtime, error) {
	names, err := launch.Needs(snapshot)
	if err != nil || len(names) == 0 {
		return nil, err
	}
	settings, _, err := config.Read(home.Dir())
	if err != nil {
		return nil, fmt.Errorf("the packages need runtimes, and config.json cannot record them: %w", err)
	}
	names = slices.DeleteFunc(names, func(name string) bool {
		_, ok := settings.Runtimes[name]
		return ok
	})
	if len(names) == 0 {
		return nil, nil
	}
	found := map[string]config.Runtime{}
	line(out, "")
	line(out, "Runtimes that the packages need. A yes records the ones with a version:")
	for _, name := range names {
		path, err := launch.Find(name, os.Getenv("PATH"))
		if err != nil {
			line(out, "  %s: missing", name)
			continue
		}
		version, err := launch.Version(ctx, name, path)
		if err != nil {
			line(out, "  %s: %s, not recorded: %v", name, path, err)
			continue
		}
		found[name] = config.Runtime{Path: path, Version: version}
		line(out, "  %s: %s, version %s", name, path, version)
	}
	return found, nil
}

// recordRuntimes reads config.json again, because it can change while the question waits.
func recordRuntimes(ctx context.Context, home store.Store, found map[string]config.Runtime) error {
	if len(found) == 0 {
		return nil
	}
	settings, before, err := config.Read(home.Dir())
	if err != nil {
		return err
	}
	if settings.Runtimes == nil {
		settings.Runtimes = map[string]config.Runtime{}
	}
	for name, runtime := range found {
		if _, ok := settings.Runtimes[name]; !ok {
			settings.Runtimes[name] = runtime
		}
	}
	return config.Write(ctx, home, before, settings)
}
