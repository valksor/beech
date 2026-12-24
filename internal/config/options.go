package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/pkgformat"
)

// Options are the userConfig values of one package that are no secret.
type Options struct {
	// Source is the address of the marketplace. Another source with the same name gets nothing of this.
	Source string            `json:"source"`
	Values map[string]string `json:"values"`
}

// OptionsOf are the values of the package "<package>@<marketplace>" of that source.
func (c Config) OptionsOf(key, source string) map[string]string {
	if found := c.Options[key]; found.Source == source {
		return found.Values
	}
	return nil
}

// WithOption is a copy of the configuration with one value. A nil value removes it. The values of another source of the
// same name are dropped.
func (c Config) WithOption(key, source, option string, value *string) Config {
	c.Options = maps.Clone(c.Options)
	entry := c.Options[key]
	entry.Values = maps.Clone(entry.Values)
	if entry.Source != source {
		if value == nil {
			return c
		}
		entry = Options{Source: source}
	}
	if value == nil {
		delete(entry.Values, option)
	} else {
		if entry.Values == nil {
			entry.Values = map[string]string{}
		}
		entry.Values[option] = *value
	}
	if c.Options == nil {
		c.Options = map[string]Options{}
	}
	if len(entry.Values) == 0 {
		delete(c.Options, key)
		return c
	}
	c.Options[key] = entry
	return c
}

func checkOptions(options map[string]Options) error {
	for _, text := range slices.Sorted(maps.Keys(options)) {
		key, entry := "options."+text, options[text]
		ref, err := ParseRef(text)
		switch {
		case err != nil || ref.Own() || ref.Kind != "":
			return fmt.Errorf("%q: %q is not <package>@<marketplace>", key, text)
		case entry.Source == "":
			return fmt.Errorf("%q is missing", key+".source")
		}
		for _, name := range slices.Sorted(maps.Keys(entry.Values)) {
			var failed error
			if !pkgformat.ValidOptionKey(name) {
				failed = errors.New("the key is not a name of an option")
			} else if strings.ContainsRune(entry.Values[name], 0) {
				failed = errors.New("the value has a NUL byte")
			}
			if failed != nil {
				return fmt.Errorf("%q: %w", key+".values."+name, failed)
			}
		}
	}
	return nil
}
