// Package store keeps the approved snapshots of marketplaces in the Beech home folder.
package store

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/valksor/beech/internal/pkgformat"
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
}

type state struct {
	Version      int               `json:"version"`
	Marketplaces map[string]Source `json:"marketplaces"`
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

// Load returns the active snapshot of a marketplace.
func (s Store) Load(name string) (Snapshot, error) {
	current, err := s.state()
	if err != nil {
		return Snapshot{}, err
	}
	source, ok := current.Marketplaces[name]
	if !ok {
		return Snapshot{}, fmt.Errorf("no marketplace has the name %q: \"beech source list\" shows the names", name)
	}
	return s.Snapshot(name, source)
}

// Snapshot returns the active snapshot of a source that Sources returned, without a second read of state.json.
func (s Store) Snapshot(name string, source Source) (Snapshot, error) {
	dir := filepath.Join(s.dir, "store", name, source.Active)
	file := filepath.Join(dir, snapshotFile)
	data, err := os.ReadFile(file)
	if err != nil {
		return Snapshot{}, fmt.Errorf("read %s: %w", file, err)
	}
	// Another format can have other keys and types, so only these values are read from it.
	var old header
	if err := json.Unmarshal(data, &old); err != nil {
		return Snapshot{}, fmt.Errorf("%s: %w", file, err)
	}
	var stored Snapshot
	if old.Format == snapshotFormat {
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
	current := state{Version: stateVersion, Marketplaces: map[string]Source{}}
	file := s.stateFile()
	var read state
	err := readJSON(file, &read)
	if errors.Is(err, fs.ErrNotExist) {
		return current, nil
	}
	if err != nil {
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
		}
		seen[strings.ToLower(name)] = true
		current.Marketplaces[name] = source
	}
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

// Candidate is a fetched snapshot that waits for a person's answer. It is outside the home folder.
type Candidate struct {
	Snapshot Snapshot
	temp     string
}

func (c *Candidate) repo() string { return filepath.Join(c.temp, "repo") }

// Close removes the temporary files.
func (c *Candidate) Close() error { return removeAll(c.temp) }

// Prepare fetches a marketplace and builds its snapshot in a temporary folder.
func (s Store) Prepare(ctx context.Context, address, ref string) (_ *Candidate, err error) {
	if err := errors.Join(checkAddress(address), checkRef(ref)); err != nil {
		return nil, err
	}
	current, err := s.state()
	if err != nil {
		return nil, err
	}
	temp, err := os.MkdirTemp("", "beech-")
	if err != nil {
		return nil, fmt.Errorf("make a temporary folder: %w", err)
	}
	candidate := &Candidate{temp: temp}
	defer func() {
		if err != nil {
			err = errors.Join(err, candidate.Close())
		}
	}()
	commit, err := fetch(ctx, candidate.repo(), address, ref)
	if err != nil {
		return nil, err
	}
	dest := filepath.Join(temp, "snapshot")
	if err := os.Mkdir(dest, 0o700); err != nil {
		return nil, fmt.Errorf("make a temporary folder: %w", err)
	}
	candidate.Snapshot, err = build(ctx, dest, candidate.repo(), Commit{address, commit}, ref)
	if err != nil {
		return nil, err
	}
	candidate.Snapshot.Dir = dest
	if err := conflict(current, candidate.Snapshot.Marketplace.Name); err != nil {
		return nil, err
	}
	return candidate, nil
}

// Activate puts an approved candidate into the store and makes it the active snapshot.
func (s Store) Activate(ctx context.Context, candidate *Candidate) (err error) {
	approved := candidate.Snapshot
	name := approved.Marketplace.Name
	unlock, err := s.Lock(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()

	current, err := s.state()
	if err != nil {
		return err
	}
	if err := conflict(current, name); err != nil {
		return err
	}
	// No source has this name, so nothing uses the folder. A crash can leave a snapshot there.
	dir := filepath.Join(s.dir, "store", name)
	if err := removeAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", dir, err)
	}
	temp, err := os.MkdirTemp(dir, tempMark+"*")
	if err != nil {
		return fmt.Errorf("make a folder in %s: %w", dir, err)
	}
	defer func() { err = errors.Join(err, removeAll(temp)) }()

	built, err := build(ctx, temp, candidate.repo(), approved.Commits[0], approved.Ref)
	if err != nil {
		return err
	}
	if built.ID != approved.ID || built.Digest != approved.Digest {
		return errors.New("the second build differs from the one that you approved")
	}
	target := filepath.Join(dir, built.ID)
	if err := os.Rename(temp, target); err != nil {
		return fmt.Errorf("activate the snapshot: %w", err)
	}
	if err := os.Chmod(target, 0o555); err != nil {
		return fmt.Errorf("make the snapshot read-only: %w", err)
	}
	current.Marketplaces[name] = Source{Address: approved.Source, Ref: approved.Ref, Active: built.ID}
	return WriteJSON(s.stateFile(), current)
}

// Lock makes the home folder and serializes each change in it. It also removes what a crash left.
func (s Store) Lock(ctx context.Context) (func() error, error) {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, fmt.Errorf("make %s: %w", s.dir, err)
	}
	if err := os.Chmod(s.dir, 0o700); err != nil {
		return nil, fmt.Errorf("protect %s: %w", s.dir, err)
	}
	unlock, err := s.flock(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.removeLeftovers(); err != nil {
		return nil, errors.Join(err, unlock())
	}
	return unlock, nil
}

// flock holds the lock until the file is closed, also after a crash.
func (s Store) flock(ctx context.Context) (func() error, error) {
	file, err := os.OpenFile(filepath.Join(s.dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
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
