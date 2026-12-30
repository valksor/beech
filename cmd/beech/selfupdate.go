package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/valksor/beech/internal/codemode"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/selfupdate"
)

const updateHelp = `usage: beech update [--prerelease]
Install the latest stable Beech archive from GitHub Releases.
Use --prerelease to include prereleases, which may lack Apple notarization on macOS.`

func runUpdate(ctx context.Context, out io.Writer, args []string) error {
	prerelease := false
	for _, arg := range args {
		switch arg {
		case "--prerelease":
			prerelease = true
		case "--help", "-h":
			_, err := fmt.Fprintln(out, updateHelp)
			return err
		default:
			return usageError{fmt.Errorf("unexpected argument %q\n%s", arg, updateHelp)}
		}
	}
	result, err := selfupdate.Update(ctx, prerelease)
	if err != nil {
		return err
	}
	if result.Updated {
		line(out, "Updated Beech from %s to %s.", result.Installed, result.Latest)
	} else {
		line(out, "Beech %s is installed. No update to %s is needed.", result.Installed, result.Latest)
	}
	if result.Warning != nil {
		line(os.Stderr, "beech: warning: %s", result.Warning)
	}
	return nil
}

func runWithBundle(ctx context.Context, args []string) (err error) {
	if len(args) == 0 {
		return run(ctx, args)
	}
	switch args[0] {
	case "update", "version", hooks.WorkerCommand, codemode.WorkerCommand:
		return run(ctx, args)
	}
	lock, err := selfupdate.Hold()
	if err != nil {
		return err
	}
	if lock != nil {
		defer func() { err = errors.Join(err, lock.Close()) }()
		ctx = selfupdate.WithLock(ctx, lock)
	}
	return run(ctx, args)
}
