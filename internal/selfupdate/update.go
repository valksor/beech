// Package selfupdate installs Beech and its bundled scanner from GitHub Releases.
package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/valksor/beech/internal/buildinfo"
	"golang.org/x/sys/unix"
)

// Result describes the version comparison and any cleanup left after a successful update.
type Result struct {
	Installed string
	Latest    string
	Updated   bool
	Warning   error
}

type installation struct {
	dir     string
	version *semver.Version
}

// Update installs a newer release into the directory of the running executable.
func Update(ctx context.Context, prerelease bool) (Result, error) {
	self, err := installedExecutable()
	if err != nil {
		return Result{}, err
	}
	dir := filepath.Dir(self)
	if homebrew(dir) {
		return Result{}, errors.New("use brew upgrade --cask valksor/tap/beech for this installation")
	}
	version, err := semver.StrictNewVersion(buildinfo.Version)
	if err != nil || !strings.EqualFold(filepath.Base(self), "beech") {
		return Result{}, errors.New("install a Beech archive from GitHub Releases to use beech update")
	}
	platform := runtime.GOOS + "-" + runtime.GOARCH
	switch platform {
	case "darwin-arm64", "linux-arm64", "linux-amd64":
	default:
		return Result{}, fmt.Errorf("there is no Beech release archive for %s", platform)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return Result{}, fmt.Errorf("find the current directory: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	return (installation{dir, version}).update(ctx, githubRepository(), platform, cwd, prerelease)
}

func (i installation) installedVersion() (*semver.Version, error) {
	record, err := readBundleVersion(i.dir)
	if err != nil {
		return nil, fmt.Errorf("read the installed Beech version: %w", err)
	}
	if record == nil {
		return i.version, nil
	}
	return record, nil
}

func outsideBundle(dir, cwd string) error {
	real, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return fmt.Errorf("resolve the current directory: %w", err)
	}
	bundle, err := os.Stat(dir)
	if err != nil {
		return err
	}
	for candidate := real; ; candidate = filepath.Dir(candidate) {
		info, err := os.Stat(candidate)
		if err != nil {
			return err
		}
		if os.SameFile(info, bundle) {
			return errors.New("change to a directory outside the Beech bundle before updating")
		}
		if filepath.Dir(candidate) == candidate {
			return nil
		}
	}
}

func updateParent(dir string) (string, error) {
	parent := filepath.Dir(dir)
	info, err := os.Stat(parent)
	if err != nil {
		return "", err
	}
	if info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0o022 != 0 {
		return "", errors.New("use a Beech bundle whose parent directory you own and only its owner can write")
	}
	return parent, nil
}

func (i installation) check() error {
	if err := checkBundle(i.dir); err != nil {
		return fmt.Errorf("install Beech in its own directory to use beech update: %w", err)
	}
	return nil
}

func (i installation) update(ctx context.Context, repo repository, platform, cwd string, prerelease bool) (result Result, err error) {
	if err := outsideBundle(i.dir, cwd); err != nil {
		return result, err
	}
	if err := i.check(); err != nil {
		return result, err
	}
	current, err := i.installedVersion()
	if err != nil {
		return result, err
	}
	selected, err := repo.latest(ctx, prerelease)
	if err != nil {
		return result, err
	}
	result = Result{Installed: current.String(), Latest: selected.Version.String()}
	if !selected.Version.GreaterThan(current) {
		return result, nil
	}

	parent, err := updateParent(i.dir)
	if err != nil {
		return result, err
	}
	work, err := os.MkdirTemp(parent, stagePrefix)
	if err != nil {
		return result, fmt.Errorf("create a directory beside the Beech bundle: %w", err)
	}
	workspace, err := os.Open(work)
	if err != nil {
		return result, errors.Join(err, os.Remove(work))
	}
	defer func() { _ = workspace.Close() }() // reason: the workspace is only a directory handle
	info, err := activeBundle(workspace, work)
	if err != nil {
		return result, err
	}
	if info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0o077 != 0 {
		return result, errors.New("the Beech update directory is not private")
	}
	staged := filepath.Join(work, stagedBundle)
	defer func() {
		if _, check := activeBundle(workspace, work); check != nil {
			cleanup := fmt.Errorf("the update directory moved before cleanup: %w", check)
			if result.Updated {
				result.Warning = cleanup
			} else {
				err = errors.Join(err, cleanup)
			}
			return
		}
		// If another program put files in the old bundle, leave them where the user can recover them.
		if result.Updated {
			if check := checkBundle(staged); check != nil {
				result.Warning = fmt.Errorf("the previous bundle remains at %s: %w", staged, check)
				return
			}
		}
		if cleanup := os.RemoveAll(work); cleanup != nil {
			cleanup = fmt.Errorf("remove the update directory %s: %w", work, cleanup)
			if result.Updated {
				result.Warning = cleanup
			} else {
				err = errors.Join(err, cleanup)
			}
		}
	}()
	if err := prepareBundle(ctx, repo, selected, platform, work, staged); err != nil {
		return result, err
	}
	result.Installed, result.Updated, err = i.activate(ctx, workspace, selected.Version)
	return result, err
}

func prepareBundle(ctx context.Context, repo repository, selected release, platform, work, staged string) error {
	archive, err := os.CreateTemp(work, "archive-")
	if err != nil {
		return fmt.Errorf("create the archive file: %w", err)
	}
	defer func() { _ = archive.Close() }() // reason: the file is temporary, and writes are checked by download
	if err := repo.download(ctx, selected, platform, archive); err != nil {
		return err
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := os.Mkdir(staged, 0o755); err != nil {
		return err
	}
	if err := unpackBundle(archive, staged); err != nil {
		return fmt.Errorf("unpack the Beech release archive: %w", err)
	}
	record, err := readBundleVersion(staged)
	if err != nil {
		return fmt.Errorf("read the Beech version in the archive: %w", err)
	}
	if record == nil {
		return os.WriteFile(filepath.Join(staged, versionFile), []byte(selected.Version.String()+"\n"), 0o644)
	}
	if record.String() != selected.Version.String() {
		return errors.New("the archive's VERSION file does not match the GitHub release")
	}
	return nil
}

func (i installation) activate(ctx context.Context, workspace *os.File, latest *semver.Version) (string, bool, error) {
	lock, err := lockBundle(i.dir, syscall.LOCK_EX)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = lock.Close() }() // reason: close releases the installation lock
	version, err := i.installedVersion()
	if err != nil {
		return "", false, err
	}
	if !latest.GreaterThan(version) {
		return version.String(), false, nil
	}
	if err := i.check(); err != nil {
		return version.String(), false, err
	}
	info, err := activeBundle(lock, i.dir)
	if err != nil {
		return version.String(), false, err
	}
	if _, err := activeBundle(workspace, workspace.Name()); err != nil {
		return version.String(), false, err
	}
	stagedFD, err := unix.Openat(int(workspace.Fd()), stagedBundle, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return version.String(), false, fmt.Errorf("open the verified Beech bundle: %w", err)
	}
	staged := os.NewFile(uintptr(stagedFD), stagedBundle)
	defer func() { _ = staged.Close() }() // reason: the staged bundle is only a directory handle
	owner := info.Sys().(*syscall.Stat_t)
	if owner.Uid != uint32(os.Geteuid()) {
		return version.String(), false, errors.New("update the Beech bundle as its owner")
	}
	if err := staged.Chown(-1, int(owner.Gid)); err != nil {
		return version.String(), false, fmt.Errorf("set the group of the new Beech bundle: %w", err)
	}
	if err := staged.Chmod(info.Mode() & (os.ModePerm | os.ModeSetgid | os.ModeSticky)); err != nil {
		return version.String(), false, fmt.Errorf("set the permissions of the new Beech bundle: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return version.String(), false, err
	}
	if err := exchangeBundles(i.dir, workspace); err != nil {
		return version.String(), false, fmt.Errorf("exchange Beech bundles on this filesystem: %w", err)
	}
	return version.String(), true, nil
}
