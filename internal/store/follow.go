package store

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"
)

const (
	// checkEvery is how long after a check a followed source is due again.
	checkEvery = time.Hour
	// keptChanges is how many changes of a source state.json keeps.
	keptChanges = 20
)

// The kinds of a change of the active snapshot.
const (
	changeAdd      = "add"
	changeUpdate   = "update"
	changeFollow   = "follow"
	changeRollback = "rollback"
)

// Waiting is a commit that a check did not apply, because a person has to approve it.
type Waiting struct {
	Commit  string   `json:"commit"`
	Reasons []string `json:"reasons"`
}

// Change is one change of the active snapshot.
type Change struct {
	Time   time.Time `json:"time"`
	Commit string    `json:"commit"`
	Kind   string    `json:"kind"`
}

func (s *Source) record(kind, commit string) {
	s.Applied = append(slices.Clone(s.Applied), Change{now(), commit, kind})
	s.Applied = s.Applied[max(0, len(s.Applied)-keptChanges):]
}

// choice is the part of a source that only a person or an applied change sets. What a check writes is not in it.
type choice struct {
	address, ref, active, previous string
	follow, paused                 bool
	chosen                         string
}

func (s Source) choice() choice {
	// The text also tells no choice from a choice of nothing.
	chosen := ""
	if s.Chosen != nil {
		chosen = fmt.Sprintf("%q", s.Chosen)
	}
	return choice{s.Address, s.Ref, s.Active, s.Previous, s.Follow, s.Paused, chosen}
}

func (s Source) sameState(other Source) bool {
	return s.choice() == other.choice() && s.ActiveApproval == other.ActiveApproval &&
		s.PreviousApproval == other.PreviousApproval
}

func (s Source) due() bool { return s.Follow && !s.Paused && now().Sub(s.LastCheck) >= checkEvery }

func dueName(current state) string {
	for _, name := range slices.Sorted(maps.Keys(current.Marketplaces)) {
		if current.Marketplaces[name].due() {
			return name
		}
	}
	return ""
}

// ClaimCheck takes one followed source that is due, or gives no name. It records the check before it runs,
// so that only one process does it.
func (s Store) ClaimCheck(ctx context.Context) (name string, claimed Source, err error) {
	// Without the lock first: nothing is written while nothing is due, also in a read-only home.
	current, err := s.state()
	if err != nil || dueName(current) == "" {
		return "", Source{}, err
	}
	unlock, err := s.Lock(ctx)
	if err != nil {
		return "", Source{}, err
	}
	defer func() { err = errors.Join(err, unlock()) }()

	if current, err = s.state(); err != nil {
		return "", Source{}, err
	}
	if name = dueName(current); name == "" {
		return "", Source{}, nil
	}
	claimed = current.Marketplaces[name]
	claimed.LastCheck = now()
	current.Marketplaces[name] = claimed
	if err := WriteJSON(s.stateFile(), current); err != nil {
		return "", Source{}, err
	}
	return name, claimed, nil
}

// PrepareCheck fetches a followed source as a check saw it. Another name is not refused here: a person decides it.
// A repository of an entry is read only when the active snapshot has its address.
func (s Store) PrepareCheck(ctx context.Context, name string, seen Source) (*Candidate, error) {
	old, err := s.Snapshot(name, seen)
	if err != nil {
		return nil, fmt.Errorf("read the active snapshot: %w", err)
	}
	if err := checkSnapshotFiles(seen, old); err != nil && !errors.Is(err, ErrSnapshotApprovalMissing) {
		return nil, fmt.Errorf("verify the active snapshot: %w", err)
	}
	known := map[string]bool{}
	for _, commit := range old.Commits {
		if commit.Package != "" {
			known[commit.Source] = true
		}
	}
	candidate, err := s.fetchCandidate(ctx, seen.Address, seen.Ref,
		&remotes{
			known: known, support: old.Support, selection: selection{chosen: seen.Chosen, read: readBefore(old)},
		}, s.keptName(name, seen))
	if err != nil {
		return nil, err
	}
	if err := s.keeps(name, seen, candidate); err != nil {
		return nil, errors.Join(err, candidate.Close())
	}
	candidate.Before, candidate.followed = &seen, true
	return candidate, nil
}

// change edits one source, if it still has what a person or a check saw.
func (s Store) change(ctx context.Context, name string, seen Source, edit func(*Source) error) (err error) {
	unlock, err := s.Lock(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()

	current, err := s.unchanged(name, seen)
	if err != nil {
		return err
	}
	source := current.Marketplaces[name]
	if err := edit(&source); err != nil {
		return err
	}
	current.Marketplaces[name] = source
	return WriteJSON(s.stateFile(), current)
}

// RecordCheck keeps the result of a check: the failure, or else the commit that waits, if one does.
// A source that changed since the start of the check keeps what it has.
func (s Store) RecordCheck(ctx context.Context, name string, seen Source, waiting *Waiting, failure error) error {
	err := s.change(ctx, name, seen, func(source *Source) error {
		if failure != nil {
			source.LastError = failure.Error()
		} else {
			source.LastError, source.Waiting = "", waiting
		}
		return nil
	})
	if errors.Is(err, errChanged) {
		return nil
	}
	return err
}

// SetFollow starts, resumes or ends following. seen is the source that a person saw.
func (s Store) SetFollow(ctx context.Context, name string, seen Source, follow bool) error {
	return s.change(ctx, name, seen, func(source *Source) error {
		source.Follow, source.Paused = follow, false
		if !follow {
			// No check runs any more, so these would stay for ever.
			source.Waiting, source.LastError = nil, ""
		}
		return nil
	})
}
