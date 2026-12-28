package catalog

import (
	"fmt"
	"slices"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
)

// Option is a userConfig option of an installed package with what a person stored.
type Option struct {
	pkgformat.Option
	// Value is the plain value or the default. A stored sensitive value is only in the credential store.
	Value string
	// Set means that there is a stored value or a default.
	Set bool
}

// readOptions gives each package its options. The credential store is read only for a sensitive one.
func readOptions(packages map[string]installed, settings config.Config, home store.Store, problem func(error)) {
	var stored []secrets.Entry
	read := false
	for key, entry := range packages {
		values := settings.OptionsOf(key, entry.source)
		for _, declared := range pkgformat.Options(entry.pkg) {
			option := Option{Option: declared, Value: declared.Default, Set: declared.HasDefault}
			switch {
			case declared.Sensitive:
				if !read {
					var err error
					// No value is decrypted, so the keychain is not touched.
					if stored, err = secrets.Open(home, "").Entries(); err != nil {
						problem(err)
					}
					read = true
				}
				binding := secrets.Binding{Source: entry.source, Package: entry.pkg.Name, Variable: declared.Key, Option: true}
				option.Set = option.Set || slices.ContainsFunc(stored, func(e secrets.Entry) bool { return e.Binding == binding })
			default:
				if value, ok := values[declared.Key]; ok {
					option.Value, option.Set = value, true
				}
			}
			entry.options = append(entry.options, option)
		}
		packages[key] = entry
	}
}

// missing says why an option that something needs cannot be used, or nothing.
func missing(key string, option Option) string {
	switch {
	case !option.Required:
		return ""
	case option.Broken != "":
		return fmt.Sprintf("it needs the option %s, which cannot be used: %s", option.Key, option.Broken)
	case !option.Set:
		return fmt.Sprintf("it needs the option %s, which has no value: run: beech option set %s %s",
			option.Key, key, option.Key)
	}
	return ""
}

// lacks says why the options that a text names turn it off. A key that is not declared stays as it is in a text.
func (i installed) lacks(key string, named []string) string {
	for _, option := range i.options {
		if slices.Contains(named, option.Key) {
			if why := missing(key, option); why != "" {
				return why
			}
		}
	}
	return ""
}

// unfilled is lacks for a declaration, where a key that is not declared cannot stay.
func (i installed) unfilled(key string, named []string) string {
	for _, name := range named {
		if !slices.ContainsFunc(i.options, func(o Option) bool { return o.Key == name }) {
			return fmt.Sprintf("it names the option %s, which the package does not declare", name)
		}
	}
	return i.lacks(key, named)
}

// textValues are what a text gets for ${user_config.KEY}. A sensitive value is not for an agent.
func textValues(options []Option, into map[string]string) {
	for _, option := range options {
		value := option.Joined(option.Value)
		if option.Sensitive {
			value = "[sensitive option " + option.Key + ": Beech does not put it into a text]"
		}
		into["user_config."+option.Key] = value
	}
}
