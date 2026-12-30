package store

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

const (
	setupJournal = "project-apply.json"
	setupLock    = "project-apply.lock"
)

// The state rename commits the project setup. Until it happens, readers see
// the saved configuration even if config.json already holds the next one.
type setupChange struct {
	Previous []byte `json:"previous_config"`
	Next     string `json:"next_state"`
}

func setupFiles(dir string) (stateData, configData []byte, stateErr, configErr error) {
	lockPath := filepath.Join(dir, setupLock)
	lock, err := os.Open(lockPath)
	if errors.Is(err, fs.ErrNotExist) {
		stateData, stateErr = os.ReadFile(filepath.Join(dir, "state.json"))
		configData, configErr = os.ReadFile(filepath.Join(dir, "config.json"))
		// If the first transaction started during these reads, take its lock and read again.
		lock, err = os.Open(lockPath)
		if errors.Is(err, fs.ErrNotExist) {
			return stateData, configData, stateErr, configErr
		}
	}
	if err != nil {
		return nil, nil, err, err
	}
	defer func() { _ = lock.Close() }()
	for err = syscall.Flock(int(lock.Fd()), syscall.LOCK_SH); errors.Is(err, syscall.EINTR); {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_SH)
	}
	if err != nil {
		return nil, nil, err, err
	}
	stateData, stateErr = os.ReadFile(filepath.Join(dir, "state.json"))
	var pending setupChange
	switch err := ReadJSON(filepath.Join(dir, setupJournal), &pending); {
	case err == nil && pending.Next != headerDigest(stateData):
		configData, configErr = pending.Previous, nil
		if configData == nil {
			configErr = fs.ErrNotExist
		}
	case err == nil || errors.Is(err, fs.ErrNotExist):
		configData, configErr = os.ReadFile(filepath.Join(dir, "config.json"))
	default:
		err = fmt.Errorf("read the project transaction: %w", err)
		return nil, nil, err, err
	}
	return stateData, configData, stateErr, configErr
}

// ReadConfig reads the configuration committed for this home, including during project apply.
func ReadConfig(dir string) ([]byte, error) {
	_, data, _, err := setupFiles(dir)
	return data, err
}

// ReadSetup returns the configuration and installed sources from the same commit.
func (s Store) ReadSetup() ([]byte, error, map[string]Source, map[string]ServerName, error) {
	stateData, settings, stateErr, configErr := setupFiles(s.dir)
	current, err := s.decodeState(stateData, stateErr)
	if current.Servers == nil {
		current.Servers = map[string]ServerName{}
	}
	return settings, configErr, current.Marketplaces, current.Servers, err
}

func (s Store) publishSetup(ctx context.Context, current state, expected, next []byte) (err error) {
	unlock, err := Flock(ctx, filepath.Join(s.dir, setupLock))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	before, err := os.ReadFile(filepath.Join(s.dir, "config.json"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if (err == nil) != (expected != nil) || !bytes.Equal(before, expected) {
		return errors.New("config.json changed while you answered: nothing changed")
	}
	var stateData bytes.Buffer
	writer := jsontext.NewEncoder(&stateData, jsontext.WithIndent("  "))
	if err := json.MarshalEncode(writer, current, json.Deterministic(true)); err != nil {
		return err
	}
	data := stateData.Bytes()
	journal := filepath.Join(s.dir, setupJournal)
	if err := WriteJSON(journal, setupChange{Previous: before, Next: headerDigest(data)}); err != nil {
		return err
	}
	if err := WriteFile(filepath.Join(s.dir, "config.json"), next); err != nil {
		return errors.Join(err, s.recoverSetup())
	}
	if err := WriteFile(s.stateFile(), data); err != nil {
		return errors.Join(err, s.recoverSetup())
	}
	// If cleanup fails, the transaction is committed and recovery can remove the journal later.
	_ = os.Remove(journal)
	return nil
}

// recoverSetup runs under the store lock. A lost process can leave either
// side of publication on disk, which the committed state digest identifies.
func (s Store) recoverSetupLocked(ctx context.Context) (err error) {
	if _, err := os.Stat(filepath.Join(s.dir, setupJournal)); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	unlock, err := Flock(ctx, filepath.Join(s.dir, setupLock))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	return s.recoverSetup()
}

func (s Store) recoverSetup() error {
	journal := filepath.Join(s.dir, setupJournal)
	var pending setupChange
	if err := ReadJSON(journal, &pending); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	stateData, err := os.ReadFile(s.stateFile())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	file := filepath.Join(s.dir, "config.json")
	if pending.Next != headerDigest(stateData) {
		if pending.Previous != nil {
			err = WriteFile(file, pending.Previous)
		} else {
			err = os.Remove(file)
			if errors.Is(err, fs.ErrNotExist) {
				err = nil
			}
		}
		if err != nil {
			return err
		}
	}
	return os.Remove(journal)
}
