package launch

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
)

// optionPrefix starts the environment name of a userConfig value.
const optionPrefix = "CLAUDE_PLUGIN_OPTION_"

// OptionValues are the userConfig values of a package that are set, by key, also the sensitive ones: a person entered
// them for this package. The credential store is read only for a sensitive one.
func OptionValues(
	ctx context.Context, home store.Store, secretStore string, pkg catalog.Package,
) (map[string]string, error) {
	values := map[string]string{}
	var stored map[string]string
	if slices.ContainsFunc(pkg.Options, func(o catalog.Option) bool { return o.Sensitive && o.Set }) {
		var err error
		stored, err = secrets.Open(home, secretStore).
			Values(ctx, secrets.Binding{Source: pkg.Source, Package: pkg.Name, Option: true})
		if err != nil {
			return nil, fmt.Errorf("read the options of %s: %w", pkg.Name, err)
		}
	}
	for _, option := range pkg.Options {
		if !option.Set || option.Broken != "" {
			continue
		}
		values[option.Key] = option.Value
		if value, ok := stored[option.Key]; ok && option.Sensitive {
			values[option.Key] = value
		}
	}
	return values, nil
}

// OptionEnv gives the values the names that the programs of a package read.
func OptionEnv(values map[string]string) map[string]string {
	env := map[string]string{}
	for key, value := range values {
		env[optionPrefix+strings.ToUpper(key)] = value
	}
	return env
}

// optionPairs are what a command without a shell replaces. A sensitive value is left out of the program name, because
// an error of a start names it.
func optionPairs(pkg catalog.Package, values map[string]string, sensitive bool) []string {
	var pairs []string
	for _, option := range pkg.Options {
		if sensitive || !option.Sensitive {
			pairs = append(pairs, "${user_config."+option.Key+"}", values[option.Key])
		}
	}
	return pairs
}
