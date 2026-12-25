package manage

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/store"
)

// AddProgram declares a program of the package as read-only, or changes the declaration. It reads the command, the
// arguments and the description of declared.
func (m Manager) AddProgram(ctx context.Context, name, pkgName string, declared config.Program) (*Change, error) {
	if err := store.CheckProgramName(name); err != nil {
		return nil, err
	}
	return m.Config(ctx, func(settings *config.Config) (Edit, error) {
		view := catalog.Resolve(m.Caller)
		key, pkg, err := view.Declarable(pkgName)
		if err != nil {
			for _, problem := range view.Problems {
				err = errors.Join(err, errors.New(problem))
			}
			return Edit{}, err
		}
		next := declared
		next.Package, next.Source = key, pkg.Source
		// The gate of the run tool, so that what it refuses cannot be declared.
		found, err := catalog.ProgramOf(pkg, next.Command)
		if err != nil {
			return Edit{}, err
		}
		result := Edit{Title: "program " + name + ", reference " + next.Ref(name), New: next}
		for other := range settings.Programs {
			if other != name && strings.EqualFold(other, name) {
				return result, fmt.Errorf("the name %q is taken: %q is a program that you declared", name, other)
			}
		}
		if old, ok := settings.Programs[name]; ok {
			result.Old = old
		}
		result.Notes = ProgramNotes(found, next.Arguments)
		if settings.Programs == nil {
			settings.Programs = map[string]config.Program{}
		}
		settings.Programs[name] = next
		return result, nil
	})
}

// ProgramNotes say what a person approves with a declared program.
func ProgramNotes(command []string, arguments bool) []string {
	notes := []string{
		"It starts: " + catalog.ShellLine(command),
		"An agent can run it without a question, outside the sandbox of its client, also with a role that may not write.",
		"An update of the package can change what it does.",
		"It gets the values that you store for the scripts of the package, and its output can show them to an agent.",
	}
	if arguments {
		notes = append(notes, "An agent can add any argument, also one that makes the program write.")
	}
	return notes
}

// RemoveProgram takes a declared program out of config.json and of the rules and roles that name it.
func (m Manager) RemoveProgram(ctx context.Context, name string) (*Change, error) {
	return repeatable(ctx, func(context.Context) (*Change, error) {
		home := m.Home
		settings, before, err := config.Read(home.Dir())
		if err != nil {
			return nil, err
		}
		declared, ok := settings.Programs[name]
		if !ok {
			for other := range settings.Programs {
				if strings.EqualFold(other, name) {
					return nil, fmt.Errorf("%q is written %s", name, other)
				}
			}
			return nil, fmt.Errorf("no program that you declared has the name %q: \"beech program list\" shows them", name)
		}
		fits := func(ref config.Ref) bool { return ref.Kind == config.KindProgram && ref.Name == name }
		var lines Lines
		line(&lines, "Program %s, reference %s", name, declared.Ref(name))
		line(&lines, "  its declaration in config.json")
		for _, mention := range settings.Mentions(fits) {
			line(&lines, "  %s loses %s", mention.Where(), strings.Join(mention.Refs, ", "))
		}
		return &Change{
			Preview: Preview{Lines: lines, Question: "Type yes to remove the program: "},
			basis:   []string{string(before)},
			apply: func(ctx context.Context, _ Answer) (Report, error) {
				var done Report
				if err := config.Write(ctx, home, before, settings.Without(fits)); err != nil {
					return done, err
				}
				line(&done.Lines, "Removed the program %s.", name)
				return done, nil
			},
		}, nil
	})
}
