package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"time"
)

// Pinned is a source as an export names it.
type Pinned struct {
	Name, Address, Ref, Digest string
	Chosen                     []string
	// Commits have one of the source itself, and one of each other repository that a package was read from.
	Commits []Commit
}

// CheckSource refuses an address and a ref that no fetch takes. It does not look for a local folder.
func CheckSource(address, ref string) error {
	if strings.HasPrefix(address, "/") {
		// checkAddress looks for the folder, which a person can still name.
		address = "/"
	}
	return errors.Join(checkAddress(address), checkRef(ref))
}

// PreparePinned fetches a source at exactly the commits of an export, and refuses another result. before is the source
// of that name here, or nil.
func (s Store) PreparePinned(ctx context.Context, pin Pinned, before *Source) (_ *Candidate, err error) {
	others := &remotes{selection: selection{chosen: pin.Chosen}, pins: map[string]string{},
		pinnedBundles: map[bundleKey]string{}}
	for _, commit := range pin.Commits {
		if commit.Bundle {
			others.pinnedBundles[bundleKey{commit.Package, commit.Source}] = commit.Commit
			continue
		}
		others.pins[commit.Package] = commit.Commit
		// Without a choice and with too many repositories, these are the ones that are read.
		if commit.Package != "" {
			others.selection.read = append(others.selection.read, commit.Package)
		}
	}
	candidate, err := s.fetchCandidate(ctx, pin.Address, pin.Ref, others,
		func(string) (string, error) { return pin.Name, nil })
	if err != nil {
		return nil, err
	}
	candidate.Before = before
	if err := checkPinned(pin, candidate); err != nil {
		return nil, errors.Join(err, candidate.Close())
	}
	return candidate, nil
}

func checkPinned(pin Pinned, candidate *Candidate) error {
	built := candidate.Snapshot
	if found := built.Marketplace.Name; found != pin.Name {
		return fmt.Errorf("the source names the marketplace %q and not %q", found, pin.Name)
	}
	for _, name := range slices.Sorted(maps.Keys(candidate.others.failed)) {
		if pin.pinned(name) {
			return fmt.Errorf("the package %q cannot be read at its commit: %w", name, candidate.others.failed[name])
		}
	}
	for key, why := range candidate.others.failedBundles {
		if candidate.others.pinnedBundles[key] != "" {
			return fmt.Errorf("the MCP bundle %s of the package %q cannot be read as in the file: %w", key.name, key.pkg, why)
		}
	}
	key := func(c Commit) string { return c.Package + " " + c.Commit }
	var want, got []string
	for _, commit := range pin.Commits {
		want = append(want, key(commit))
	}
	for _, commit := range built.Commits {
		got = append(got, key(commit))
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(want, got) {
		return errors.New("the source does not give the commits of the file")
	}
	if built.Digest != pin.Digest {
		return errors.New("the content has another digest than the file says")
	}
	return nil
}

func (p Pinned) pinned(name string) bool {
	return slices.ContainsFunc(p.Commits, func(c Commit) bool { return c.Package == name && !c.Bundle })
}

// source gets the commit of the source itself.
func (r *remotes) source(ctx context.Context, dir, address, ref string) (string, error) {
	if r.pins == nil {
		return fetch(ctx, dir, address, ref, true)
	}
	if ref == "" {
		ref = "HEAD"
	}
	return fetchCommit(ctx, dir, address, ref, r.pins[""])
}

// Import is one change of many sources.
type Import struct {
	// Seen are the sources as a person saw them.
	Seen map[string]Source
	// Candidates are activated, and Follow says for a source whether it is followed then.
	Candidates []*Candidate
	Follow     map[string]bool
	// Servers are servers that a person adds, whose names are reserved.
	Servers []string
	// Before rechecks caller-owned state under the store lock, before publishing any source.
	Before func() error
	// Then is the last step, under the same lock. When it fails, state.json is as before.
	Then func() error
	// Setup verifies the pending state and returns the configuration to commit with it.
	Setup       func(map[string]Source, map[string]ServerName) ([]byte, error)
	SetupBefore []byte
}

// Import applies all of the change or nothing of it.
func (s Store) Import(ctx context.Context, change Import) (err error) {
	if len(change.Candidates) != 0 {
		started := time.Now()
		defer func() { s.RecordActivity(SourceActivation, ActivityResult(err), started) }()
	}
	unlock, err := s.Lock(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()

	current, err := s.state()
	if err != nil {
		return err
	}
	same := Source.sameState
	if !maps.EqualFunc(current.Marketplaces, change.Seen, same) {
		return errors.New("the sources changed while you answered: nothing changed. Run the command again")
	}
	if change.Before != nil {
		if err := change.Before(); err != nil {
			return err
		}
	}
	if change.Setup == nil && len(change.Candidates)+len(change.Follow)+len(change.Servers) == 0 {
		return change.Then()
	}
	if err := s.apply(ctx, &current, change); err != nil {
		return err
	}
	if change.Setup != nil {
		settings, err := change.Setup(current.Marketplaces, current.Servers)
		if err != nil {
			return err
		}
		return s.publishSetup(ctx, current, change.SetupBefore, settings)
	}
	return s.finishImport(current, change.Then)
}

func (s Store) finishImport(current state, then func() error) error {
	before, err := os.ReadFile(s.stateFile())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read %s: %w", s.stateFile(), err)
	}
	if err := WriteJSON(s.stateFile(), current); err != nil {
		return err
	}
	if err := then(); err != nil {
		return errors.Join(err, s.putBack(before))
	}
	return nil
}

func (s Store) apply(ctx context.Context, current *state, change Import) error {
	// Before the packages, so that none of their servers takes such a name.
	if len(change.Servers) > 0 {
		s.nameInstalled(current)
	}
	for _, name := range change.Servers {
		if err := errors.Join(CheckOwnName(name), NameTaken(current.Servers, name)); err != nil {
			return err
		}
		current.Servers[name] = ServerName{Server: OwnRef(name)}
	}
	for _, candidate := range change.Candidates {
		if candidate.Before == nil {
			if err := conflict(*current, candidate.Snapshot.Marketplace.Name); err != nil {
				return err
			}
		}
		if err := s.activate(ctx, current, candidate); err != nil {
			return fmt.Errorf("the marketplace %s: %w", candidate.Snapshot.Marketplace.Name, err)
		}
	}
	for name, follow := range change.Follow {
		source, ok := current.Marketplaces[name]
		if !ok {
			return fmt.Errorf("no marketplace has the name %q", name)
		}
		source.Follow, source.Paused = follow, false
		if !follow {
			source.Waiting, source.LastError = nil, ""
		}
		current.Marketplaces[name] = source
	}
	return nil
}

func (s Store) putBack(before []byte) error {
	var err error
	if before != nil {
		err = WriteFile(s.stateFile(), before)
	} else {
		err = os.Remove(s.stateFile())
	}
	if err != nil {
		return fmt.Errorf("put state.json back as it was: %w", err)
	}
	return nil
}
