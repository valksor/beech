package sandbox

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"syscall"
)

// openFiles is where the system lists the descriptors of this process. A test replaces it.
var openFiles = map[string]string{"darwin": "/dev/fd", "linux": "/proc/self/fd"}[runtime.GOOS]

// closeInherited marks each descriptor above the standard streams as closed at a start, so that a confined program gets
// none of what the caller of Beech had open. What Beech passes on, it passes by name or makes after this.
func closeInherited() (err error) {
	folder, err := os.Open(openFiles)
	if err != nil {
		return fmt.Errorf("list the open files: %w", err)
	}
	defer func() { err = errors.Join(err, folder.Close()) }()
	names, err := folder.Readdirnames(-1)
	if err != nil {
		return fmt.Errorf("list the open files: %w", err)
	}
	for _, name := range names {
		descriptor, err := strconv.Atoi(name)
		if err != nil {
			return fmt.Errorf("list the open files: %q is not a number", name)
		}
		if descriptor <= syscall.Stderr {
			continue
		}
		// A descriptor that was closed since the list needs no mark.
		_, _, failed := syscall.Syscall(syscall.SYS_FCNTL, uintptr(descriptor), syscall.F_SETFD, syscall.FD_CLOEXEC)
		if failed != 0 && failed != syscall.EBADF {
			return fmt.Errorf("close the open file %d for the program: %w", descriptor, failed)
		}
	}
	return nil
}
