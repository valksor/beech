package manage

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/secrets"
)

// OptionBinding is where the store of values keeps a sensitive option.
func OptionBinding(source, pkg, key string) secrets.Binding {
	return secrets.Binding{Source: source, Package: pkg, Variable: key, Option: true}
}

func declaredOption(found Installed, key string) (pkgformat.Option, error) {
	var keys []string
	for _, option := range pkgformat.Options(found.Pkg) {
		if option.Key == key {
			if option.Broken != "" {
				return option, fmt.Errorf("the option %s of %s cannot be set: %s", key, found.Key(), option.Broken)
			}
			return option, nil
		}
		keys = append(keys, option.Key)
	}
	has := "none"
	if len(keys) > 0 {
		has = strings.Join(keys, ", ")
	}
	return pkgformat.Option{}, fmt.Errorf("%s has no option %q. Its options: %s", found.Key(), key, has)
}

// SetOption shows what asks for a value. The answer has the value, and a sensitive one goes to the credential store.
func (m Manager) SetOption(ctx context.Context, name, key string) (*Change, error) {
	return repeatable(ctx, func(context.Context) (*Change, error) { return m.option(name, key) })
}

func (m Manager) option(name, key string) (*Change, error) {
	home := m.Home
	settings, before, err := config.Read(home.Dir())
	if err != nil {
		return nil, err
	}
	found, err := FindPackage(home, name)
	if err != nil {
		return nil, err
	}
	option, err := declaredOption(found, key)
	if err != nil {
		return nil, err
	}
	var lines Lines
	line(&lines, "The option %s of %s, source %s", key, found.Key(), found.Source)
	for _, text := range []string{option.Title, option.Description} {
		if text != "" {
			line(&lines, "  %s", text)
		}
	}
	for _, limit := range option.Limits() {
		line(&lines, "  %s", limit)
	}
	if option.Multiple {
		line(&lines, "  Write a comma between the values, or a JSON array if a value has a comma.")
	}
	input := InputValue
	if option.Sensitive {
		line(&lines, "  The servers, hooks and programs of this package get the value, and no text does.")
		input = InputSecret
	} else {
		line(&lines, "  The texts, servers, hooks and programs of this package get the value.")
	}
	binding := OptionBinding(found.Source, found.Pkg.Name, key)
	entries, err := secrets.Open(home, "").Entries()
	if err != nil {
		return nil, err
	}
	entries = slices.DeleteFunc(entries, func(e secrets.Entry) bool { return e.Binding != binding })
	return &Change{
		Preview: Preview{Lines: lines, Input: input},
		basis:   append(entryBasis(entries), string(before), found.Source),
		apply: func(ctx context.Context, answer Answer) (Report, error) {
			var done Report
			value, err := CheckValue(answer.Value)
			if err != nil {
				return done, err
			}
			if err := option.Check(value); err != nil {
				return done, err
			}
			value = option.Each(value, func(one string) string { return one })
			// The other place of a value is emptied, for an option that changed from or to sensitive.
			values := secrets.Open(home, settings.SecretStore)
			plain := &value
			if option.Sensitive {
				if err := values.Set(ctx, binding, value, ""); err != nil {
					return done, err
				}
				plain = nil
			} else if err := values.Remove(ctx, func(b secrets.Binding) bool { return b == binding }); err != nil {
				return done, err
			}
			if plain != nil || settings.OptionsOf(found.Key(), found.Source) != nil {
				next := settings.WithOption(found.Key(), found.Source, key, plain)
				if err := config.Write(ctx, home, before, next); err != nil {
					return done, err
				}
			}
			line(&done.Lines, "Set the option %s.", key)
			return done, nil
		},
	}, nil
}

// RemoveOption removes a stored value, also one that the package does not ask for any more.
func (m Manager) RemoveOption(ctx context.Context, name, key string) (*Change, error) {
	return repeatable(ctx, func(context.Context) (*Change, error) { return m.noOption(name, key) })
}

func (m Manager) noOption(name, key string) (*Change, error) {
	home := m.Home
	settings, before, err := config.Read(home.Dir())
	if err != nil {
		return nil, err
	}
	entries, err := secrets.Open(home, "").Entries()
	if err != nil {
		return nil, err
	}
	pkg, market, qualified := strings.Cut(name, "@")
	address := ""
	if qualified {
		source, err := home.Source(market)
		if err != nil {
			return nil, err
		}
		address = source.Address
	}
	var plain []string
	sources := map[string]bool{}
	for _, text := range slices.Sorted(maps.Keys(settings.Options)) {
		ref, err := config.ParseRef(text)
		if err != nil || ref.Package != pkg || qualified && ref.Marketplace != market {
			continue
		}
		if _, ok := settings.Options[text].Values[key]; ok {
			plain = append(plain, text)
			sources[settings.Options[text].Source] = true
		}
	}
	entries = slices.DeleteFunc(entries, func(e secrets.Entry) bool {
		return !e.Option || e.Package != pkg || e.Variable != key || qualified && e.Source != address
	})
	for _, entry := range entries {
		sources[entry.Source] = true
	}
	switch {
	case len(sources) == 0:
		return nil, fmt.Errorf("no value of the option %q is stored for that: \"beech option list\" shows the values", key)
	case len(sources) > 1:
		return nil, fmt.Errorf("the packages of %s all have such a value. Give <package>@<marketplace>",
			strings.Join(slices.Sorted(maps.Keys(sources)), " and "))
	}
	var lines Lines
	line(&lines, "The option %s of %s, source %s", key, name, slices.Collect(maps.Keys(sources))[0])
	return &Change{
		Preview: Preview{Lines: lines, Question: "Type yes to remove the stored value: "},
		basis:   append(entryBasis(entries), string(before)),
		apply: func(ctx context.Context, _ Answer) (Report, error) {
			var done Report
			if len(plain) > 0 {
				next := settings
				for _, text := range plain {
					next = next.WithOption(text, next.Options[text].Source, key, nil)
				}
				if err := config.Write(ctx, home, before, next); err != nil {
					return done, err
				}
			}
			if err := RemoveValues(ctx, home, entries); err != nil {
				return done, err
			}
			line(&done.Lines, "Removed the value of the option %s.", key)
			return done, nil
		},
	}, nil
}
