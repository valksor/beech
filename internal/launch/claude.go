package launch

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/claudedir"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
)

// folderLock is the file in a Claude-shaped folder that one writer at a time holds.
const folderLock = "beech.lock"

// folderWait is how long a program waits for another one that writes the folder.
const folderWait = 10 * time.Second

// profileFolder is the folder of the profile of Claude Code of the view, or empty without one.
func profileFolder(view catalog.View) string {
	if view.Profile == "" {
		return ""
	}
	// reason: the view has reported a broken file, and the last valid copy applies here too
	settings, _ := config.Load(view.Home)
	i := slices.IndexFunc(settings.Profiles, func(p config.Profile) bool {
		return p.Client == config.ClientClaude &&
			(p.ID() == view.Profile || p.Directory == view.Profile || scope.SameDir(p.Directory, view.Profile))
	})
	if i < 0 {
		return ""
	}
	return settings.Profiles[i].Directory
}

// registry is what the Claude-shaped folder of the view lists.
func registry(view catalog.View, profile string) claudedir.Registry {
	var native claudedir.Registry
	if profile != "" {
		// reason: a broken file of the profile gives no plugin, and "beech show" reports it
		native, _ = claudedir.Native(profile, view.Directory, view.MainDirectory)
	}
	return claudedir.Build(view.Listed(), native)
}

// fillPrivate gives the Claude-shaped folder in a sandbox the packages that the program can read: its own and those
// that it needs. Its home is shared by each project, so nothing of one project belongs there.
func fillPrivate(view catalog.View, pkg catalog.Package) func(*os.Root, string, func() (func() error, error)) error {
	listed := slices.DeleteFunc(view.Listed(), func(l catalog.Listed) bool {
		return l.Root != pkg.Root && !slices.Contains(pkg.Requires, l.Root)
	})
	wanted := claudedir.Build(listed, claudedir.Registry{})
	return func(root *os.Root, folder string, lock func() (func() error, error)) error {
		// reason: what the package itself put in the way stays, and only its own programs look there
		_, err := claudedir.Sync(root, folder, wanted, lock)
		return err
	}
}

// fillFolder writes the registry into a Claude-shaped folder and returns what stays wrong there.
func fillFolder(folder string, wanted claudedir.Registry) (reports []string, err error) {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", folder, err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	return claudedir.Sync(root, folder, wanted, func() (func() error, error) {
		ctx, cancel := context.WithTimeout(context.Background(), folderWait)
		defer cancel()
		return store.Flock(ctx, filepath.Join(folder, folderLock))
	})
}

// CheckClaudeFolder says what stays wrong in the Claude-shaped folder of the view. It writes nothing.
func CheckClaudeFolder(view catalog.View) (reports []string, err error) {
	profile := profileFolder(view)
	_, folder, err := claudeIdentity(view, profile)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", folder, err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	return claudedir.Check(root, folder, registry(view, profile))
}
