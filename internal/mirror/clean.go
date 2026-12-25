package mirror

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/valksor/beech/internal/store"
)

// states are the mirrored homes that say what they are, by their folder.
func states(beech string) (map[string]Home, error) {
	names, err := entries(Root(beech))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	result := map[string]Home{}
	var failed []error
	for _, name := range names {
		folder := filepath.Join(Root(beech), name)
		var state Home
		switch err := store.ReadJSON(filepath.Join(folder, stateFile), &state); {
		case errors.Is(err, fs.ErrNotExist): // reason: a folder that does not say what it is stays
		case err != nil:
			failed = append(failed, err)
		default:
			result[folder] = state
		}
	}
	return result, errors.Join(failed...)
}

// Problems say for each mirrored home what a person should know about it. It writes nothing.
func Problems(beech string) ([]string, error) {
	found, err := states(beech)
	var result []string
	failed := []error{err}
	for folder, state := range found {
		looked, err := state.look(filepath.Join(folder, homeFolder))
		if err != nil {
			failed = append(failed, err)
		}
		for _, report := range looked.reports {
			result = append(result, fmt.Sprintf("the mirrored home of %s: %s", state.Owner, report))
		}
	}
	return result, errors.Join(failed...)
}

// Cleanup removes the mirrored homes whose Claude-shaped folder is gone. A home with files of its own stays.
func Cleanup(beech string) error {
	found, err := states(beech)
	failed := []error{err}
	for folder, state := range found {
		if _, err := os.Lstat(state.Claude); errors.Is(err, fs.ErrNotExist) {
			failed = append(failed, removeHome(folder))
		}
	}
	return errors.Join(failed...)
}

// removeHome removes the links and the empty folders. It never follows a link, so the real home stays complete.
func removeHome(folder string) error {
	home := filepath.Join(folder, homeFolder)
	left := false
	for _, dir := range []string{filepath.Join(home, dotClaude), home} {
		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("look at %s: %w", dir, err)
		}
		if !info.IsDir() {
			left = true
			continue
		}
		names, err := entries(dir)
		if err != nil {
			return err
		}
		for _, name := range names {
			file := filepath.Join(dir, name)
			info, err := os.Lstat(file)
			switch {
			case errors.Is(err, fs.ErrNotExist):
			case err != nil:
				return fmt.Errorf("look at %s: %w", file, err)
			case info.Mode()&fs.ModeSymlink != 0:
				if err := remove(file); err != nil {
					return err
				}
			default:
				// Also ".claude" that was emptied first and is still there.
				left = true
			}
		}
		// Rmdir removes only an empty folder.
		if err := syscall.Rmdir(dir); err != nil && !errors.Is(err, syscall.ENOTEMPTY) {
			return fmt.Errorf("remove %s: %w", dir, err)
		}
	}
	if left {
		return nil
	}
	for _, name := range []string{stateFile, lockFile} {
		if err := remove(filepath.Join(folder, name)); err != nil {
			return err
		}
	}
	if err := syscall.Rmdir(folder); err != nil && !errors.Is(err, syscall.ENOTEMPTY) {
		return fmt.Errorf("remove %s: %w", folder, err)
	}
	return nil
}
