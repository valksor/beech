package manage

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/store"
)

// NewSource is what "source add" takes.
type NewSource struct {
	Address string `json:"address"`
	Ref     string `json:"ref"`
	// Name is for a source without a marketplace file.
	Name     string   `json:"name"`
	Packages []string `json:"packages"`
}

// AddSource fetches a marketplace and shows it. ask gives the name of one that has none and got none, and can be nil
// for the proposed one.
func (m Manager) AddSource(ctx context.Context, in NewSource, ask store.Naming) (*Change, error) {
	candidate, err := m.Home.PrepareNamed(ctx, in.Address, in.Ref, in.Packages, func(proposal string) (string, error) {
		if in.Name != "" || ask == nil {
			return cmp.Or(in.Name, proposal), nil
		}
		return ask(proposal)
	})
	if err != nil {
		return nil, err
	}
	market := candidate.Snapshot.Marketplace
	if in.Name != "" && !market.Loose {
		return nil, errors.Join(fmt.Errorf("--name is only for a source without a marketplace file: this one has the "+
			"name %q", market.Name), candidate.Close())
	}
	if err := candidate.Snapshot.CheckNames(in.Packages, nil); err != nil {
		return nil, errors.Join(err, candidate.Close())
	}
	return holding(ctx, candidate.Close, func(ctx context.Context) (*Change, error) {
		return m.added(ctx, candidate, len(in.Packages) == 0)
	})
}

// added is the change that activates a new marketplace. unchosen means that a person named no package.
func (m Manager) added(ctx context.Context, candidate *store.Candidate, unchosen bool) (*Change, error) {
	var lines Lines
	Describe(&lines, candidate.Snapshot)
	// Without a choice, packages are left out only when there are too many repositories.
	tooMany := unchosen && len(candidate.Snapshot.NotChosen()) > 0
	PrintChoosable(&lines, candidate.Snapshot, tooMany)
	name := candidate.Snapshot.Marketplace.Name
	PrintRulesFor(&lines, m.Home, candidate.Snapshot)
	found, err := NewRuntimes(ctx, &lines, m.Home, candidate.Snapshot)
	if err != nil {
		return nil, err
	}
	question := "Type yes to approve and activate this snapshot: "
	if tooMany {
		question = "Type yes to add the marketplace without them: "
	}
	access, err := accessLines(m.Home, addedSnapshot(name), candidate.Snapshot)
	if err != nil {
		return nil, err
	}
	return &Change{
		Preview:     Preview{Access: access, Lines: lines, Question: question},
		historyHome: m.Home.Dir(),
		basis:       []string{candidate.Snapshot.ID, candidate.Snapshot.Digest},
		apply: func(ctx context.Context, _ Answer) (Report, error) {
			var done Report
			if err := m.Home.Activate(ctx, candidate); err != nil {
				return done, err
			}
			line(&done.Lines, "Added the marketplace %s.", name)
			m.cleanup(ctx, &done)
			if err := RecordRuntimes(ctx, m.Home, found); err != nil {
				return done, fmt.Errorf("the marketplace is added, but its runtimes are not recorded: %w", err)
			}
			m.printMissing(&done.After, name)
			return done, nil
		},
	}, nil
}

// SwitchSource fetches an added marketplace with prepare, and shows what changes.
func (m Manager) SwitchSource(
	ctx context.Context, name string, prepare func(context.Context) (*store.Candidate, error),
) (*Change, error) {
	candidate, err := prepare(ctx)
	if err != nil {
		return nil, err
	}
	return holding(ctx, candidate.Close, func(ctx context.Context) (*Change, error) {
		return m.switched(ctx, name, candidate)
	})
}

// UpdateSource is SwitchSource for the newest commit.
func (m Manager) UpdateSource(ctx context.Context, name string) (*Change, error) {
	return m.SwitchSource(ctx, name, func(ctx context.Context) (*store.Candidate, error) {
		return m.Home.PrepareUpdate(ctx, name)
	})
}

func (m Manager) switched(ctx context.Context, name string, candidate *store.Candidate) (*Change, error) {
	source, err := m.Home.Source(name)
	if err != nil {
		return nil, err
	}
	before := *candidate.Before
	basis := []string{sourceBasis(source), candidate.Snapshot.ID, candidate.Snapshot.Digest}
	if candidate.SameChoice() {
		lines := Lines{}
		line(&lines, "The marketplace %s is up to date: commit %s.", name, candidate.Snapshot.Commits[0].Commit)
		PrintScanWarnings(&lines, candidate.Snapshot.ScanWarnings)
		return &Change{Preview: Preview{Lines: lines, Nothing: true}, basis: basis}, nil
	}
	preview, found, err := m.previewSwitch(ctx, name, candidate)
	if err != nil {
		return nil, err
	}
	return &Change{
		Preview:     preview,
		historyHome: m.Home.Dir(),
		basis:       basis,
		apply: func(ctx context.Context, _ Answer) (Report, error) {
			var done Report
			if err := m.Home.Activate(ctx, candidate); err != nil {
				return done, err
			}
			if before.Active == candidate.Snapshot.ID {
				line(&done.Lines, "Updated the marketplace %s. Its commit is the same.", name)
			} else {
				line(&done.Lines, "Updated the marketplace %s. To go back, run: beech source rollback %s", name, name)
			}
			m.cleanup(ctx, &done)
			if err := RecordRuntimes(ctx, m.Home, found); err != nil {
				return done, fmt.Errorf("the marketplace is updated, but its runtimes are not recorded: %w", err)
			}
			m.printMissing(&done.After, name)
			m.printRenames(ctx, &done.After, name)
			return done, nil
		},
	}, nil
}

func (m Manager) previewSwitch(ctx context.Context, name string, candidate *store.Candidate) (
	preview Preview, found map[string]config.Runtime, err error,
) {
	var old store.Snapshot
	if candidate.ReviewAgain != "" {
		line(&preview.Lines, "%s Review all of the new snapshot before applying it.", candidate.ReviewAgain)
		Describe(&preview.Lines, candidate.Snapshot)
	} else {
		old, err = m.Home.Snapshot(name, *candidate.Before)
		if err != nil {
			return preview, nil, err
		}
		if err := PrintDiff(ctx, &preview.Diff, candidate, old); err != nil {
			return preview, nil, err
		}
	}
	found, err = NewRuntimes(ctx, &preview.Lines, m.Home, candidate.Snapshot)
	if err != nil {
		return preview, nil, err
	}
	// The summary is last, so that it is on the screen at the question.
	if err := Summarize(&preview.Lines, m.Home, old, candidate.Snapshot); err != nil {
		return preview, nil, err
	}
	PrintWaiting(&preview.Lines, *candidate.Before)
	preview.Question = "Type yes to approve and activate this snapshot: "
	preview.Access, err = accessLines(m.Home, old, candidate.Snapshot)
	return preview, found, err
}

// RollbackSource goes back to the previous snapshot.
func (m Manager) RollbackSource(ctx context.Context, name string) (*Change, error) {
	return repeatable(ctx, func(ctx context.Context) (*Change, error) {
		source, previous, err := m.Home.Previous(name)
		if err != nil {
			return nil, err
		}
		active, err := m.Home.Snapshot(name, source)
		if err != nil {
			return nil, err
		}
		text, err := m.Home.Diff(ctx, active, previous)
		if err != nil {
			return nil, err
		}
		var diff, lines Lines
		diffLines(&diff, text)
		if err := Summarize(&lines, m.Home, active, previous); err != nil {
			return nil, err
		}
		if source.Follow {
			line(&lines, "")
			line(&lines, "The marketplace is followed. A yes also pauses that, until \"beech source follow %s\".", name)
		}
		access, err := accessLines(m.Home, active, previous)
		if err != nil {
			return nil, err
		}
		return &Change{
			Preview: Preview{
				Access: access, Diff: diff, Lines: lines, Question: "Type yes to go back to the previous snapshot: ",
			},
			historyHome: m.Home.Dir(),
			basis:       []string{sourceBasis(source)},
			apply: func(ctx context.Context, _ Answer) (Report, error) {
				var done Report
				if err := m.Home.Rollback(ctx, name, source); err != nil {
					return done, err
				}
				line(&done.Lines, "Rolled back the marketplace %s.", name)
				m.cleanup(ctx, &done)
				m.printRenames(ctx, &done.After, name)
				return done, nil
			},
		}, nil
	})
}

// FollowSource starts or ends following a marketplace.
func (m Manager) FollowSource(ctx context.Context, name string, follow bool) (*Change, error) {
	return repeatable(ctx, func(context.Context) (*Change, error) {
		source, err := m.Home.Source(name)
		if err != nil {
			return nil, err
		}
		nothing := func(format string) *Change {
			lines := Lines{}
			line(&lines, format, name)
			return &Change{Preview: Preview{Lines: lines, Nothing: true}, basis: []string{sourceBasis(source)}}
		}
		switch {
		case follow && source.Follow && !source.Paused:
			return nothing("The marketplace %s is followed already."), nil
		case !follow && !source.Follow:
			return nothing("The marketplace %s is not followed."), nil
		}
		ref := ""
		if source.Ref != "" {
			ref = ", ref " + source.Ref
		}
		var lines Lines
		line(&lines, "Marketplace %s, source %s%s", name, source.Address, ref)
		question, done := "Type yes to stop following it: ", "No longer following the marketplace %s."
		if follow {
			line(&lines, "A followed marketplace is updated in the background, while \"beech mcp\" runs.")
			line(&lines, "Each person who can push to the source can change code that runs with your permissions, "+
				"without your approval.")
			if source.Paused {
				line(&lines, "It is paused after a rollback. A yes resumes it, and the next check can apply "+
					"the commit that you rolled back from.")
			}
			question, done = "Type yes to follow this marketplace: ", "Following the marketplace %s."
		}
		return &Change{
			Preview: Preview{Lines: lines, Question: question},
			basis:   []string{sourceBasis(source)},
			apply: func(ctx context.Context, _ Answer) (Report, error) {
				var report Report
				if err := m.Home.SetFollow(ctx, name, source, follow); err != nil {
					return report, err
				}
				line(&report.Lines, done, name)
				return report, nil
			},
		}, nil
	})
}

// sourceBasis is the part of a source that only a person or an applied change sets.
func sourceBasis(s store.Source) string {
	return fmt.Sprintf("%q %q %q %q %q %q %t %t %t %q", s.Address, s.Ref, s.Active, s.Previous,
		s.ActiveApproval, s.PreviousApproval, s.Follow, s.Paused, s.Chosen != nil, s.Chosen)
}

// cleanup follows each change of the store. The change has succeeded, so a failure is only a warning.
func (m Manager) cleanup(ctx context.Context, done *Report) {
	if err := errors.Join(m.Home.Cleanup(ctx), Tidy(m.Home)); err != nil {
		done.Warnings = append(done.Warnings, "the cleanup failed: "+err.Error())
	}
}
