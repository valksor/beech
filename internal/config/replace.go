package config

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"

	"github.com/valksor/beech/internal/store"
)

// Replace is Write for a caller that holds the lock of the home folder and needs all or nothing: a failure leaves
// config.json as it was. A nil next only checks that config.json is still as before.
func Replace(home store.Store, before []byte, next *Config) error {
	dir := home.Dir()
	if next == nil {
		return unchanged(dir, before)
	}
	if err := next.writable(dir); err != nil {
		return err
	}
	if err := unchanged(dir, before); err != nil {
		return err
	}
	old, _, err := Read(dir)
	if err != nil {
		return err
	}
	err = put(dir, *next)
	if err == nil {
		return nil
	}
	return errors.Join(err, restore(dir, before, old.Runtimes, next.Runtimes))
}

func restore(dir string, before []byte, old, next map[string]Runtime) error {
	var failed error
	if before != nil {
		failed = store.WriteFile(filepath.Join(dir, configFile), before)
	} else if err := os.Remove(filepath.Join(dir, configFile)); !errors.Is(err, fs.ErrNotExist) {
		failed = err
	}
	if !maps.Equal(old, next) {
		failed = errors.Join(failed, writeLinks(dir, old))
	}
	if failed != nil {
		return fmt.Errorf("put config.json back as it was: %w", failed)
	}
	return nil
}
