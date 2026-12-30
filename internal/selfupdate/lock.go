package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Masterminds/semver/v3"
	"github.com/valksor/beech/internal/buildinfo"
)

const stagePrefix = ".beech-update-"
const stagedBundle = "bundle"

var errBundleMoved = errors.New("the Beech installation changed during startup. Run the command again")

func installedExecutable() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("find the Beech executable: %w", err)
	}
	self, err = filepath.EvalSymlinks(self)
	if err != nil {
		return "", fmt.Errorf("%w: %w", errBundleMoved, err)
	}
	dir := filepath.Dir(self)
	if filepath.Base(dir) == stagedBundle && strings.HasPrefix(filepath.Base(filepath.Dir(dir)), stagePrefix) {
		return "", errBundleMoved
	}
	return self, nil
}

func homebrew(dir string) bool {
	cask := filepath.Dir(dir)
	return strings.EqualFold(filepath.Base(cask), "beech") && strings.EqualFold(filepath.Base(filepath.Dir(cask)), "Caskroom")
}

func lockBundle(dir string, operation int) (*os.File, error) {
	file, err := os.Open(dir)
	if err != nil {
		return nil, fmt.Errorf("open the Beech bundle: %w", err)
	}
	if err := syscall.Flock(int(file.Fd()), operation|syscall.LOCK_NB); err != nil {
		_ = file.Close() // reason: the lock was not taken
		if errors.Is(err, syscall.EWOULDBLOCK) {
			if operation == syscall.LOCK_EX {
				return nil, errors.New("the Beech bundle is in use. Stop its clients and wait for any detached hooks before updating")
			}
			return nil, errors.New("an update is in progress. Run the Beech command again")
		}
		return nil, fmt.Errorf("lock the Beech bundle: %w", err)
	}
	if _, err := activeBundle(file, dir); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

func activeBundle(file *os.File, dir string) (os.FileInfo, error) {
	locked, err := file.Stat()
	if err != nil {
		return nil, err
	}
	live, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errBundleMoved, err)
	}
	if !live.IsDir() || !os.SameFile(locked, live) {
		return nil, errBundleMoved
	}
	return live, nil
}

func readBundleVersion(dir string) (*semver.Version, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }() // reason: the root is only a directory handle
	info, err := root.Lstat(versionFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("the Beech VERSION file must be a regular file")
	}
	file, err := root.Open(versionFile)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }() // reason: it is only read
	data, err := io.ReadAll(io.LimitReader(file, 102))
	if err != nil {
		return nil, err
	}
	record, hasNewline := strings.CutSuffix(string(data), "\n")
	if !hasNewline || len(record) > 100 {
		return nil, errors.New("invalid Beech VERSION file")
	}
	version, err := semver.StrictNewVersion(record)
	if err != nil {
		return nil, errors.New("invalid Beech VERSION file")
	}
	return version, nil
}

// Hold protects the installed archive for the duration of a command.
func Hold() (*os.File, error) {
	if buildinfo.Version == "development" {
		return nil, nil
	}
	self, err := installedExecutable()
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(self)
	if !strings.EqualFold(filepath.Base(self), "beech") || homebrew(dir) {
		return nil, nil
	}
	return holdBundle(dir, buildinfo.Version)
}

func holdBundle(dir, version string) (*os.File, error) {
	file, err := lockBundle(dir, syscall.LOCK_SH)
	if err != nil {
		return nil, err
	}
	record, err := readBundleVersion(dir)
	if err == nil && record != nil && record.String() != version {
		err = errBundleMoved
	}
	if err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

type lockKey struct{}

// WithLock gives the detached hook launcher access to the caller's lock.
func WithLock(ctx context.Context, lock *os.File) context.Context {
	return context.WithValue(ctx, lockKey{}, lock)
}

// HeldLock returns the bundle lock, if this command holds one.
func HeldLock(ctx context.Context) *os.File {
	lock, _ := ctx.Value(lockKey{}).(*os.File)
	return lock
}

// InheritLock keeps the detached worker's copy of its caller's lock until the worker exits.
func InheritLock(descriptor int) (*os.File, error) {
	self, err := installedExecutable()
	if err != nil {
		return nil, err
	}
	syscall.CloseOnExec(descriptor)
	file := os.NewFile(uintptr(descriptor), "Beech bundle lock")
	if file == nil {
		return nil, errors.New("missing Beech bundle lock")
	}
	if _, err := activeBundle(file, filepath.Dir(self)); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	if err := syscall.Flock(descriptor, syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		return nil, errors.Join(fmt.Errorf("hold the Beech bundle for the hook worker: %w", err), file.Close())
	}
	return file, nil
}
