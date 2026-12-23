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
	"github.com/valksor/beech/internal/store"
)

// Start is the last start of "beech mcp" that Beech saw for a profile.
type Start struct {
	Time    time.Time `json:"time"`
	Client  string    `json:"client_name"`
	Version string    `json:"client_version"`
}

func seenFile(home, id string) string { return filepath.Join(home, "seen", id+".json") }

// Record keeps the start, if config.json has the profile. Any other ID changes nothing.
func Record(id string, start Start) error {
	home, err := store.Open()
	if err != nil {
		return err
	}
	settings, _, err := config.Read(home.Dir())
	if err != nil {
		return err
	}
	// Only an ID that Beech computed matches, so no other text becomes a file name.
	if !slices.ContainsFunc(settings.Profiles, func(p config.Profile) bool { return p.ID() == id }) {
		return nil
	}
	path := seenFile(home.Dir(), id)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("make %s: %w", filepath.Dir(path), err)
	}
	return store.WriteJSON(path, start)
}

// State is what Beech knows about one profile.
type State struct {
	Client string `json:"client"`
	Folder string `json:"folder"`
	ID     string `json:"id"`
	File   string `json:"file"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
	// LastStart is nil when Beech has seen none.
	LastStart *Start `json:"last_start,omitempty"`
}

// Inspect reads the file of the client and the last start. It changes nothing.
// With an error, the state has all that could be read.
func Inspect(home string, profile config.Profile) (State, error) {
	state := State{Client: profile.Client, Folder: profile.Directory, ID: profile.ID()}
	var err error
	if state.File, err = file(profile); err != nil {
		return state, err
	}
	if state.Status, state.Detail, err = check(profile, state.File); err != nil {
		return state, err
	}
	path := seenFile(home, state.ID)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, fmt.Errorf("read %s: %w", path, err)
	}
	var seen Start
	if err := store.DecodeJSON(path, data, &seen); err != nil {
		return state, err
	}
	state.LastStart = &seen
	return state, nil
}
