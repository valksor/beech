package manage

import (
	"context"
	"fmt"
	"os"
	"slices"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/launch"
	"github.com/valksor/beech/internal/store"
)

// NewRuntimes finds and shows the runtimes that the packages need and that config.json does not have.
func NewRuntimes(
	ctx context.Context, out *Lines, home store.Store, snapshot store.Snapshot,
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

// RecordRuntimes reads config.json again, because it can change while the question waits.
func RecordRuntimes(ctx context.Context, home store.Store, found map[string]config.Runtime) error {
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
