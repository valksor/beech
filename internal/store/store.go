// Package store keeps the approved snapshots of marketplaces in the Beech home folder.
package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/sourcecheck"
)

// HomeEnv names the environment value that replaces the location of the home folder.
const HomeEnv = "BEECH_HOME"

const (
	tempMark     = ".tmp-"
	stateVersion = 1
)

var idForm = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Source is one added marketplace.
type Source struct {
	Address string `json:"source"`
	Ref     string `json:"ref,omitempty"`
	Active  string `json:"active"` // snapshot ID
	// Previous is the snapshot that was active before, for a rollback.
	Previous         string           `json:"previous,omitempty"`
	ActiveApproval   snapshotApproval `json:"active_approval,omitzero"`
	PreviousApproval snapshotApproval `json:"previous_approval,omitzero"`
	// Chosen are the packages of other repositories that are read. It is nil without a choice.
	Chosen []string `json:"chosen,omitzero"`
	// Follow means that a check applies new commits, and Paused that a rollback stopped it for now.
	Follow    bool      `json:"follow,omitzero"`
	Paused    bool      `json:"paused,omitzero"`
	LastCheck time.Time `json:"last_check,omitzero"`
	LastError string    `json:"last_error,omitempty"`
	Waiting   *Waiting  `json:"waiting,omitzero"`
	// Applied are the last changes of the active snapshot.
	Applied []Change `json:"applied,omitzero"`
}

type state struct {
	Version      int               `json:"version"`
	Marketplaces map[string]Source `json:"marketplaces"`
	// Servers keeps the public names, also those of removed servers, so that no other server gets one.
	Servers map[string]ServerName `json:"servers,omitempty"`
}

// Store is the Beech home folder. Reading takes no lock and writes nothing.
type Store struct{ dir string }

// Open finds the home folder, BEECH_HOME or ~/.beech. It makes nothing.
func Open() (Store, error) {
	if dir, ok := os.LookupEnv(HomeEnv); ok {
		// A relative or empty value would put the store into a project.
		if !filepath.IsAbs(dir) {
			return Store{}, fmt.Errorf("%s must be an absolute path, not %q", HomeEnv, dir)
		}
		return Store{dir}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Store{}, fmt.Errorf("find the home folder: %w", err)
	}
	return Store{filepath.Join(home, ".beech")}, nil
}

// Dir is the home folder. It exists only after a change.
func (s Store) Dir() string { return s.dir }

// Sources returns the added marketplaces by name.
func (s Store) Sources() (map[string]Source, error) {
	current, err := s.state()
	return current.Marketplaces, err
}

// Installed returns the marketplaces and the kept names of one read of state.json.
func (s Store) Installed() (map[string]Source, map[string]ServerName, error) {
	current, err := s.state()
	names := maps.Clone(current.Servers)
	if names == nil {
		names = map[string]ServerName{}
	}
	return current.Marketplaces, names, err
}

// Source returns one added marketplace.
func (s Store) Source(name string) (Source, error) {
	current, err := s.state()
	if err != nil {
		return Source{}, err
	}
	source, ok := current.Marketplaces[name]
	if !ok {
		return Source{}, fmt.Errorf("no marketplace has the name %q: \"beech source list\" shows the names", name)
	}
	return source, nil
}

// Load returns the active snapshot of a marketplace.
func (s Store) Load(name string) (Snapshot, error) {
	source, err := s.Source(name)
	if err != nil {
		return Snapshot{}, err
	}
	return s.Snapshot(name, source)
}

// Snapshot returns the active snapshot of a source that Sources returned, without a second read of state.json.
func (s Store) Snapshot(name string, source Source) (Snapshot, error) {
	dir := filepath.Join(s.marketDir(name), source.SnapshotFolder())
	file := filepath.Join(dir, snapshotFile)
	data, err := os.ReadFile(file)
	if err != nil {
		return Snapshot{}, fmt.Errorf("read %s: %w", file, err)
	}
	if wanted := source.ActiveApproval.Header; wanted != "" && headerDigest(data) != wanted {
		return Snapshot{}, fmt.Errorf("the header of snapshot %s differs from the approved header", source.Active)
	}
	// Another format can have other keys and types, so only these values are read from it.
	var old header
	if err := json.Unmarshal(data, &old); err != nil {
		return Snapshot{}, fmt.Errorf("%s: %w", file, err)
	}
	var stored Snapshot
	// From format 6, there are only more optional fields.
	if old.Format <= snapshotFormat && old.Format >= 6 {
		if err := DecodeJSON(file, data, &stored); err != nil {
			return Snapshot{}, err
		}
		if err := compactDeclarations(stored.Marketplace); err != nil {
			return Snapshot{}, err
		}
	} else if stored, err = reparse(dir, name, old); err != nil {
		return Snapshot{}, fmt.Errorf("read the stored tree of %q again: %w", name, err)
	}
	stored.Dir = dir
	stored.Marketplace.Approve(stored.Support)
	return stored, nil
}

// compactDeclarations removes the indentation of the file, so that a loaded snapshot equals a built one.
func compactDeclarations(market pkgformat.Marketplace) error {
	lists := [][]pkgformat.Component{market.Unsupported}
	for _, pkg := range market.Packages {
		lists = append(lists, pkg.Components)
	}
	for _, components := range lists {
		for i := range components {
			if components[i].Declaration == nil {
				continue
			}
			if err := components[i].Declaration.Compact(); err != nil {
				return fmt.Errorf("read the declaration of %q: %w", components[i].Name, err)
			}
		}
	}
	return nil
}

func (s Store) stateFile() string { return filepath.Join(s.dir, "state.json") }

// state reads state.json. A broken file is an error: a default would drop sources at the next write.
func (s Store) state() (state, error) {
	data, err := os.ReadFile(s.stateFile())
	return s.decodeState(data, err)
}

func (s Store) decodeState(data []byte, readErr error) (state, error) {
	current := state{Version: stateVersion, Marketplaces: map[string]Source{}}
	file := s.stateFile()
	var read state
	if errors.Is(readErr, fs.ErrNotExist) {
		return current, nil
	}
	if readErr != nil {
		return current, fmt.Errorf("read %s: %w", file, readErr)
	}
	if err := DecodeJSON(file, data, &read); err != nil {
		return current, err
	}
	if read.Version != stateVersion {
		return current, fmt.Errorf("%s: \"version\" is %d, and this Beech reads %d", file, read.Version, stateVersion)
	}
	seen := map[string]bool{}
	for name, source := range read.Marketplaces {
		key := "marketplaces." + name
		switch {
		case !pkgformat.ValidName(name) || seen[strings.ToLower(name)]:
			return current, fmt.Errorf("%s: %q: not a valid or unique marketplace name", file, key)
		case source.Address == "":
			return current, fmt.Errorf("%s: %q: empty", file, key+".source")
		case !idForm.MatchString(source.Active):
			return current, fmt.Errorf("%s: %q: not a snapshot ID", file, key+".active")
		case source.Previous != "" && !idForm.MatchString(source.Previous):
			return current, fmt.Errorf("%s: %q: not a snapshot ID", file, key+".previous")
		case !source.ActiveApproval.valid(source.Active) || !source.PreviousApproval.valid(source.Previous):
			return current, fmt.Errorf("%s: %q: invalid approval record", file, key)
		case slices.ContainsFunc(source.Chosen, func(pkg string) bool { return !pkgformat.ValidName(pkg) }):
			return current, fmt.Errorf("%s: %q: not a package name", file, key+".chosen")
		}
		seen[strings.ToLower(name)] = true
		current.Marketplaces[name] = source
	}
	if err := checkNames(read.Servers); err != nil {
		return current, fmt.Errorf("%s: %w", file, err)
	}
	current.Servers = read.Servers
	return current, nil
}

// conflict ignores letter case, because Claude Code names a plugin "plugin@marketplace".
func conflict(current state, name string) error {
	for other, source := range current.Marketplaces {
		if strings.EqualFold(other, name) {
			return fmt.Errorf("the marketplace %q is already added from %q", other, source.Address)
		}
	}
	return nil
}

// Candidate is a fetched snapshot that waits for a person's answer. It is outside the store.
type Candidate struct {
	Snapshot Snapshot
	// Before is the source as it was at the fetch, or nil for a new one.
	Before *Source
	temp   string
	others *remotes
	// followed means that a check fetched it.
	followed bool
	// more means that the approval can turn on something in the same commit.
	more bool
	// ReviewAgain explains why the active snapshot cannot be used as evidence in a diff.
	ReviewAgain string
}

func (c *Candidate) repo() string { return filepath.Join(c.temp, "repo") }

// Chosen is the choice that the source gets, or nil without one.
func (c *Candidate) Chosen() []string { return c.others.chosen }

// SameChoice reports that an approval changes neither the snapshot, nor what of it can run, nor the choice.
func (c *Candidate) SameChoice() bool {
	return c.Before != nil && c.ReviewAgain == "" && !c.more && c.Snapshot.ID == c.Before.Active &&
		(Source{Chosen: c.Chosen()}).choice() == (Source{Chosen: c.Before.Chosen}).choice()
}

// Close removes the temporary files.
func (c *Candidate) Close() error { return removeAll(c.temp) }

// Prepare fetches a new marketplace and builds its snapshot in a temporary folder.
func (s Store) Prepare(ctx context.Context, address, ref string) (*Candidate, error) {
	return s.PrepareNamed(ctx, address, ref, nil, func(string) (string, error) {
		return "", errors.New("the source has no marketplace file and no package manifest, so it needs a name: " +
			"add it with --name")
	})
}

// PrepareNamed is Prepare for a source that can be without a marketplace file, and then needs a name.
// chosen are the packages of other repositories to read, or nil without a choice.
func (s Store) PrepareNamed(
	ctx context.Context, address, ref string, chosen []string, naming Naming,
) (*Candidate, error) {
	current, err := s.state()
	if err != nil {
		return nil, err
	}
	candidate, err := s.fetchCandidate(ctx, address, ref,
		&remotes{added: true, selection: selection{chosen: chosen}}, naming)
	if err != nil {
		return nil, err
	}
	if err := conflict(current, candidate.Snapshot.Marketplace.Name); err != nil {
		return nil, errors.Join(err, candidate.Close())
	}
	return candidate, nil
}

// PrepareUpdate fetches the address and ref of an added marketplace again.
func (s Store) PrepareUpdate(ctx context.Context, name string) (*Candidate, error) {
	return s.prepareSource(ctx, name, selection{}, true)
}

// prepareSource fetches an added marketplace again, with the choice that change makes of its own one.
func (s Store) prepareSource(ctx context.Context, name string, change selection, repair bool) (*Candidate, error) {
	source, err := s.Source(name)
	if err != nil {
		return nil, err
	}
	old, err := s.Snapshot(name, source)
	if err != nil && !repair {
		return nil, fmt.Errorf("read the active snapshot: %w", err)
	}
	naming := s.keptName(name, source)
	reviewAgain := recoveryReason(source, old, err)
	if err != nil {
		naming = func(string) (string, error) { return name, nil }
	}
	change.chosen, change.read = source.Chosen, readBefore(old)
	for _, pkg := range change.remove {
		if slices.ContainsFunc(old.Marketplace.Packages, func(p pkgformat.Package) bool {
			return p.Name == pkg && p.Origin == nil
		}) {
			return nil, fmt.Errorf("%q is in the marketplace's own repository, so it is always there", pkg)
		}
	}
	candidate, err := s.fetchCandidate(ctx, source.Address, source.Ref, &remotes{selection: change}, naming)
	if err != nil {
		return nil, err
	}
	if found := candidate.Snapshot.Marketplace.Name; found != name {
		err := fmt.Errorf("the new commit names the marketplace %q and not %q: nothing changed", found, name)
		return nil, errors.Join(err, candidate.Close())
	}
	named := slices.Concat(change.add, change.remove)
	if err := candidate.Snapshot.CheckNames(named, source.Chosen); err != nil {
		return nil, errors.Join(err, candidate.Close())
	}
	if err := s.keeps(name, source, candidate); err != nil {
		return nil, errors.Join(err, candidate.Close())
	}
	candidate.Before, candidate.more = &source, len(old.Waits()) > 0 || old.Digest != candidate.Snapshot.Digest
	candidate.ReviewAgain = reviewAgain
	return candidate, nil
}

func recoveryReason(source Source, old Snapshot, readErr error) string {
	if readErr != nil {
		return "Beech cannot read or verify the active snapshot header."
	}
	switch err := checkSnapshotFiles(source, old); {
	case errors.Is(err, ErrSnapshotApprovalMissing):
		return "The active snapshot has no separate approval record."
	case err != nil:
		return "Beech cannot verify the installed files of the active snapshot."
	default:
		return ""
	}
}

// keeps refuses a new snapshot that loses a package only because its repository gave nothing.
func (s Store) keeps(name string, seen Source, candidate *Candidate) error {
	failed := candidate.others.failed
	if len(failed)+len(candidate.others.failedBundles) == 0 {
		return nil
	}
	old, err := s.Snapshot(name, seen)
	if err != nil {
		return fmt.Errorf("read the active snapshot: %w", err)
	}
	for _, pkg := range old.Marketplace.Packages {
		if why := failed[pkg.Name]; why != nil && pkg.Unavailable == "" {
			return fmt.Errorf("the repository of the package %q cannot be read, so nothing changed: "+
				"run the command again later: %w", pkg.Name, why)
		}
	}
	for _, commit := range old.Commits {
		why := candidate.others.failedBundles[bundleKey{commit.Package, commit.Source}]
		if commit.Bundle && why != nil {
			return fmt.Errorf("the MCP bundle %s of the package %q cannot be read, so nothing changed: "+
				"run the command again later: %w", commit.Source, commit.Package, why)
		}
	}
	return nil
}

// fetchFolder makes the folder of one candidate in the home folder, because a sandboxed agent can write the temporary
// one and plant settings for Git there. Before the first change there is no home folder, and a "no" must make none.
func (s Store) fetchFolder() (string, error) {
	parent := ""
	if _, err := os.Stat(s.dir); err == nil {
		parent = s.fetches()
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return "", fmt.Errorf("make %s: %w", parent, err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("find %s: %w", s.dir, err)
	}
	temp, err := os.MkdirTemp(parent, "beech-")
	if err != nil {
		return "", fmt.Errorf("make a temporary folder: %w", err)
	}
	return temp, nil
}

func (s Store) fetches() string { return filepath.Join(s.dir, "fetch") }

var errSourceScan = errors.New("scan the staged source")

func (s Store) fetchCandidate(
	ctx context.Context, address, ref string, others *remotes, naming Naming,
) (_ *Candidate, err error) {
	if err := errors.Join(checkAddress(address), checkRef(ref)); err != nil {
		return nil, err
	}
	temp, err := s.fetchFolder()
	if err != nil {
		return nil, err
	}
	others.dir, others.clones = temp, map[repository]clone{}
	candidate := &Candidate{temp: temp, others: others}
	defer func() {
		if err != nil {
			err = errors.Join(err, candidate.Close())
		}
	}()
	commit, err := others.source(ctx, candidate.repo(), address, ref)
	if err != nil {
		return nil, err
	}
	dest := filepath.Join(temp, "snapshot")
	if err := os.Mkdir(dest, 0o700); err != nil {
		return nil, fmt.Errorf("make a temporary folder: %w", err)
	}
	candidate.Snapshot, err = build(ctx, dest, candidate.repo(), Commit{Source: address, Commit: commit}, ref,
		candidate.others, func() (string, error) { return naming(proposedName(address)) })
	if err != nil {
		return nil, err
	}
	if sourcecheck.Scan == nil {
		return nil, fmt.Errorf("%w: the source scanner is not configured", errSourceScan)
	}
	candidate.Snapshot.ScanWarnings, err = sourcecheck.Scan(ctx, dest)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errSourceScan, err)
	}
	checked, err := digest(dest)
	if err != nil {
		return nil, err
	}
	if checked != candidate.Snapshot.Digest {
		return nil, errors.New("the staged source changed during the scan")
	}
	if err := candidate.Snapshot.save(); err != nil {
		return nil, err
	}
	return candidate, nil
}

var errChanged = errors.New("the source changed while you answered: nothing changed. Run the command again")

// unchanged returns the state, if it still has the source as a person saw it.
func (s Store) unchanged(name string, seen Source) (state, error) {
	current, err := s.state()
	if err == nil && !current.Marketplaces[name].sameState(seen) {
		err = errChanged
	}
	return current, err
}

// Activate puts an approved candidate into the store and makes it the active snapshot.
func (s Store) Activate(ctx context.Context, candidate *Candidate) (err error) {
	started := time.Now()
	defer func() { s.RecordActivity(SourceActivation, ActivityResult(err), started) }()
	unlock, err := s.Lock(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()

	current, err := s.expected(candidate.Snapshot.Marketplace.Name, candidate.Before)
	if err != nil {
		return err
	}
	if err := s.activate(ctx, &current, candidate); err != nil {
		return err
	}
	return WriteJSON(s.stateFile(), current)
}

// activate builds the snapshot of an approved candidate in the store and names it in current, which the caller writes.
func (s Store) activate(ctx context.Context, current *state, candidate *Candidate) error {
	approved, before := candidate.Snapshot, candidate.Before
	name := approved.Marketplace.Name
	dir := s.marketDir(name)
	if before == nil {
		// A removed source or a crash can have left snapshots. A program can still hold one.
		if err := clearSnapshots(dir); err != nil {
			return err
		}
	}
	// The state of now, which can have a newer check than the one that was seen.
	next := current.Marketplaces[name]
	if err := s.sameApproval(name, next, candidate); err != nil {
		return err
	}
	approval, err := rebuild(ctx, candidate, dir, next)
	if err != nil {
		return err
	}
	next.Address, next.Ref, next.Active = approved.Source, approved.Ref, approved.ID
	next.ActiveApproval = approval
	next.Chosen = candidate.Chosen()
	next.Waiting, next.LastError = nil, ""
	if err := next.remember(dir, candidate); err != nil {
		return err
	}
	s.keepNames(current, name, approved)
	current.Marketplaces[name] = next
	return nil
}

// remember keeps the generation for rollback and dates the one that leaves source state.
func (s *Source) remember(dir string, candidate *Candidate) error {
	before := candidate.Before
	commit := candidate.Snapshot.Commits[0].Commit
	if before == nil {
		s.record(changeAdd, commit)
		return nil
	}
	kind, dropped := changeUpdate, before.SnapshotFolder()
	switch {
	case before.Address != s.Address:
		// A rollback must not go to a snapshot of another source.
		s.Previous, s.PreviousApproval = "", snapshotApproval{}
	case before.Active != s.Active:
		s.Previous, s.PreviousApproval = before.Active, before.ActiveApproval
		dropped = before.PreviousApproval.folder(before.Previous)
		if candidate.followed {
			kind = changeFollow
		}
	}
	s.record(kind, commit)
	if dropped != "" && dropped != s.SnapshotFolder() {
		return stamp(filepath.Join(dir, dropped), now())
	}
	return nil
}

// sameApproval refuses what a check fetched before a person approved the active snapshot again. The ID stays the same
// then, so the state does not show it.
func (s Store) sameApproval(name string, now Source, candidate *Candidate) error {
	if !candidate.followed {
		return nil
	}
	active, err := s.Snapshot(name, now)
	if err != nil {
		return fmt.Errorf("read the active snapshot: %w", err)
	}
	if active.Support != candidate.Snapshot.Support {
		return errors.New("a person approved the marketplace again during the check: the next check applies the commit")
	}
	return nil
}

// expected returns the state, if it still is what a person saw: the source as before, or no source of this name.
func (s Store) expected(name string, before *Source) (state, error) {
	if before != nil {
		return s.unchanged(name, *before)
	}
	current, err := s.state()
	if err == nil {
		err = conflict(current, name)
	}
	return current, err
}

// rebuild builds the approved snapshot again in the folder of its marketplace, and refuses another result.
func rebuild(ctx context.Context, candidate *Candidate, dir string, current Source) (_ snapshotApproval, err error) {
	approved := candidate.Snapshot
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return snapshotApproval{}, fmt.Errorf("make %s: %w", dir, err)
	}
	temp, err := os.MkdirTemp(dir, tempMark+"*")
	if err != nil {
		return snapshotApproval{}, fmt.Errorf("make a folder in %s: %w", dir, err)
	}
	defer func() { err = errors.Join(err, removeAll(temp)) }()

	built, err := build(ctx, temp, candidate.repo(), approved.Commits[0], approved.Ref, candidate.others,
		func() (string, error) { return approved.Marketplace.Name, nil })
	if err != nil {
		return snapshotApproval{}, err
	}
	if built.ID != approved.ID || built.Digest != approved.Digest {
		return snapshotApproval{}, errors.New("the second build differs from the one that you approved")
	}
	built.ScanWarnings = approved.ScanWarnings
	if err := built.save(); err != nil {
		return snapshotApproval{}, err
	}
	approval, err := publishSnapshot(built, approved, dir, current)
	if err != nil {
		return snapshotApproval{}, fmt.Errorf("activate the snapshot: %w", err)
	}
	return approval, nil
}

// publishSnapshot leaves live directories intact until source state selects the sealed replacement.
func publishSnapshot(built, approved Snapshot, dir string, current Source) (snapshotApproval, error) {
	header, err := os.ReadFile(filepath.Join(built.Dir, snapshotFile))
	if err != nil {
		return snapshotApproval{}, err
	}
	reviewed, err := os.ReadFile(filepath.Join(approved.Dir, snapshotFile))
	if err != nil {
		return snapshotApproval{}, err
	}
	proof := snapshotApproval{Header: headerDigest(header)}
	if headerDigest(reviewed) != proof.Header {
		return snapshotApproval{}, errors.New("the rebuilt header differs from the one that you approved")
	}
	for _, previous := range []Source{current, current.swapSnapshots(), {Active: built.ID}} {
		if previous.Active != built.ID {
			continue
		}
		target := filepath.Join(dir, previous.SnapshotFolder())
		data, err := os.ReadFile(filepath.Join(target, snapshotFile))
		if err == nil && headerDigest(data) == proof.Header {
			if found, err := digest(target); err == nil && found == built.Digest {
				proof.Generation = previous.ActiveApproval.Generation
				return proof, nil
			}
		}
	}
	target := filepath.Join(dir, built.ID)
	if _, err := os.Lstat(target); err == nil {
		proof.Generation = built.ID + ".rev-" + rand.Text()
		target = filepath.Join(dir, proof.folder(built.ID))
	} else if !errors.Is(err, fs.ErrNotExist) {
		return snapshotApproval{}, err
	}
	if err := os.Chmod(built.Dir, 0o555); err != nil {
		return snapshotApproval{}, fmt.Errorf("make the snapshot read-only: %w", err)
	}
	return proof, os.Rename(built.Dir, target)
}

// Rollback makes the previous snapshot active and the active one previous. seen is the source that a person saw.
func (s Store) Rollback(ctx context.Context, name string, seen Source) (err error) {
	started := time.Now()
	defer func() { s.RecordActivity(SourceActivation, ActivityResult(err), started) }()
	return s.change(ctx, name, seen, func(source *Source) error {
		if source.Previous == "" {
			return errNoPrevious(name)
		}
		earlier := source.swapSnapshots()
		previous, err := s.CheckSnapshot(name, earlier)
		if err != nil {
			return fmt.Errorf("verify the previous snapshot: %w", err)
		}
		*source = earlier
		// A followed source would apply the commit again. What waited was compared with the other snapshot.
		source.Paused, source.Waiting = source.Follow, nil
		source.record(changeRollback, previous.Commits[0].Commit)
		return nil
	})
}

func errNoPrevious(name string) error {
	return fmt.Errorf("the marketplace %q has no previous snapshot", name)
}

// Previous returns the source and its previous snapshot.
func (s Store) Previous(name string) (Source, Snapshot, error) {
	source, err := s.Source(name)
	if err != nil {
		return source, Snapshot{}, err
	}
	snapshot, err := s.PreviousSnapshot(name, source)
	return source, snapshot, err
}

// PreviousSnapshot reads the previous generation associated with the given source state.
func (s Store) PreviousSnapshot(name string, source Source) (Snapshot, error) {
	if source.Previous == "" {
		return Snapshot{}, errNoPrevious(name)
	}
	snapshot, err := s.CheckSnapshot(name, source.swapSnapshots())
	if err != nil {
		return Snapshot{}, fmt.Errorf("verify the previous snapshot: %w", err)
	}
	return snapshot, nil
}

// RemoveSource forgets a marketplace and removes its data. The cleanup removes its snapshots.
func (s Store) RemoveSource(ctx context.Context, name string, seen Source) (err error) {
	unlock, err := s.Lock(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()

	current, err := s.unchanged(name, seen)
	if err != nil {
		return err
	}
	delete(current.Marketplaces, name)
	if err := WriteJSON(s.stateFile(), current); err != nil {
		return err
	}
	if err := errors.Join(removeAll(s.DataDir(name, "")), removeAll(SandboxDir(s.dir, name, ""))); err != nil {
		return fmt.Errorf("the marketplace is removed, but its data is not: %w", err)
	}
	return nil
}

// DataDir is the data folder of a package, or of a whole marketplace when pkg is empty.
func (s Store) DataDir(market, pkg string) string { return filepath.Join(s.dir, "data", market, pkg) }

// SandboxDir is the private folder of a confined package, or of a whole marketplace when pkg is empty.
func SandboxDir(home, market, pkg string) string {
	return filepath.Join(home, "sandbox", "package", market, pkg)
}

// ProjectSandboxDir is the private folder of the confined hooks of a project.
func ProjectSandboxDir(home, directory string) string {
	sum := sha256.Sum256([]byte(directory))
	return filepath.Join(home, "sandbox", "project", hex.EncodeToString(sum[:16]))
}

// SandboxServerDir is the private folder of a confined server that a person added.
func SandboxServerDir(home, name string) string {
	return filepath.Join(home, "sandbox", "server", name)
}

// RemoveData removes the data folder of one package, and its private folder of the sandbox.
func (s Store) RemoveData(ctx context.Context, market, pkg string) error {
	// An empty part would name more than one package.
	if !pkgformat.ValidName(market) || !pkgformat.ValidName(pkg) {
		return fmt.Errorf("%q is not a package", pkg+"@"+market)
	}
	return errors.Join(s.removeLocked(ctx, s.DataDir(market, pkg)), s.removeLocked(ctx, SandboxDir(s.dir, market, pkg)))
}

func (s Store) removeLocked(ctx context.Context, dir string) (err error) {
	unlock, err := s.Lock(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	return removeAll(dir)
}

// ServerDir is the data folder of a server that a person added.
func (s Store) ServerDir(name string) string { return filepath.Join(s.dir, "servers", name) }

// RemoveServerData removes the data folder of a server that a person added, and its private folder of the sandbox.
func (s Store) RemoveServerData(ctx context.Context, name string) error {
	// Another text would name another folder.
	if err := CheckOwnName(name); err != nil {
		return err
	}
	return errors.Join(s.removeLocked(ctx, s.ServerDir(name)), s.removeLocked(ctx, SandboxServerDir(s.dir, name)))
}

func (s Store) marketDir(name string) string { return filepath.Join(s.dir, "store", name) }

// Lock makes the home folder and serializes each change in it. It also removes what a crash left.
func (s Store) Lock(ctx context.Context) (func() error, error) {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, fmt.Errorf("make %s: %w", s.dir, err)
	}
	if err := os.Chmod(s.dir, 0o700); err != nil {
		return nil, fmt.Errorf("protect %s: %w", s.dir, err)
	}
	unlock, err := Flock(ctx, filepath.Join(s.dir, "lock"))
	if err != nil {
		return nil, err
	}
	if err := s.recoverSetupLocked(ctx); err != nil {
		return nil, errors.Join(err, unlock())
	}
	if err := s.removeLeftovers(); err != nil {
		return nil, errors.Join(err, unlock())
	}
	return unlock, nil
}

// Flock holds a lock on the file until it is closed, also after a crash. The folder of the file must be there.
func Flock(ctx context.Context, name string) (func() error, error) {
	file, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open the lock: %w", err)
	}
	for {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return file.Close, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.Join(fmt.Errorf("lock %s: %w", file.Name(), err), file.Close())
		}
		// Polling keeps the wait stoppable.
		select {
		case <-ctx.Done():
			return nil, errors.Join(fmt.Errorf("wait for another Beech: %w", ctx.Err()), file.Close())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// removeLeftovers removes what a crash left. A reader that loses its copy of config.json here writes it at its next read.
func (s Store) removeLeftovers() error {
	root := filepath.Join(s.dir, "store")
	dirs := []string{s.dir}
	entries, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read %s: %w", root, err)
	}
	for _, entry := range entries {
		if entry.IsDir() { // macOS adds files such as .DS_Store
			dirs = append(dirs, filepath.Join(root, entry.Name()))
		}
	}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("read %s: %w", dir, err)
		}
		isLeftover := func(e os.DirEntry) bool {
			if dir == s.dir {
				return strings.Contains(e.Name(), ".json"+tempMark)
			}
			return strings.HasPrefix(e.Name(), tempMark)
		}
		for _, entry := range slices.DeleteFunc(entries, func(e os.DirEntry) bool { return !isLeftover(e) }) {
			if err := removeAll(filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}
