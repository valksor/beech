package sandbox

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/valksor/beech/internal/store"
)

const (
	claudeFolder  = ".claude"
	temporaryMark = "tmp-"
)

// private are the folders of one start that only the package can write.
type private struct {
	beech, data, home, claude string
	temporary                 temporary
}

// temporary is the temporary folder of one start, and the lock that says that its program runs.
type temporary struct {
	path string
	lock *os.File
}

// makePrivate makes the folders. A program of the package wrote in them before, so no link there is followed.
func makePrivate(limits Limits) (result private, err error) {
	if err := os.MkdirAll(limits.Home, 0o700); err != nil {
		return private{}, fmt.Errorf("make %s: %w", limits.Home, err)
	}
	if result.beech, err = filepath.EvalSymlinks(limits.Home); err != nil {
		return private{}, fmt.Errorf("resolve %s: %w", limits.Home, err)
	}
	below := func(path string) (string, error) {
		name, err := filepath.Rel(limits.Home, path)
		if err != nil || !filepath.IsLocal(name) {
			return "", fmt.Errorf("%q is not a folder of Beech", path)
		}
		return ownFolder(result.beech, name)
	}
	if result.data, err = below(limits.Data); err != nil {
		return private{}, err
	}
	state, err := below(limits.State)
	if err != nil {
		return private{}, err
	}
	if result.home, err = ownFolder(state, "home"); err != nil {
		return private{}, err
	}
	result.claude = filepath.Join(result.home, claudeFolder)
	if err := writeClaude(result.home, limits.Identity); err != nil {
		return private{}, err
	}
	if err := fillClaude(state, result.home, limits); err != nil {
		return private{}, err
	}
	result.temporary, err = makeTemporary(state)
	return result, err
}

// ownFolder makes each folder of name below base, which is resolved, and refuses a link or a file in its place.
func ownFolder(base, name string) (string, error) {
	path := base
	for part := range strings.SplitSeq(filepath.Clean(name), string(filepath.Separator)) {
		path = filepath.Join(path, part)
		if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("make %s: %w", path, err)
		}
		info, err := os.Lstat(path)
		if err != nil {
			return "", fmt.Errorf("look at %s: %w", path, err)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("%s is not a folder: remove it", path)
		}
	}
	return path, nil
}

// writeClaude writes the file of the Claude-shaped folder. The package can change its home while this runs, so each
// step stays inside it.
func writeClaude(home string, identity []byte) (err error) {
	root, err := os.OpenRoot(home)
	if err != nil {
		return fmt.Errorf("open the private home: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	if err := root.Mkdir(claudeFolder, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("make the Claude folder of the private home: %w", err)
	}
	info, err := root.Lstat(claudeFolder)
	if err != nil {
		return fmt.Errorf("look at the Claude folder of the private home: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a folder: remove it", filepath.Join(home, claudeFolder))
	}
	// A new file with a new name replaces the old one, so a pipe or a link in its place is never opened.
	next := filepath.Join(claudeFolder, store.ClaudeProjectFile+"."+rand.Text())
	file, err := root.OpenFile(next, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("write the Claude folder of the private home: %w", err)
	}
	_, err = file.Write(identity)
	if err = errors.Join(err, file.Close()); err == nil {
		err = root.Rename(next, filepath.Join(claudeFolder, store.ClaudeProjectFile))
	}
	if err != nil {
		return errors.Join(fmt.Errorf("write the Claude folder of the private home: %w", err), root.Remove(next))
	}
	return nil
}

// fillClaude lets the caller write into the Claude-shaped folder. Nothing there can lead out of the private home, and
// the lock is where the package cannot take it.
func fillClaude(state, home string, limits Limits) (err error) {
	if limits.Fill == nil {
		return nil
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return fmt.Errorf("open the private home: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	claude, err := root.OpenRoot(claudeFolder)
	if err != nil {
		return fmt.Errorf("open the Claude folder of the private home: %w", err)
	}
	defer func() { err = errors.Join(err, claude.Close()) }()
	err = limits.Fill(claude, filepath.Join(home, claudeFolder), func() (func() error, error) {
		held, err := lock(state, syscall.LOCK_EX)
		if err != nil {
			return nil, err
		}
		return held.Close, nil
	})
	if err != nil {
		return fmt.Errorf("write the Claude folder of the private home: %w", err)
	}
	return nil
}

// makeTemporary makes the temporary folder of one start, and removes those whose program has ended.
func makeTemporary(state string) (_ temporary, err error) {
	// One at a time, so that no sweep sees a folder before its lock.
	all, err := lock(state, syscall.LOCK_EX)
	if err != nil {
		return temporary{}, err
	}
	defer func() { err = errors.Join(err, all.Close()) }()
	if err := sweep(state); err != nil {
		return temporary{}, err
	}
	path, err := os.MkdirTemp(state, temporaryMark+"*")
	if err != nil {
		return temporary{}, fmt.Errorf("make a temporary folder: %w", err)
	}
	held, err := lock(path, syscall.LOCK_SH)
	if err != nil {
		return temporary{}, errors.Join(err, os.Remove(path))
	}
	return temporary{path: path, lock: held}, nil
}

func sweep(state string) error {
	entries, err := os.ReadDir(state)
	if err != nil {
		return fmt.Errorf("read %s: %w", state, err)
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), temporaryMark) {
			continue
		}
		path := filepath.Join(state, entry.Name())
		// A program can put a link in the place of its folder, and only the link goes.
		if !entry.IsDir() {
			if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("remove %s: %w", path, err)
			}
			continue
		}
		held, err := lock(path, syscall.LOCK_EX|syscall.LOCK_NB)
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		// reason: a folder that cannot be removed now must not stop a start, and the next one tries again
		_ = store.RemoveTree(path)
		if err := held.Close(); err != nil {
			return fmt.Errorf("close %s: %w", path, err)
		}
	}
	return nil
}

func lock(dir string, how int) (*os.File, error) {
	file, err := os.Open(dir)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", dir, err)
	}
	if err := syscall.Flock(int(file.Fd()), how); err != nil {
		return nil, errors.Join(fmt.Errorf("lock %s: %w", dir, err), file.Close())
	}
	return file, nil
}

func (t temporary) close() error {
	return errors.Join(store.RemoveTree(t.path), t.lock.Close())
}

// keep makes a copy of the lock without the close-on-exec mark.
func (t temporary) keep() error { return store.KeepOpen(t.lock) }
