package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// heldFrom keeps the descriptor above the ones that a shell script uses for itself.
const heldFrom = 10

// PackageDir is the copy of one package in a snapshot folder.
func PackageDir(snapshot, market, name, version string) string {
	return filepath.Join(snapshot, "cache", market, name, version)
}

// Executables calls visit for each file below dir that can run. visit can return fs.SkipAll.
func Executables(dir string, visit func(file string) error) error {
	err := filepath.WalkDir(dir, func(name string, found fs.DirEntry, err error) error {
		if err != nil || !found.Type().IsRegular() {
			return err
		}
		info, err := found.Info()
		if err != nil || info.Mode()&0o111 == 0 {
			return err
		}
		return visit(name)
	})
	if err != nil {
		return fmt.Errorf("find the programs in %s: %w", dir, err)
	}
	return nil
}

// Share takes a shared lock of a snapshot, so a cleanup sees the use. Closing the file releases it.
func Share(snapshot string) (*os.File, error) {
	file, err := os.Open(filepath.Join(snapshot, snapshotFile))
	if err != nil {
		return nil, fmt.Errorf("open the snapshot: %w", err)
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		return nil, errors.Join(fmt.Errorf("lock %s: %w", file.Name(), err), file.Close())
	}
	return file, nil
}

// claim takes the lock of a snapshot for its removal, or reports that a program holds it.
func claim(snapshot string) (release func() error, inUse bool, err error) {
	release = func() error { return nil }
	file, err := os.Open(filepath.Join(snapshot, snapshotFile))
	// Without the file, no program can hold the folder.
	if errors.Is(err, fs.ErrNotExist) {
		return release, false, nil
	}
	if err != nil {
		return release, false, fmt.Errorf("open the snapshot: %w", err)
	}
	switch err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); {
	case errors.Is(err, syscall.EWOULDBLOCK):
		return release, true, file.Close()
	case err != nil:
		return release, false, errors.Join(fmt.Errorf("lock %s: %w", file.Name(), err), file.Close())
	}
	return file.Close, false, nil
}

// Hold takes a shared lock that stays in the program which replaces this process.
func Hold(snapshot string) (err error) {
	file, err := Share(snapshot)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	return KeepOpen(file)
}

// KeepOpen copies the descriptor of a locked file, so that the lock stays in the program which replaces this process.
func KeepOpen(file *os.File) error {
	// The copy has no close-on-exec mark.
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, file.Fd(), syscall.F_DUPFD, heldFrom); errno != 0 {
		return fmt.Errorf("keep the lock of %s: %w", file.Name(), errno)
	}
	return nil
}
