package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/valksor/beech/internal/manage"
	"github.com/valksor/beech/internal/store"
)

func updateSource(ctx context.Context, name string) error {
	return switchSource(ctx, name, func(ctx context.Context, home store.Store) (*store.Candidate, error) {
		return home.PrepareUpdate(ctx, name)
	})
}

func switchSource(
	ctx context.Context, name string, prepare func(context.Context, store.Store) (*store.Candidate, error),
) (err error) {
	if err := requireTerminal(); err != nil {
		return err
	}
	m, err := openManager()
	if err != nil {
		return err
	}
	source, err := m.Home.Source(name)
	if err != nil {
		return err
	}
	change, err := m.SwitchSource(reading(ctx), name, func(ctx context.Context) (*store.Candidate, error) {
		candidate, err := prepare(ctx, m.Home)
		if err != nil {
			// A new name is a reason that a check can find, and this command cannot show the commit of it.
			var waiting manage.Lines
			manage.PrintWaiting(&waiting, source)
			printLines(os.Stdout, waiting)
		}
		return candidate, err
	})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, change.Close()) }()
	return settle(ctx, change)
}

func rollbackSource(ctx context.Context, name string) error {
	return decide(ctx, func(m manage.Manager) (*manage.Change, error) { return m.RollbackSource(ctx, name) })
}

func followSource(ctx context.Context, name string, follow bool) error {
	return decide(ctx, func(m manage.Manager) (*manage.Change, error) { return m.FollowSource(ctx, name, follow) })
}

// cleanup follows each change of the store. The change has succeeded, so a failure is only a warning.
func cleanup(ctx context.Context, home store.Store) {
	if err := errors.Join(home.Cleanup(ctx), manage.Tidy(home)); err != nil {
		// reason: a warning that cannot be printed changes nothing
		_, _ = fmt.Fprintln(os.Stderr, escapeLines("beech: warning: the cleanup failed: "+err.Error()))
	}
}
