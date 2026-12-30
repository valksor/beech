package connect

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/store"
)

// Start is the last start of "beech mcp" that Beech saw for a profile.
type Start struct {
	Time    time.Time `json:"time"`
	Client  string    `json:"client_name"`
	Version string    `json:"client_version"`
}

func seenFile(home, id string) string { return filepath.Join(home, "seen", id+".json") }

// HookRun is the last run of "beech hook" that Beech saw for a profile.
type HookRun struct {
	Time  time.Time `json:"time"`
	Event string    `json:"event"`
	// Failure is the last one of any run, so that a later run does not hide it.
	Failure *HookFailure `json:"last_failure,omitzero"`
}

// HookFailure is a hook that failed.
type HookFailure struct {
	Time    time.Time `json:"time"`
	Event   string    `json:"event"`
	Package string    `json:"package"`
	Hook    string    `json:"hook"`
	Reason  string    `json:"reason"`
}

func hookRunFile(home, id string) string { return filepath.Join(home, "seen", id+".hook.json") }

// Record keeps the start, if config.json has the profile. Any other ID changes nothing.
func Record(id string, start Start) error {
	home, ok, err := known(id)
	if err != nil || !ok {
		return err
	}
	return write(seenFile(home, id), start)
}

// RecordHook keeps a run of "beech hook" of a profile, as Record does for a start.
func RecordHook(id, event string, failed *hooks.Failure) error {
	home, ok, err := known(id)
	if err != nil || !ok {
		return err
	}
	path := hookRunFile(home, id)
	run := HookRun{Time: time.Now().UTC(), Event: event}
	if failed != nil {
		run.Failure = &HookFailure{run.Time, event, failed.Package, failed.Hook, failed.Reason}
	} else {
		var before HookRun
		if err := store.ReadJSON(path, &before); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		run.Failure = before.Failure
	}
	return write(path, run)
}

// known reports whether config.json has the profile, and returns the home folder.
func known(id string) (string, bool, error) {
	home, err := store.Open()
	if err != nil {
		return "", false, err
	}
	settings, _, err := config.Read(home.Dir())
	if err != nil {
		return "", false, err
	}
	// Only an ID that Beech computed matches, so no other text becomes a file name.
	found := slices.ContainsFunc(settings.Profiles, func(p config.Profile) bool { return p.ID() == id })
	return home.Dir(), found, nil
}

func write(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("make %s: %w", filepath.Dir(path), err)
	}
	return store.WriteJSON(path, value)
}

// State is what Beech knows about one profile.
type State struct {
	Client string `json:"client"`
	Folder string `json:"folder"`
	ID     string `json:"id"`
	File   string `json:"file"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
	// LastStart is nil when Beech has seen none, and LastHook too.
	LastStart *Start `json:"last_start,omitempty"`
	HookState
	WrapperState
	LastHook *HookRun `json:"last_hook,omitempty"`
}

// PersonPrompts reports whether a person can start the person-only commands in the profile with the ID: it is one of
// Claude Code, and its hook entry runs their hooks. entry reports the MCP entry too, which can come from a host.
func PersonPrompts(home, id string) (hooked, entry bool) {
	// reason: a broken file leaves the last valid copy, and without a profile there is nothing to offer
	settings, _ := config.Load(home)
	i := slices.IndexFunc(settings.Profiles, func(p config.Profile) bool { return p.ID() == id })
	if i < 0 || settings.Profiles[i].Client != config.ClientClaude {
		return false, false
	}
	// reason: what cannot be read does not count
	state, _ := Inspect(home, settings.Profiles[i])
	hooked = state.HookStatus != "" && state.NotEnforced("UserPromptExpansion") == ""
	return hooked, state.Status == Present || state.Status == Host
}

// Inspect reads the files of the client, the last start and the last hook run. It changes nothing.
// With an error, the state has all that could be read.
func Inspect(home string, profile config.Profile) (State, error) {
	return InspectIn(home, profile, "")
}

// InspectIn also checks the OpenCode configuration files used in directory.
func InspectIn(home string, profile config.Profile, directory string) (State, error) {
	state := State{Client: profile.Client, Folder: profile.Directory, ID: profile.ID()}
	var err error
	if state.File, err = file(profile); err != nil {
		return state, err
	}
	if state.Status, state.Detail, err = check(profile, state.File); err != nil {
		return state, err
	}
	if state.HookState, err = inspectHooks(profile, directory); err != nil {
		return state, err
	}
	if state.WrapperState, err = inspectWrapper(home, profile); err != nil {
		return state, err
	}
	var seen Start
	var ran HookRun
	startErr := store.ReadJSON(seenFile(home, state.ID), &seen)
	if startErr == nil {
		state.LastStart = &seen
	}
	hookErr := store.ReadJSON(hookRunFile(home, state.ID), &ran)
	if hookErr == nil {
		state.LastHook = &ran
	}
	for _, failed := range []*error{&startErr, &hookErr} {
		if errors.Is(*failed, fs.ErrNotExist) {
			*failed = nil
		}
	}
	return state, errors.Join(startErr, hookErr)
}
