// Package mirror builds mirrored homes: folders that look like the home folder, for scripts with fixed paths, where
// ".claude" is the Claude-shaped folder of Beech.
package mirror

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/valksor/beech/internal/store"
)

const (
	// dotClaude is the folder of Claude Code in a home, and accountFile the file next to it that holds the login.
	dotClaude   = ".claude"
	accountFile = ".claude.json"

	// Below the folder of one mirrored home: the home itself, and what Beech knows of it.
	homeFolder = "home"
	stateFile  = "beech.json"
	lockFile   = "beech.lock"

	// linkMark marks a new link before it gets its name.
	linkMark = ".beech-link-"
	lockWait = 5 * time.Second
)

// Home is one mirrored home.
type Home struct {
	// Owner says what it is for: a package, or a project.
	Owner string `json:"owner"`
	// Real is the home folder that it mirrors, and Claude the Claude-shaped folder of Beech.
	Real   string `json:"real_home"`
	Claude string `json:"claude"`
	// Link are the items of the real ".claude" that it has too.
	Link []string `json:"link,omitzero"`
}

// Root is the folder of all mirrored homes.
func Root(beech string) string { return filepath.Join(beech, "homes") }

func (h Home) folder(beech string) string {
	sum := sha256.Sum256([]byte(h.Owner + "\x00" + h.Claude + "\x00" + h.Real))
	return filepath.Join(Root(beech), hex.EncodeToString(sum[:16]))
}

// Make brings the mirrored home up to date and returns its path. A report says what stays wrong there, for a person.
func (h Home) Make(beech string) (path string, reports []string, err error) {
	if h.Real, err = realHome(beech, h.Real); err != nil {
		return "", nil, err
	}
	folder := h.folder(beech)
	path = filepath.Join(folder, homeFolder)
	found, err := h.look(path)
	if err != nil {
		return "", nil, err
	}
	state, err := json.Marshal(h, json.Deterministic(true))
	if err != nil {
		return "", nil, fmt.Errorf("encode the mirrored home: %w", err)
	}
	old, err := os.ReadFile(filepath.Join(folder, stateFile))
	if len(found.steps) == 0 && err == nil && string(old) == string(state) {
		return path, found.reports, nil
	}
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return "", nil, fmt.Errorf("make a mirrored home: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), lockWait)
	defer cancel()
	unlock, err := store.Flock(ctx, filepath.Join(folder, lockFile))
	if err != nil {
		return "", nil, err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	// Another process can have written it in the meantime.
	if found, err = h.look(path); err != nil {
		return "", nil, err
	}
	var failed []error
	for _, step := range found.steps {
		failed = append(failed, step())
	}
	if err := errors.Join(failed...); err != nil {
		return "", nil, err
	}
	return path, found.reports, store.WriteFile(filepath.Join(folder, stateFile), state)
}

// realHome is the home folder to mirror. A program of a mirrored home has that as HOME, and it must not be mirrored.
func realHome(beech, home string) (string, error) {
	if name, err := filepath.Rel(Root(beech), home); err == nil && filepath.IsLocal(name) && name != "." {
		first, _, _ := strings.Cut(name, string(filepath.Separator))
		var state Home
		if err := store.ReadJSON(filepath.Join(Root(beech), first, stateFile), &state); err != nil {
			return "", fmt.Errorf("find the home folder behind %s: %w", home, err)
		}
		home = state.Real
	}
	if !filepath.IsAbs(home) {
		return "", fmt.Errorf("HOME is %q, which is no folder to mirror", home)
	}
	return home, nil
}

// pass is one look at a mirrored home: what differs, as steps, and what stays wrong.
type pass struct {
	steps   []func() error
	reports []string
}

func (s *pass) report(format, name string) { s.reports = append(s.reports, fmt.Sprintf(format, name)) }

// look compares the mirrored home at path with what it should have. It writes nothing.
func (h Home) look(path string) (pass, error) {
	var s pass
	items, err := entries(h.Real)
	if err != nil {
		return s, err
	}
	top := map[string]string{}
	for _, name := range items {
		if name != dotClaude && name != accountFile {
			top[name] = filepath.Join(h.Real, name)
		}
	}
	claude := map[string]string{}
	beside, err := entries(h.Claude)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return s, err
	}
	for _, name := range beside {
		claude[name] = filepath.Join(h.Claude, name)
	}
	for _, name := range h.Link {
		item := filepath.Join(h.Real, dotClaude, name)
		if _, err := os.Lstat(item); errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			s.report("the item %s of the mirrored home is missing", item)
			delete(claude, name)
			continue
		} else if err != nil {
			return s, fmt.Errorf("look at %s: %w", item, err)
		}
		claude[name] = item
	}
	for _, level := range []struct {
		dir    string
		wanted map[string]string
		// own are the folders that the targets of the links of Beech are in.
		own []string
	}{
		{path, top, []string{h.Real}},
		{filepath.Join(path, dotClaude), claude, []string{h.Claude, filepath.Join(h.Real, dotClaude)}},
	} {
		if err := s.level(level.dir, level.wanted, level.own, level.dir == path); err != nil {
			return s, err
		}
	}
	slices.Sort(s.reports)
	return s, nil
}

// level plans the links of one folder. Only a link of Beech is changed or removed.
func (s *pass) level(dir string, wanted map[string]string, own []string, top bool) error {
	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		s.steps = append(s.steps, func() error {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return fmt.Errorf("make %s: %w", dir, err)
			}
			return nil
		})
	case err != nil:
		return fmt.Errorf("look at %s: %w", dir, err)
	case !info.IsDir():
		s.report("%s is not a folder, so Beech writes nothing below it: remove it", dir)
		return nil
	}
	there, err := entries(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// A link of Beech has the name of its target, so that a link of a script is never taken for one.
	ours := func(name string) bool {
		target, err := os.Readlink(filepath.Join(dir, name))
		item, _, _ := strings.Cut(name, linkMark)
		return err == nil && filepath.Base(target) == item && slices.Contains(own, filepath.Dir(target))
	}
	for _, name := range there {
		file := filepath.Join(dir, name)
		switch {
		case top && name == dotClaude:
		case ours(name) && (wanted[name] == "" || strings.Contains(name, linkMark)):
			s.steps = append(s.steps, func() error { return remove(file) })
		case ours(name):
		case wanted[name] != "":
			s.report("%s is not the link of Beech any more and stays: move it to its place, or remove it", file)
		default:
			s.report("%s is new in the mirrored home, and only there", file)
		}
	}
	for name, target := range wanted {
		file := filepath.Join(dir, name)
		found, err := os.Readlink(file)
		if err == nil && found == target {
			continue
		}
		switch {
		case !slices.Contains(there, name):
			s.steps = append(s.steps, func() error { return add(file, target) })
		case ours(name):
			s.steps = append(s.steps, func() error { return replace(file, target) })
		} // reason: all else is reported above and stays
	}
	return nil
}

// add makes a link where nothing was. What a script has made there in the meantime stays.
func add(file, target string) error {
	if err := os.Symlink(target, file); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("link %s: %w", file, err)
	}
	return nil
}

// replace changes a link of Beech in one step.
func replace(file, target string) error {
	temp := file + linkMark + rand.Text()
	if err := os.Symlink(target, temp); err != nil {
		return fmt.Errorf("link %s: %w", file, err)
	}
	if err := os.Rename(temp, file); err != nil {
		return errors.Join(fmt.Errorf("link %s: %w", file, err), os.Remove(temp))
	}
	return nil
}

// remove unlinks a link, and never follows it.
func remove(file string) error {
	if err := syscall.Unlink(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", file, err)
	}
	return nil
}

func entries(dir string) ([]string, error) {
	found, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	names := make([]string, len(found))
	for i, entry := range found {
		names[i] = entry.Name()
	}
	return names, nil
}
