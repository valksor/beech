package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// The folder of what the hooks know has one folder for each session, with an empty file for each mark, and one with a
// file for each call of a tool of Beech. All names are digests.
const (
	hookSessionsFolder = "hook-sessions"
	hookCallsFolder    = "hook-calls"
)

func digestName(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:16])
}

// HookSession is what the hooks know of one session of a client.
type HookSession struct{ dir string }

// HookSession is that of the session. It makes nothing.
func (s Store) HookSession(session string) HookSession {
	return HookSession{filepath.Join(s.dir, hookSessionsFolder, digestName(session))}
}

// Has reports whether the session has the mark.
func (h HookSession) Has(mark string) bool {
	_, err := os.Stat(filepath.Join(h.dir, digestName(mark)))
	return err == nil
}

// Mark gives the session the mark. Each mark is a file of its own, so two at once need no lock.
func (h HookSession) Mark(mark string) error {
	if err := os.MkdirAll(h.dir, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", h.dir, err)
	}
	return WriteFile(filepath.Join(h.dir, digestName(mark)), nil)
}

// Unmark takes the mark away.
func (h HookSession) Unmark(mark string) error {
	err := os.Remove(filepath.Join(h.dir, digestName(mark)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove a mark of the session: %w", err)
	}
	return nil
}

// End forgets the session.
func (h HookSession) End() error { return removeAll(h.dir) }

func (s Store) hookCall(call string) string {
	return filepath.Join(s.dir, hookCallsFolder, digestName(call))
}

// KeepCall keeps in which session a call is.
func (s Store) KeepCall(call, session string) error {
	file := s.hookCall(call)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return fmt.Errorf("make %s: %w", filepath.Dir(file), err)
	}
	return WriteFile(file, []byte(session))
}

// CallSession is the session of the call, or "" for one that nobody kept.
func (s Store) CallSession(call string) string {
	data, err := os.ReadFile(s.hookCall(call))
	if err != nil {
		return "" // reason: most callers send no call that was kept
	}
	return string(data)
}

// cleanHookSessions removes the calls of earlier days, and the sessions that got no mark for as long as an unused
// session of a host lives. A client that crashed did not end them.
func (s Store) cleanHookSessions() error {
	var failed []error
	for folder, life := range map[string]time.Duration{hookCallsFolder: keepFetch, hookSessionsFolder: SessionLife} {
		entries, err := os.ReadDir(filepath.Join(s.dir, folder))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			failed = append(failed, err)
		}
		for _, entry := range entries {
			info, err := entry.Info()
			if err != nil || now().Sub(info.ModTime()) < life {
				continue // reason: another process can have removed it
			}
			failed = append(failed, removeAll(filepath.Join(s.dir, folder, entry.Name())))
		}
	}
	return errors.Join(failed...)
}
