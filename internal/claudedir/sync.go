package claudedir

import (
	"bytes"
	"crypto/rand"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// fileLimit is the most that is read of a file of the folder, which a hook can write.
const fileLimit = 8 << 20

// pass is one look at a folder: what differs, as steps, and what stays wrong.
type pass struct {
	root    *os.Root
	folder  string
	steps   []func() error
	reports []string
}

// Sync makes the folder have the registry. It writes only what differs, and holds the lock only then. A report says
// what stays wrong, for a person. root is the folder, and folder its path.
func Sync(root *os.Root, folder string, registry Registry, lock func() (func() error, error)) (
	reports []string, err error,
) {
	found, err := plan(root, folder, registry)
	if err != nil || len(found.steps) == 0 {
		return found.reports, err
	}
	unlock, err := lock()
	if err != nil {
		return found.reports, err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	// Another process can have written it in the meantime.
	if found, err = plan(root, folder, registry); err != nil {
		return found.reports, err
	}
	var failed []error
	for _, step := range found.steps {
		failed = append(failed, step())
	}
	return found.reports, errors.Join(failed...)
}

// Check says what stays wrong in the folder, and writes nothing.
func Check(root *os.Root, folder string, registry Registry) ([]string, error) {
	found, err := plan(root, folder, registry)
	return found.reports, err
}

func plan(root *os.Root, folder string, registry Registry) (pass, error) {
	s := pass{root: root, folder: folder}
	links := map[string]string{}
	installed := map[string]any{}
	enabled := map[string]bool{}
	for key, plugin := range registry.Plugins {
		entry := map[string]any{
			"scope": "user", "installPath": filepath.Join(folder, cacheLink(plugin)), "version": plugin.Version,
			"installedAt": plugin.Installed, "lastUpdated": plugin.Updated,
		}
		if plugin.Commit != "" {
			entry["gitCommitSha"] = plugin.Commit
		}
		installed[key], enabled[key], links[cacheLink(plugin)] = []any{entry}, true, plugin.Folder
	}
	markets := map[string]any{}
	for name, market := range registry.Markets {
		entry := map[string]any{}
		for member, value := range market.Members {
			entry[member] = value
		}
		if market.Folder != "" {
			entry["installLocation"] = filepath.Join(folder, marketLink(name))
			links[marketLink(name)] = market.Folder
		}
		markets[name] = entry
	}
	for name, value := range map[string]any{
		"installed_plugins.json":  map[string]any{"version": 2, "plugins": installed},
		"known_marketplaces.json": markets,
	} {
		if err := s.file(filepath.Join("plugins", name), value); err != nil {
			return s, err
		}
	}
	if err := s.settings(enabled); err != nil {
		return s, err
	}
	for _, name := range slices.Sorted(maps.Keys(links)) {
		if err := s.link(name, links[name]); err != nil {
			return s, err
		}
	}
	s.stale(filepath.Join("plugins", "marketplaces"), 1, links)
	s.stale(filepath.Join("plugins", "cache"), 3, links)
	slices.Sort(s.reports)
	s.reports = slices.Compact(s.reports)
	return s, nil
}

func (s *pass) report(format, name string) {
	s.reports = append(s.reports, fmt.Sprintf(format, filepath.Join(s.folder, name)))
}

// read gives the content of a file. ok is false for what is no plain file, and for a pipe it never waits.
func (s *pass) read(name string) (data []byte, there, ok bool, err error) {
	info, err := s.root.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
		return nil, false, true, nil
	case err != nil:
		return nil, false, false, fmt.Errorf("look at %s: %w", name, err)
	case !info.Mode().IsRegular():
		return nil, true, false, nil
	}
	file, err := s.root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false, false, fmt.Errorf("open %s: %w", name, err)
	}
	data, err = io.ReadAll(io.LimitReader(file, fileLimit+1))
	if err = errors.Join(err, file.Close()); err != nil {
		return nil, false, false, fmt.Errorf("read %s: %w", name, err)
	}
	return data, true, len(data) <= fileLimit, nil
}

// file plans one of the registry files, which are only Beech's.
func (s *pass) file(name string, value any) error {
	data, err := json.Marshal(value, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return fmt.Errorf("encode %s: %w", name, err)
	}
	data = append(data, '\n')
	found, there, ok, err := s.read(name)
	if err != nil || there && ok && bytes.Equal(found, data) {
		return err
	}
	if s.folders(filepath.Dir(name)) {
		s.replace(name, data)
	}
	return nil
}

// replace plans an atomic write. A link or a pipe in the place of the file goes with it.
func (s *pass) replace(name string, data []byte) {
	s.steps = append(s.steps, func() (err error) {
		temp := name + ".tmp-" + rand.Text()
		file, err := s.root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}
		_, err = file.Write(data)
		if err == nil {
			err = file.Sync()
		}
		if err = errors.Join(err, file.Close()); err == nil {
			err = s.root.Rename(temp, name)
		}
		if err != nil {
			return errors.Join(fmt.Errorf("write %s: %w", name, err), s.root.Remove(temp))
		}
		return nil
	})
}

// folders plans the folders of name. It is false when something else is in the place of one.
func (s *pass) folders(name string) bool {
	if name == "." {
		return true
	}
	if !s.folders(filepath.Dir(name)) {
		return false
	}
	info, err := s.root.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		s.steps = append(s.steps, func() error {
			if err := s.root.Mkdir(name, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return fmt.Errorf("make %s: %w", name, err)
			}
			return nil
		})
		return true
	case err == nil && info.IsDir():
		return true
	}
	s.report("%s is not a folder, so Beech writes nothing below it: remove it", name)
	return false
}

// link plans one link. A real folder or file in its place stays.
func (s *pass) link(name, target string) error {
	if !s.folders(filepath.Dir(name)) {
		return nil
	}
	info, err := s.root.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("look at %s: %w", name, err)
	case info.Mode()&fs.ModeSymlink == 0:
		s.report("%s is not a link of Beech and stays: remove it", name)
		return nil
	default:
		if found, err := s.root.Readlink(name); err == nil && found == target {
			return nil
		}
	}
	s.steps = append(s.steps, func() error {
		temp := name + ".tmp-" + rand.Text()
		if err := s.root.Symlink(target, temp); err != nil {
			return fmt.Errorf("link %s: %w", name, err)
		}
		if err := s.root.Rename(temp, name); err != nil {
			return errors.Join(fmt.Errorf("link %s: %w", name, err), s.root.Remove(temp))
		}
		return nil
	})
	return nil
}

// stale plans the removal of the links that are no longer wanted, and of the folders that are then empty.
func (s *pass) stale(dir string, depth int, wanted map[string]string) (left bool) {
	// reason: a folder that is not there, or that a hook changed, has no link to remove
	info, err := s.root.Lstat(dir)
	if err != nil || !info.IsDir() {
		return true
	}
	entries, err := fs.ReadDir(s.root.FS(), filepath.ToSlash(dir))
	if err != nil {
		return true
	}
	for _, entry := range entries {
		name := filepath.Join(dir, entry.Name())
		switch {
		case wanted[name] != "":
			left = true
		// A link of a write that did not end goes too: each write holds the lock, and this one has it by then.
		case entry.Type()&fs.ModeSymlink != 0:
			s.remove(name)
		case entry.IsDir() && depth > 1:
			// A folder that a new link needs stays.
			if !s.stale(name, depth-1, wanted) && !leads(name, wanted) {
				s.remove(name)
			} else {
				left = true
			}
		default:
			left = true
		}
	}
	return left
}

// leads reports whether a wanted link is below the folder.
func leads(dir string, wanted map[string]string) bool {
	for name := range wanted {
		if strings.HasPrefix(name, dir+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (s *pass) remove(name string) {
	s.steps = append(s.steps, func() error {
		if err := s.root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", name, err)
		}
		return nil
	})
}
