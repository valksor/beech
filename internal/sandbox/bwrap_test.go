package sandbox

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

// Without a bwrap that only root could have put there, and that makes a namespace, nothing starts.
func TestMissingBwrap(t *testing.T) {
	beech := testrepo.Isolate(t)
	folder := testrepo.Dir(t)
	folders, owner, real := bwrapFolders, bwrapOwner, system
	t.Cleanup(func() { bwrapFolders, bwrapOwner, system = folders, owner, real })
	bwrapFolders, bwrapOwner, system = []string{folder}, uint32(os.Getuid()), "linux"
	limits := Limits{
		Home: beech, State: filepath.Join(beech, "sandbox", "seeds"), Root: folder,
		Data: filepath.Join(beech, "data", "seeds"), Project: testrepo.Dir(t),
	}
	command := Command{Path: "/bin/sh", Args: []string{"sh", "-c", "true"}}
	refused := func(name, want string) {
		t.Helper()
		if err := Available(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
		if started, err := Wrap(command, limits); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v %v", name, started, err)
		}
	}
	bwrap := func(script string) {
		t.Helper()
		testrepo.Write(t, folder, map[string]string{"bwrap": "#!/bin/sh\n" + script})
		if err := os.Chmod(filepath.Join(folder, "bwrap"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	refused("no bwrap", "is missing: install bwrap")
	bwrap("echo 'bwrap: No permissions to create new namespace' >&2\nexit 1\n")
	refused("no namespace", "cannot make a namespace on this computer: exit status 1: bwrap: No permissions")
	bwrap("exit 0\n")
	bwrapOwner++
	refused("a folder that another one writes", "is missing")
	bwrapOwner--
	if err := Available(); err != nil {
		t.Errorf("a bwrap that works: %v", err)
	}
	if runtime.GOOS == "linux" && folders[0] != "/usr/bin" {
		t.Errorf("%q", folders)
	}
}
