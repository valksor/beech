package store

import (
	"encoding/json/v2"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// The folder of one session of a host has its content, the time of its last use and a lock.
const (
	sessionsFolder = "sessions"
	SessionFile    = "session.json"
	SessionUsed    = "used"
	SessionLock    = "lock"
	// SessionCalls is the folder of the tool calls that two senders share.
	SessionCalls = "calls"
	// SessionLife is how long a session lives after its last use, and how long its folder stays after its end.
	SessionLife = 30 * 24 * time.Hour
)

// SessionDir is the folder of the session with the ID. It makes nothing.
func (s Store) SessionDir(id string) string { return filepath.Join(s.dir, sessionsFolder, id) }

// SessionDirs are the folders of all sessions.
func (s Store) SessionDirs() ([]string, error) {
	dir := filepath.Join(s.dir, sessionsFolder)
	names, err := folders(dir)
	result := make([]string, len(names))
	for i, name := range names {
		result[i] = filepath.Join(dir, name)
	}
	return result, err
}

// SessionOver says when the session in the folder ended, or ends without another use. A folder that does not say
// that gives an error.
func SessionOver(dir string) (time.Time, error) {
	var content struct {
		Created time.Time `json:"created"`
		Ended   time.Time `json:"ended"`
	}
	data, err := os.ReadFile(filepath.Join(dir, SessionFile))
	if err == nil {
		err = json.Unmarshal(data, &content)
	}
	if err != nil || !content.Ended.IsZero() {
		return content.Ended, err
	}
	used, err := os.Stat(filepath.Join(dir, SessionUsed))
	if errors.Is(err, fs.ErrNotExist) {
		return content.Created.Add(SessionLife), nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return used.ModTime().Add(SessionLife), nil
}

// cleanSessions removes the sessions that ended long ago, what a crash left of a new one, and the answers of tool calls
// that are too old to count, because they have texts of hooks.
func (s Store) cleanSessions() error {
	dirs, err := s.SessionDirs()
	if err != nil {
		return err
	}
	var failed []error
	for _, dir := range dirs {
		over, err := SessionOver(dir)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			info, statErr := os.Stat(dir)
			if statErr == nil && now().Sub(info.ModTime()) >= keepFetch {
				failed = append(failed, removeAll(dir))
			}
		case err != nil: // reason: a file that cannot be read stays, so that a person can see it
		case now().Sub(over) >= SessionLife:
			failed = append(failed, removeAll(dir))
		default:
			calls := filepath.Join(dir, SessionCalls)
			// The time of the folder is that of its newest answer.
			if info, err := os.Stat(calls); err == nil && now().Sub(info.ModTime()) >= keepFetch {
				failed = append(failed, removeAll(calls))
			}
		}
	}
	return errors.Join(failed...)
}
