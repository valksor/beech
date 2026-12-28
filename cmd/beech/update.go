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
	if err := settle(ctx, change); err != nil {
		return err
	}
	return renamePackages(ctx, name, true)
}

func rollbackSource(ctx context.Context, name string) error {
	if err := decide(ctx, func(m manage.Manager) (*manage.Change, error) {
		return m.RollbackSource(ctx, name)
	}); err != nil {
		return err
	}
	return renamePackages(ctx, name, true)
}

// renamePackages asks about the packages that have a new name. Stored values have a question of their own. after means
// that another command has succeeded before, so that nothing to do needs no text, and a no is no failure.
func renamePackages(ctx context.Context, name string, after bool) error {
	m, err := openManager()
	if err != nil {
		return err
	}
	change, err := m.RenamePackages(ctx, name)
	if err != nil {
		return err
	}
	if after && (change.Nothing || change.OnlyValues) {
		return nil
	}
	if !change.Nothing {
		if err := requireTerminal(); err != nil {
			return err
		}
	}
	printLines(os.Stdout, change.Lines)
	if change.Nothing {
		return nil
	}
	refused := func(err error) bool { return errors.Is(err, errNotApproved) && ctx.Err() == nil }
	if err := confirm(ctx, change.Question); err != nil {
		if after && refused(err) {
			line(os.Stdout, "The old names stay.")
			return nil
		}
		return err
	}
	var answer manage.Answer
	if change.Offer != "" {
		switch err := confirm(ctx, change.Offer); {
		case err == nil:
			answer.Yes = true
		case refused(err):
			line(os.Stdout, "The stored values stay with the old names.")
		default:
			return err
		}
	}
	return tell(change.Apply(ctx, answer))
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
