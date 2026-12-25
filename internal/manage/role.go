package manage

import (
	"context"
	"fmt"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
)

// SetRole makes or replaces a role.
func (m Manager) SetRole(ctx context.Context, name string, role config.Role) (*Change, error) {
	return m.Config(ctx, func(settings *config.Config) (Edit, error) {
		result := Edit{Title: "role " + name, New: role}
		if old, exists := settings.Roles[name]; exists {
			result.Old, result.Notes = old, widerNotes(old, role)
		}
		// Without a default role, no role other than "default" means an empty list.
		if name != scope.DefaultRole && len(settings.Roles) == 0 {
			result.Offer = "A caller with no role now gets all that the directory rules allow.\n" +
				"Type yes to give it nothing: this adds a role \"default\" with no entries: "
			result.Take = func() { settings.Roles[scope.DefaultRole] = config.Role{} }
		}
		if settings.Roles == nil {
			settings.Roles = map[string]config.Role{}
		}
		settings.Roles[name] = role
		return result, nil
	})
}

// RemoveRole removes a role.
func (m Manager) RemoveRole(ctx context.Context, name string) (*Change, error) {
	return m.Config(ctx, func(settings *config.Config) (Edit, error) {
		result := Edit{Title: "role " + name}
		old, exists := settings.Roles[name]
		if !exists {
			return result, fmt.Errorf("no role has the name %q: \"beech role list\" shows the names", name)
		}
		result.Old = old
		delete(settings.Roles, name)
		if name == scope.DefaultRole {
			result.Notes = append(Lines{"Without a default role, a caller with no role gets all that the rules allow."},
				widerNotes(old, config.Role{All: true, Write: true})...)
		}
		return result, nil
	})
}

func widerNotes(old, next config.Role) Lines {
	wider := Wider(old, next)
	if len(wider) == 0 {
		return nil
	}
	return Lines{"Wider than before: " + strings.Join(wider, ", ")}
}
