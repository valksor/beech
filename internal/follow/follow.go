// Package follow checks the followed marketplaces and applies each change that needs no person.
package follow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/launch"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
)

// limit is how long one check can take. A test shortens this.
var limit = 5 * time.Minute

// Check fetches each followed source that is due, and applies what needs no person. directory is the project of the
// client, or nothing. The failure of a source goes into state.json, and the error is what could not be recorded.
func Check(ctx context.Context, home store.Store, directory string) error {
	var failed []error
	for ctx.Err() == nil {
		name, source, err := home.ClaimCheck(ctx)
		if err != nil {
			return errors.Join(append(failed, fmt.Errorf("find a source to check: %w", err))...)
		}
		if name == "" {
			break
		}
		if err := checkSource(ctx, home, directory, name, source); err != nil {
			failed = append(failed, fmt.Errorf("record the check of %q: %w", name, err))
		}
	}
	return errors.Join(failed...)
}

func checkSource(ctx context.Context, home store.Store, directory, name string, source store.Source) error {
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	waiting, err := apply(limited, home, directory, name, source)
	// The end of the server is no failure of the source.
	if ctx.Err() != nil {
		return nil
	}
	// After an applied change the source is another one, and this records nothing.
	return home.RecordCheck(ctx, name, source, waiting, err)
}

// apply switches to the new commit of a source, or says what waits for a person.
func apply(
	ctx context.Context, home store.Store, directory, name string, source store.Source,
) (_ *store.Waiting, err error) {
	ctx, err = unattended(ctx, directory)
	if err != nil {
		return nil, err
	}
	candidate, err := home.PrepareCheck(ctx, name, source)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, candidate.Close()) }()

	if candidate.Snapshot.ID == source.Active {
		return nil, nil
	}
	old, err := home.Snapshot(name, source)
	if err != nil {
		return nil, fmt.Errorf("read the active snapshot: %w", err)
	}
	// Not the last valid copy: it can lack the newest rule.
	settings, _, unread := config.Read(home.Dir())
	reasons := slices.Concat(Reasons(old, candidate.Snapshot, settings, unread),
		choiceReasons(old, candidate.Snapshot, source.Chosen), supportReasons(old, candidate.Snapshot))
	if len(reasons) > 0 {
		return &store.Waiting{Commit: newCommit(old, candidate.Snapshot), Reasons: reasons}, nil
	}
	if err := home.Activate(ctx, candidate); err != nil {
		return nil, fmt.Errorf("activate the new snapshot: %w", err)
	}
	// reason: the update has succeeded, and the next change cleans up again
	_ = home.Cleanup(ctx)
	return nil, nil
}

// newCommit is the first commit that the active snapshot does not have. It can be of the repository of an entry.
func newCommit(old, next store.Snapshot) string {
	for _, commit := range next.Commits {
		if !slices.Contains(old.Commits, commit) {
			return commit.Commit
		}
	}
	return next.Commits[0].Commit
}

// unattended looks for Git and its helpers only where a sandboxed agent cannot write, because the check runs
// outside each sandbox and nobody asked for it.
func unattended(ctx context.Context, directory string) (context.Context, error) {
	var main string
	if directory != "" {
		location, err := scope.Locate(directory)
		if err == nil { // reason: a folder that is gone holds no program
			directory, main = location.Dir, location.MainDir
		}
	}
	path := launch.UnattendedPath(os.Environ(), directory, main)
	git, err := launch.Find("git", path)
	if err != nil {
		return nil, err
	}
	return store.Unattended(ctx, git, path), nil
}
