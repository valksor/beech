package manage

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
)

// RemoveSource removes a marketplace, its snapshots, its data and its stored values.
func (m Manager) RemoveSource(ctx context.Context, name string) (*Change, error) {
	return repeatable(ctx, func(context.Context) (*Change, error) { return m.removal(name) })
}

func (m Manager) removal(name string) (*Change, error) {
	home := m.Home
	source, err := home.Source(name)
	if err != nil {
		return nil, err
	}
	sources, err := home.Sources()
	if err != nil {
		return nil, err
	}
	var lines Lines
	line(&lines, "Marketplace %s, source %s", name, source.Address)
	// A damaged snapshot must not keep the source.
	if snapshot, err := home.Snapshot(name, source); err != nil {
		line(&lines, "problem: its packages cannot be listed: %v", err)
	} else {
		for _, pkg := range snapshot.Marketplace.Packages {
			line(&lines, "  package %s@%s", pkg.Name, name)
		}
	}
	data, err := home.DataFolders(name)
	if err != nil {
		line(&lines, "problem: %v", err)
	}
	PrintData(&lines, data)
	values, err := GoneValues(home, sources, name, "")
	if err != nil {
		line(&lines, "problem: its stored values cannot be listed, and they stay: %v", err)
	}
	PrintValues(&lines, values)
	fits := func(ref config.Ref) bool { return ref.Marketplace == name }
	lists := SavedFiles(&lines, home, fits)
	PrintLists(&lines, lists)
	settings, before, err := config.Read(home.Dir())
	if err != nil {
		line(&lines, "problem: config.json cannot be read, so the programs that you declared stay: %v", err)
	}
	programs := DeclaredPrograms(settings, fits)
	PrintPrograms(&lines, programs)
	options := OptionPackages(settings, fits)
	PrintOptions(&lines, options)
	for _, mention := range configured(&lines, home).Mentions(fits) {
		line(&lines, "  %s names %s", mention.Where(), strings.Join(mention.Refs, ", "))
	}
	for _, other := range slices.Sorted(maps.Keys(sources)) {
		if other == name {
			continue
		}
		snapshot, err := home.Snapshot(other, sources[other])
		if err != nil {
			line(&lines, "problem: %v", err)
			continue
		}
		for _, pkg := range snapshot.Marketplace.Packages {
			for _, dependency := range pkg.Dependencies {
				if dependency.Marketplace == name {
					line(&lines, "  %s@%s needs %s", pkg.Name, other, dependencyName(dependency))
				}
			}
		}
	}
	line(&lines, "The rules and roles stay. They apply again if a marketplace with the name %s is added.", name)
	var quiet Lines
	if approved := ApprovedServers(configured(&quiet, home), fits); len(approved) > 0 {
		line(&lines, "The approved read-only marks of its servers stay too, and count only for the source %s.", source.Address)
	}
	question := "Type yes to remove the marketplace, its snapshots and its data: "
	if len(values) > 0 {
		question = "Type yes to remove the marketplace, its snapshots, its data and its stored values: "
	}
	return &Change{
		Preview: Preview{Lines: lines, Question: question},
		basis:   append([]string{sourceBasis(source), string(before)}, entryBasis(values)...),
		apply: func(ctx context.Context, _ Answer) (Report, error) {
			var done Report
			// Before the source, so that no declaration comes back if the same source is added again.
			if len(programs)+len(options) > 0 {
				next := settings
				next.Programs, next.Options = maps.Clone(next.Programs), maps.Clone(next.Options)
				for _, program := range programs {
					delete(next.Programs, program)
				}
				for _, key := range options {
					delete(next.Options, key)
				}
				if err := config.Write(ctx, home, before, next); err != nil {
					return done, err
				}
			}
			err := home.RemoveSource(ctx, name, source)
			err = errors.Join(err, dropValues(ctx, home, name, values, lists))
			// Also after a failure, because it removes only what state.json does not name.
			m.cleanup(ctx, &done)
			if err != nil {
				return done, err
			}
			line(&done.After, "Removed the marketplace %s.", name)
			return done, nil
		},
	}, nil
}
