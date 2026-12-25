package manage

import (
	"context"
	"encoding/json/v2"
	"fmt"

	"github.com/valksor/beech/internal/config"
)

// Edit is one change of config.json. A nil Old or New means that there is none.
type Edit struct {
	Title    string
	Old, New any
	// Said are lines before the title, and Notes those after the two forms.
	Said, Notes Lines
	// Offer is a second question, and Take adds what a yes to it gives.
	Offer string
	Take  func()
	// Before runs after the yes and before the write, and After runs after the write.
	Before, After func(context.Context) error
}

// Config shows the old and the new form of what edit changes. edit changes the settings that it gets.
func (m Manager) Config(ctx context.Context, edit func(*config.Config) (Edit, error)) (*Change, error) {
	return repeatable(ctx, func(context.Context) (*Change, error) { return m.edit(edit) })
}

func (m Manager) edit(edit func(*config.Config) (Edit, error)) (*Change, error) {
	settings, before, err := config.Read(m.Home.Dir())
	if err != nil {
		return nil, err
	}
	edited, err := edit(&settings)
	if err != nil {
		return nil, err
	}
	if err := settings.Validate(); err != nil {
		return nil, err
	}
	lines := edited.Said
	line(&lines, "%s", edited.Title)
	for _, side := range []struct {
		label string
		value any
	}{{"old", edited.Old}, {"new", edited.New}} {
		text := []byte("(none)")
		if side.value != nil {
			if text, err = json.Marshal(side.value, json.Deterministic(true)); err != nil {
				return nil, fmt.Errorf("encode the %s form: %w", side.label, err)
			}
		}
		line(&lines, "  %s: %s", side.label, text)
	}
	lines = append(lines, edited.Notes...)
	// reason: the preview does not show all of an entry, such as the digests of an approval
	after, err := json.Marshal(settings, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("encode config.json: %w", err)
	}
	return &Change{
		Preview: Preview{Lines: lines, Question: "Type yes to make this change: ", Offer: edited.Offer},
		// A change of another part of config.json counts too, as for a command.
		basis: []string{string(before), string(after)},
		apply: func(ctx context.Context, answer Answer) (Report, error) {
			if answer.Yes && edited.Take != nil {
				edited.Take()
			}
			if edited.Before != nil {
				if err := edited.Before(ctx); err != nil {
					return Report{}, err
				}
			}
			if err := config.Write(ctx, m.Home, before, settings); err != nil {
				return Report{}, err
			}
			done := Report{Lines: Lines{"Changed config.json."}}
			if edited.After != nil {
				return done, edited.After(ctx)
			}
			return done, nil
		},
	}, nil
}
