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

// Hold takes a shared lock that stays in the program which replaces this process, so a cleanup sees the use.
func Hold(snapshot string) (err error) {
	file, err := os.Open(filepath.Join(snapshot, snapshotFile))
	if err != nil {
		return fmt.Errorf("open the snapshot: %w", err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("lock %s: %w", file.Name(), err)
	}
	// The copy of the descriptor keeps the lock, and it has no close-on-exec mark.
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, file.Fd(), syscall.F_DUPFD, heldFrom); errno != 0 {
		return fmt.Errorf("keep the lock of %s: %w", file.Name(), errno)
	}
	return nil
}
