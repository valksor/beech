package manage

import (
	"errors"
	"slices"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/mirror"
	"github.com/valksor/beech/internal/store"
)

// Tidy is the part of the cleanup that the store does not know: the mirrored homes, the shell wrapper and the bridge of
// OpenCode.
func Tidy(home store.Store) error {
	err := mirror.Cleanup(home.Dir())
	// reason: Load also writes the valid copy, and a refused change must leave each file as it is
	settings, _, _ := config.Read(home.Dir())
	for client, write := range map[string]func(string) error{
		config.ClientClaude: connect.WriteWrapper, config.ClientOpenCode: connect.WriteBridge,
	} {
		if slices.ContainsFunc(settings.Profiles, func(p config.Profile) bool { return p.Client == client }) {
			err = errors.Join(err, write(home.Dir()))
		}
	}
	return err
}
