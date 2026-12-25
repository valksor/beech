package main

import (
	"fmt"
	"io"
	"runtime"

	"github.com/valksor/beech/internal/buildinfo"
)

func runVersion(out io.Writer, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("unexpected argument %q\n%s", args[0], usage)
	}
	line(out, "beech %s, commit %s, %s/%s", buildinfo.Version, buildinfo.Commit(), runtime.GOOS, runtime.GOARCH)
	return nil
}
