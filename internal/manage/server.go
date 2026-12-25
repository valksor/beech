package manage

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/upstream"
)

// AddServer adds a server of a person, or replaces the declaration of one.
func (m Manager) AddServer(ctx context.Context, name string, declared jsontext.Value) (*Change, error) {
	declared = declared.Clone()
	if err := declared.Canonicalize(); err != nil {
		return nil, fmt.Errorf("the declaration is not valid JSON: %w", err)
	}
	if declared.Kind() != '{' {
		return nil, errors.New("the declaration is not a JSON object")
	}
	return m.Config(ctx, func(settings *config.Config) (Edit, error) { return m.serverEdit(settings, name, declared) })
}

func (m Manager) serverEdit(settings *config.Config, name string, declared jsontext.Value) (Edit, error) {
	home := m.Home
	result := Edit{Title: "server " + name + " that you added", New: servers.Shown(declared)}
	if err := home.CheckOwnServer(name); err != nil {
		return result, err
	}
	definition, err := servers.ReadOwn(catalog.OwnComponent(name, declared))
	if err != nil {
		return result, err
	}
	view := catalog.Resolve(m.Caller)
	ref := store.OwnRef(name)
	// gone are the saved tool lists of another declaration.
	var gone map[string]string
	var old jsontext.Value
	if _, exists := settings.OwnServers[name]; exists {
		if old, err = settings.Declaration(name); err != nil {
			return result, err
		}
		result.Old = servers.Shown(old)
	}
	result.Notes = Runs(home, name, definition)
	if !bytes.Equal(old, declared) {
		gone = SavedFiles(&result.Said, home, func(other config.Ref) bool { return other.Own() && other.Name == name })
		if marks, ok := settings.Servers[ref]; ok {
			result.Notes = append(result.Notes, "Its approved read-only marks go, because the declaration is another one: "+
				Named(marks.ReadOnly))
			delete(settings.Servers, ref)
		}
		if len(gone) > 0 {
			result.Notes = append(result.Notes, "Its saved tool list goes, because the declaration is another one.")
		}
	}
	values, err := ValueNotes(home, view, name, definition)
	if err != nil {
		return result, err
	}
	result.Notes = append(result.Notes, values...)
	if !slices.ContainsFunc(settings.Rules, func(r config.Rule) bool { return slices.Contains(r.Items, ref) }) {
		result.Notes = append(result.Notes, "No rule names it, so no agent gets it. To turn it on: "+
			"beech rule set <rule> (--dir <path> | --global) --item "+ref)
	}
	if settings.OwnServers == nil {
		settings.OwnServers = map[string]jsontext.Value{}
	}
	settings.OwnServers[name] = declared
	result.Before = func(ctx context.Context) error { return home.ReserveName(ctx, name) }
	result.After = func(context.Context) error {
		if err := upstream.RemoveFiles(gone); err != nil {
			return fmt.Errorf("the server is changed, but its saved tool list is not removed: %w", err)
		}
		return nil
	}
	return result, nil
}

// RemoveServer takes a server that a person added out of everything. Its name stays reserved.
func (m Manager) RemoveServer(ctx context.Context, name string) (*Change, error) {
	return repeatable(ctx, func(context.Context) (*Change, error) { return m.noServer(name) })
}

func (m Manager) noServer(name string) (*Change, error) {
	home := m.Home
	settings, before, err := config.Read(home.Dir())
	if err != nil {
		return nil, err
	}
	_, declared := settings.OwnServers[name]
	if !declared {
		if err := m.notRemovable(settings, name); err != nil {
			return nil, err
		}
	}
	ref := store.OwnRef(name)
	fits := func(other config.Ref) bool { return other.Own() && other.Name == name }
	mentions := settings.Mentions(fits)
	approved := ApprovedServers(settings, fits)
	var lines Lines
	lists := SavedFiles(&lines, home, fits)
	data, err := home.ServerData(name)
	if err != nil {
		line(&lines, "problem: %v", err)
	}
	entries, err := secrets.Open(home, "").Entries()
	if err != nil {
		line(&lines, "problem: its stored values cannot be listed, and they stay: %v", err)
	}
	values := slices.DeleteFunc(entries, func(e secrets.Entry) bool { return !e.Own() || e.Server != name })
	if !declared && len(mentions)+len(approved)+len(lists)+len(data)+len(values) == 0 {
		return nil, fmt.Errorf("no server that you added has the name %q: \"beech server list\" shows the servers", name)
	}

	line(&lines, "Server %s that you added", name)
	if declared {
		line(&lines, "  its declaration in config.json")
	}
	for _, mention := range mentions {
		line(&lines, "  %s loses %s", mention.Where(), strings.Join(mention.Refs, ", "))
	}
	PrintApproved(&lines, approved)
	PrintData(&lines, data)
	PrintValues(&lines, values)
	PrintLists(&lines, lists)
	line(&lines, "The name stays reserved, so no other server gets it.")
	return &Change{
		Preview: Preview{Lines: lines, Question: "Type yes to remove the server, its data and its stored values: "},
		basis:   append(entryBasis(values), string(before)),
		apply: func(ctx context.Context, _ Answer) (Report, error) {
			var done Report
			if declared || len(mentions)+len(approved) > 0 {
				next := settings.Without(fits)
				next.OwnServers = maps.Clone(next.OwnServers)
				delete(next.OwnServers, name)
				if err := config.Write(ctx, home, before, next); err != nil {
					return done, err
				}
			}
			var removal error
			if len(data) > 0 {
				removal = home.RemoveServerData(ctx, name)
			}
			if err := upstream.RemoveFiles(lists); err != nil {
				return done, fmt.Errorf("%s is changed, but the saved tool list is not removed: %w", ref, err)
			}
			if removal != nil {
				return done, fmt.Errorf("%s is changed, but its data is not removed: %w", ref, removal)
			}
			if err := RemoveValues(ctx, home, values); err != nil {
				return done, fmt.Errorf("%s is removed, but its stored values are not: %w", ref, err)
			}
			line(&done.Lines, "Removed %s.", ref)
			return done, nil
		},
	}, nil
}

// ApproveMarks starts the server, and shows its tools and the read-only marks that wait or are gone.
func (m Manager) ApproveMarks(ctx context.Context, name string) (*Change, error) {
	view := catalog.Resolve(m.Caller)
	server, err := view.Server(name, true)
	if err != nil {
		return nil, err
	}
	var said Lines
	tools, err := CheckServer(ctx, &said, view, server, true)
	if err != nil {
		// What the server printed helps a person to see why.
		return &Change{Preview: Preview{Lines: said, Nothing: true}}, err
	}
	ref := server.Ref()
	// The tools are those of one start of the server, so each look compares these with config.json of now.
	return repeatable(ctx, func(context.Context) (*Change, error) {
		settings, before, err := config.Read(m.Home.Dir())
		if err != nil {
			return nil, err
		}
		if _, waiting, lost := upstream.Marks(tools, settings.Approved(ref, server.Source)); len(waiting)+len(lost) == 0 {
			lines := slices.Clone(said)
			line(&lines, "No read-only mark waits for approval, and no approved one is gone: nothing to change.")
			return &Change{Preview: Preview{Lines: lines, Nothing: true}, basis: []string{string(before)}}, nil
		}
		return m.edit(func(settings *config.Config) (Edit, error) {
			old, exists := settings.Servers[ref]
			counted, waiting, lost := upstream.Marks(tools, settings.Approved(ref, server.Source))
			result := Edit{Title: "read-only marks of " + ref, Said: slices.Clone(said)}
			if exists {
				result.Old = old
			}
			result.Notes = Lines{fmt.Sprintf("New read-only marks: %s. Lost ones: %s.", Named(waiting), Named(lost))}
			next := config.Server{
				Source: server.Source, ReadOnly: slices.Compact(slices.Sorted(slices.Values(append(counted, waiting...)))),
			}
			if len(next.ReadOnly) == 0 {
				delete(settings.Servers, ref)
				return result, nil
			}
			if settings.Servers == nil {
				settings.Servers = map[string]config.Server{}
			}
			settings.Servers[ref], result.New = next, next
			return result, nil
		})
	})
}
