package session

import (
	"errors"
	"path/filepath"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
)

const (
	// Env names the environment value that has the handle of a client.
	Env = "BEECH_SESSION"
	// None is the value that means no session, for a host that must always set one.
	None = "none"
)

var errElsewhere = errors.New("the session of this handle is for another directory")

// Bind gives the caller, whose project directory is its own, the session of --session and BEECH_SESSION. A nil value
// was not given.
func Bind(caller catalog.Caller, flag, env *string) catalog.Caller {
	handle, err := chosen(flag, env)
	switch {
	case err != nil:
		refused := catalog.Session{
			Given: true, Err: err, DenyFailures: strict(flag, env), Maximum: refusedMaximum(flag, env),
		}
		caller.Session = func() catalog.Session { return refused }
	case handle != "":
		directory := caller.Dir
		if caller.DirErr != nil {
			directory = ""
		}
		caller.Session = func() catalog.Session { return Read(handle, directory) }
		if home, err := store.Open(); err == nil { // reason: Read reports the same problem
			caller.SessionFile = filepath.Join(Folder(home, handle), store.SessionFile)
		}
	}
	return caller
}

// chosen is the handle of the two values, or nothing without a session. An error means that the caller gets nothing.
func chosen(flag, env *string) (string, error) {
	switch {
	case flag != nil && *flag == "" || env != nil && *env == "":
		return "", errors.New("the session handle is empty: give a handle or \"none\", or remove --session and " + Env)
	case flag != nil && env != nil && *flag != *env:
		return "", errors.New("--session and " + Env + " differ: use one value")
	}
	value := flag
	if value == nil {
		value = env
	}
	if value == nil || *value == None {
		return "", nil
	}
	return *value, nil
}

// strict reports whether a session of one of the values denies each failure.
func strict(values ...*string) bool {
	return anyFits(func(s Session) bool { return s.HookFailure == DenyFailures }, values...)
}

// anyFits reports whether fits holds for the session of one of the values. One that cannot be read counts.
func anyFits(fits func(Session) bool, values ...*string) bool {
	home, err := store.Open()
	if err != nil {
		return true
	}
	for _, value := range values {
		if value == nil {
			continue
		}
		content, err := Load(Folder(home, *value))
		if err == nil && fits(content) || err != nil && !errors.Is(err, ErrUnknown) {
			return true
		}
	}
	return false
}

// Read is what the handle gives a caller in the directory now, and records the use.
func Read(handle, directory string) catalog.Session {
	result := catalog.Session{Given: true}
	home, err := store.Open()
	if err != nil {
		result.Err, result.Maximum = err, unreadable(err)
		return result
	}
	folder := Folder(home, handle)
	content, err := Load(folder)
	if err != nil {
		// A session that cannot be read can be a strict one.
		result.Err, result.DenyFailures, result.Maximum = err, !errors.Is(err, ErrUnknown), unreadable(err)
		return result
	}
	// Before the end of the session is looked at, so that an ended one keeps both.
	result.DenyFailures, result.Maximum = content.HookFailure == DenyFailures, content.Maximum()
	if result.Err = content.Over(folder); result.Err != nil {
		return result
	}
	if content, result.Err = Inherit(home, content); result.Err != nil {
		return result
	}
	if !holds(content.Directory, directory) {
		result.Err = errElsewhere
		return result
	}
	result.ID, result.Role, result.Off = content.ID, content.Role, content.Off
	result.Person, result.Events, result.Tools = content.Person, content.Events, content.Tools
	result.Commands, result.Helper = content.Commands, content.Helper
	result.Agents, result.ReadOnly = content.Agents, content.ReadOnly
	result.Folder = folder
	Used(folder)
	return result
}

// holds reports whether directory is the project, below it, or so in a worktree of it.
func holds(project, directory string) bool {
	if directory == "" {
		return false
	}
	location, err := scope.Locate(directory)
	if err != nil {
		return false
	}
	return catalog.Contains(project, location.Dir) ||
		location.MainDir != "" && catalog.Contains(project, location.MainDir)
}

// Later is what an async hook that was queued gets of its session: the ID that it was queued with, and what is off
// now. An end of the session does not stop such a hook, because it often saves a summary.
func Later(folder, id string) catalog.Session {
	result := catalog.Session{Given: true, ID: id}
	// reason: without the files nothing more is off
	content, _ := Load(folder)
	if home, err := store.Open(); err == nil {
		content, _ = Inherit(home, content) // reason: an end of a parent does not stop such a hook either
	}
	result.Off = content.Off
	return result
}
