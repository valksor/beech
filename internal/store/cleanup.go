package store

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// ClaudeProjectFile is the file of a Claude-shaped folder that names the project that it belongs to.
const ClaudeProjectFile = "beech.json"

const (
	// keepFor is how long an unused snapshot, and the folder of a missing project, stay.
	keepFor = 7 * 24 * time.Hour
	// keepFetch is how long a fetched candidate can wait for an answer before it counts as left by a crash.
	keepFetch = 24 * time.Hour
	// missingFile marks since when the project of a Claude-shaped folder is away.
	missingFile = "beech.missing"
)

// now is the time of the cleanup, of a check and of a recorded change. A test sets it.
var now = time.Now

// Cleanup removes unused snapshots, the Claude folders of projects that are gone and old sessions. It keeps what a
// program holds.
func (s Store) Cleanup(ctx context.Context) (err error) {
	unlock, err := s.Lock(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	// A broken state.json would make each snapshot look unused.
	current, err := s.state()
	if err != nil {
		return err
	}
	return errors.Join(s.cleanStore(current), s.cleanClaude(), s.cleanFetches(), s.cleanQueues(ctx), s.cleanSessions(),
		s.cleanHookSessions())
}

// cleanFetches removes what a crash left. A newer folder can still wait for the answer of a person.
func (s Store) cleanFetches() error {
	names, err := folders(s.fetches())
	if err != nil {
		return err
	}
	var failed []error
	for _, name := range names {
		dir := filepath.Join(s.fetches(), name)
		info, err := os.Stat(dir)
		switch {
		case errors.Is(err, fs.ErrNotExist): // reason: its process has just removed it
		case err != nil:
			failed = append(failed, err)
		case now().Sub(info.ModTime()) >= keepFetch:
			failed = append(failed, removeAll(dir))
		}
	}
	return errors.Join(failed...)
}

func (s Store) cleanStore(current state) error {
	markets, err := folders(filepath.Join(s.dir, "store"))
	if err != nil {
		return err
	}
	var failed []error
	for _, market := range markets {
		var source Source
		added := false
		// Some file systems ignore letter case, so the folder can be spelled as an earlier source was.
		for name, found := range current.Marketplaces {
			if strings.EqualFold(name, market) {
				source, added = found, true
			}
		}
		dir := s.marketDir(market)
		snapshots, err := folders(dir)
		failed = append(failed, err)
		for _, snapshot := range snapshots {
			if strings.HasPrefix(snapshot, tempMark) || added &&
				(snapshot == source.SnapshotFolder() || snapshot == source.swapSnapshots().SnapshotFolder()) {
				continue
			}
			// Only an approved snapshot of an added source waits.
			id, gen, generated := strings.Cut(snapshot, ".rev-")
			wait := added && idForm.MatchString(id) && (!generated || generationID.MatchString(gen))
			failed = append(failed, removeUnused(filepath.Join(dir, snapshot), wait))
		}
		if !added {
			err := os.Remove(dir)
			if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTEMPTY) {
				failed = append(failed, err)
			}
		}
	}
	return errors.Join(failed...)
}

// removeUnused removes a snapshot that no program holds. With wait, only 7 days after it was last named.
func removeUnused(dir string, wait bool) (err error) {
	release, inUse, err := claim(dir)
	if err != nil || inUse {
		return err
	}
	defer func() { err = errors.Join(err, release()) }()
	if wait {
		info, err := os.Stat(filepath.Join(dir, snapshotFile))
		if errors.Is(err, fs.ErrNotExist) {
			// A damaged snapshot may have lost its header after a reader opened it.
			info, err = os.Stat(dir)
		}
		if err == nil && now().Sub(info.ModTime()) < keepFor {
			return nil
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return removeAll(dir)
}

// clearSnapshots removes the snapshots that an earlier source of this name left.
func clearSnapshots(dir string) error {
	snapshots, err := folders(dir)
	if err != nil {
		return err
	}
	for _, snapshot := range snapshots {
		path := filepath.Join(dir, snapshot)
		if err := removeUnused(path, false); err != nil {
			return err
		}
		// What a program still holds must go when it ends, and not wait as a snapshot of the new source.
		if err := stamp(path, time.Unix(0, 0)); err != nil {
			return err
		}
	}
	return nil
}

// stamp records when a snapshot was last named by state.json.
func stamp(snapshot string, at time.Time) error {
	err := os.Chtimes(filepath.Join(snapshot, snapshotFile), at, at)
	if errors.Is(err, fs.ErrNotExist) {
		err = os.Chtimes(snapshot, at, at)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("record the time of a snapshot: %w", err)
	}
	return nil
}

func (s Store) cleanClaude() error {
	root := filepath.Join(s.dir, "claude")
	names, err := folders(root)
	if err != nil {
		return err
	}
	var failed []error
	for _, name := range names {
		failed = append(failed, cleanProject(filepath.Join(root, name)))
	}
	return errors.Join(failed...)
}

// cleanProject removes a Claude-shaped folder whose project has been away for 7 days, as a disk can be away for a while.
func cleanProject(dir string) error {
	data, err := os.ReadFile(filepath.Join(dir, ClaudeProjectFile))
	var project struct {
		Directory string `json:"directory"`
	}
	if err != nil || json.Unmarshal(data, &project) != nil || !filepath.IsAbs(project.Directory) {
		return nil // reason: a folder that does not say what it belongs to stays
	}
	mark := filepath.Join(dir, missingFile)
	info, err := os.Stat(project.Directory)
	switch {
	case err == nil && info.IsDir():
		if err := os.Remove(mark); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	case err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR):
		return nil // reason: a folder that cannot be looked at is not known to be gone
	}
	since, err := os.Stat(mark)
	if errors.Is(err, fs.ErrNotExist) {
		if err := WriteFile(mark, nil); err != nil {
			return err
		}
		return os.Chtimes(mark, now(), now())
	}
	if err != nil || now().Sub(since.ModTime()) < keepFor {
		return err
	}
	return removeAll(dir)
}

// folders lists the folders in dir. Links and files, such as .DS_Store, are not folders.
func folders(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}
