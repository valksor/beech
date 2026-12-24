package session

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/store"
)

const (
	// loadedFile has a line for each item that the session loaded or called.
	loadedFile = "loaded"
	maxLoaded  = 1000
)

// Loaded are the references of what the session in the folder loaded or called.
func Loaded(folder string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(folder, loadedFile))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("read what the session loaded: %w", err)
	}
	return strings.FieldsFunc(string(data), func(c rune) bool { return c == '\n' }), nil
}

// Record keeps the reference. It keeps each one once, and no more than the limit.
func Record(ctx context.Context, folder, ref string) (err error) {
	if strings.Contains(ref, "\n") {
		return nil
	}
	unlock, err := store.Flock(ctx, filepath.Join(folder, store.SessionLock))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	found, err := Loaded(folder)
	if err != nil || len(found) >= maxLoaded || slices.Contains(found, ref) {
		return err
	}
	file, err := os.OpenFile(filepath.Join(folder, loadedFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("record what the session loaded: %w", err)
	}
	_, err = file.WriteString(ref + "\n")
	return errors.Join(err, file.Close())
}
