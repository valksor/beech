package sandbox

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// inherited opens a path as a caller of Beech would, without the mark that Go sets. The number has one digit, which
// each shell can name.
func inherited(t *testing.T, path string, flags int) int {
	t.Helper()
	opened, err := syscall.Open(path, flags, 0)
	if err != nil {
		t.Fatal(err)
	}
	copied, _, failed := syscall.Syscall(syscall.SYS_FCNTL, uintptr(opened), syscall.F_DUPFD, 7)
	if err := syscall.Close(opened); err != nil || failed != 0 || copied > 9 {
		t.Fatalf("copy the descriptor: %d %v %v", copied, failed, err)
	}
	return int(copied)
}

func closed(t *testing.T, descriptor int) {
	t.Helper()
	if err := syscall.Close(descriptor); err != nil {
		t.Error(err)
	}
}

func TestWhatTheCallerHasOpenIsClosed(t *testing.T) {
	w := newWorld(t)
	key := filepath.Join(w.home, ".ssh", "key")
	attempts := map[string]struct {
		path   string
		flags  int
		script string
	}{
		"read an open file":  {key, syscall.O_RDONLY, "cat <&%d >/dev/null"},
		"write an open file": {key, syscall.O_RDWR, "echo more >&%d"},
		"use an open folder": {w.home, syscall.O_RDONLY, "true <&%d"},
	}
	if runtime.GOOS == "linux" {
		attempts["read below an open folder"] = struct {
			path   string
			flags  int
			script string
		}{w.home, syscall.O_RDONLY, "cat /proc/self/fd/%d/.ssh/key >/dev/null"}
	}
	for name, attempt := range attempts {
		// The run without the sandbox is first, because a confined start marks the descriptor for good.
		for _, confined := range []bool{false, true} {
			descriptor := inherited(t, attempt.path, attempt.flags)
			output, err := w.run(confined, gets(fmt.Sprintf(attempt.script, descriptor)))
			closed(t, descriptor)
			if strings.Contains(output, reached) == confined || confined && sandboxSaid(output) {
				t.Errorf("%s, confined %v: %v: %s", name, confined, err, output)
			}
		}
	}
}

func TestAWorkerGetsNothingThatIsOpen(t *testing.T) {
	w := newWorld(t)
	descriptor := inherited(t, w.home, syscall.O_RDONLY)
	defer closed(t, descriptor)
	if _, err := Alone("/usr/bin/true"); err != nil {
		t.Fatal(err)
	}
	flags, _, failed := syscall.Syscall(syscall.SYS_FCNTL, uintptr(descriptor), syscall.F_GETFD, 0)
	if failed != 0 || flags&syscall.FD_CLOEXEC == 0 {
		t.Errorf("the flags are %d: %v", flags, failed)
	}
}

func TestNoProgramStartsWhenTheOpenFilesCannotBeListed(t *testing.T) {
	w := newWorld(t)
	old := openFiles
	t.Cleanup(func() { openFiles = old })
	openFiles = filepath.Join(w.home, "none")
	command := Command{Path: "/bin/sh", Args: []string{"sh", "-c", "true"}, Env: w.env}
	if _, err := Wrap(command, w.limits); err == nil || !strings.Contains(err.Error(), "list the open files") {
		t.Errorf("a program: %v", err)
	}
	if _, err := Alone("/usr/bin/true"); err == nil || !strings.Contains(err.Error(), "list the open files") {
		t.Errorf("a worker: %v", err)
	}
}
