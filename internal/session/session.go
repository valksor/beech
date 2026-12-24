// Package session keeps the sessions of hosts, and says what a caller with a handle gets.
package session

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/store"
)

const (
	handlePrefix = "bs_"
	keyPrefix    = "bk_"
	version      = 1
	// useStep is how often a use is written at most.
	useStep = time.Hour
)

// DenyFailures is the "hook_failure" that makes each failure of a hook that can stop an action a deny.
const DenyFailures = "deny"

// A test sets it.
var now = time.Now

var (
	// ErrUnknown says that no session has the handle. No error of this package has a handle or a key in it.
	ErrUnknown = errors.New("no session has this handle: ask the host for a new one")
	ErrEnded   = errors.New("the session of this handle has ended")
	ErrExpired = errors.New("the session of this handle was not used for 30 days, so it has ended")
)

// Session is the content of session.json. It has no handle and no key.
type Session struct {
	Version int `json:"version"`
	// KeyDigest is the SHA-256 of the host key.
	KeyDigest string `json:"key_sha256"`
	// Directory is the project directory, resolved.
	Directory string `json:"directory"`
	Role      string `json:"role,omitzero"`
	// ID is the session ID of the host.
	ID string `json:"session_id,omitzero"`
	// Client selects the tool names of the host, and Profile is the ID of a client profile.
	Client      string   `json:"client,omitzero"`
	Profile     string   `json:"profile,omitzero"`
	ClientHooks bool     `json:"client_hooks,omitzero"`
	Events      []string `json:"events,omitzero"`
	Tools       []string `json:"tools,omitzero"`
	// Person means that the host can ask a person, and Commands that a person can type commands in it.
	Person   bool   `json:"person,omitzero"`
	Commands bool   `json:"commands,omitzero"`
	Helper   string `json:"helper,omitzero"`
	// Off are references of what is off for this session.
	Off         []string `json:"off,omitzero"`
	HookFailure string   `json:"hook_failure,omitzero"`
	// Sandbox is "required" or empty, and MaxGrants the largest grant that counts with it.
	Sandbox   string       `json:"sandbox,omitzero"`
	MaxGrants config.Grant `json:"max_grants,omitzero"`
	Created   time.Time    `json:"created"`
	Ended     time.Time    `json:"ended,omitzero"`
	// Parent is the name of the folder of the session of which this one is a child, so that no handle is stored.
	Parent   string `json:"parent,omitzero"`
	Agent    string `json:"agent,omitzero"`
	ReadOnly bool   `json:"read_only,omitzero"`
	// Agents are those of a child and of its parents, the first parent first, as Inherit gives them.
	Agents []string `json:"-"`
}

func digest(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// Folder is where the session of the handle is stored, whether there is one or not.
func Folder(home store.Store, handle string) string { return home.SessionDir(digest(handle)[:32]) }

// New stores a session, and returns its handle, its host key and its folder. Only the digests of both are stored.
func New(home store.Store, content Session) (handle, key, folder string, err error) {
	handle, key = handlePrefix+rand.Text(), keyPrefix+rand.Text()
	folder = Folder(home, handle)
	content.Version, content.KeyDigest, content.Created = version, digest(key), now().UTC()
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return "", "", "", fmt.Errorf("make the folder of the session: %w", err)
	}
	if err := store.WriteJSON(filepath.Join(folder, store.SessionFile), content); err != nil {
		return "", "", "", err
	}
	return handle, key, folder, nil
}

// Load reads the session in the folder, also one that has ended.
func Load(folder string) (Session, error) {
	var result Session
	file := filepath.Join(folder, store.SessionFile)
	err := store.ReadJSON(file, &result)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Session{}, ErrUnknown
	case err != nil:
		return Session{}, fmt.Errorf("read the session: %w", err)
	case result.Version != version:
		return Session{}, fmt.Errorf("%s: \"version\" is %d, and this Beech reads %d", file, result.Version, version)
	}
	return result, nil
}

// HasKey compares in constant time.
func (s Session) HasKey(key string) bool {
	return subtle.ConstantTimeCompare([]byte(s.KeyDigest), []byte(digest(key))) == 1
}

// Over says why the session in the folder gives nothing any more, or nil.
func (s Session) Over(folder string) error {
	if !s.Ended.IsZero() {
		return ErrEnded
	}
	last := s.Created
	if used, err := os.Stat(filepath.Join(folder, store.SessionUsed)); err == nil {
		last = used.ModTime()
	}
	if now().Sub(last) >= store.SessionLife {
		return ErrExpired
	}
	return nil
}

// Change reads the session, lets change edit it and writes it, under the lock of the session. An error of change
// writes nothing.
func Change(ctx context.Context, folder string, change func(*Session) error) (err error) {
	unlock, err := store.Flock(ctx, filepath.Join(folder, store.SessionLock))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	content, err := Load(folder)
	if err != nil {
		return err
	}
	if err := change(&content); err != nil {
		return err
	}
	return store.WriteJSON(filepath.Join(folder, store.SessionFile), content)
}

// End ends the session. A session that has ended keeps the time of its end.
func End(ctx context.Context, folder string) error {
	return Change(ctx, folder, func(s *Session) error {
		if s.Ended.IsZero() {
			s.Ended = now().UTC()
		}
		return nil
	})
}

// Used records a use, at most once per hour.
func Used(folder string) {
	file, at := filepath.Join(folder, store.SessionUsed), now()
	if found, err := os.Stat(file); err == nil && at.Sub(found.ModTime()) < useStep {
		return
	}
	// reason: a sandbox can keep the folder read-only, and the session works without the record
	if os.WriteFile(file, nil, 0o600) == nil {
		_ = os.Chtimes(file, at, at)
	}
}

// Open counts the sessions that have not ended. With an error, the count can be too small.
func Open(home store.Store) (int, error) {
	folders, err := home.SessionDirs()
	if err != nil {
		return 0, err
	}
	count := 0
	var failed []error
	for _, folder := range folders {
		content, err := Load(folder)
		switch {
		case errors.Is(err, ErrUnknown): // reason: a folder that is being made has no file yet
		case err != nil:
			failed = append(failed, err)
		case content.Over(folder) == nil:
			count++
		}
	}
	return count, errors.Join(failed...)
}
