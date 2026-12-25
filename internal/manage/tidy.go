package manage

import (
	"errors"
	"slices"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/mirror"
	"github.com/valksor/beech/internal/store"
)

// Tidy is the part of the cleanup that the store does not know: the mirrored homes and the shell wrapper.
func Tidy(home store.Store) error {
	err := mirror.Cleanup(home.Dir())
	// reason: Load also writes the valid copy, and a refused change must leave each file as it is
	settings, _, _ := config.Read(home.Dir())
	if slices.ContainsFunc(settings.Profiles, func(p config.Profile) bool { return p.Client == config.ClientClaude }) {
		err = errors.Join(err, connect.WriteWrapper(home.Dir()))
	}
	return err
}
