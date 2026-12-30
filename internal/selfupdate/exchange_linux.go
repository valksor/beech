package selfupdate

import (
	"os"

	"golang.org/x/sys/unix"
)

func exchangeBundles(live string, workspace *os.File) error {
	return unix.Renameat2(unix.AT_FDCWD, live, int(workspace.Fd()), stagedBundle, unix.RENAME_EXCHANGE)
}
