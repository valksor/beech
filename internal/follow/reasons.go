package follow

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/store"
)

// variable finds the name in ${NAME} and ${NAME:-default}, also inside another default.
var variable = regexp.MustCompile(`\$\{([^{}:]+)(?:\}|:-)`)

// Reasons says why a person has to approve the change from old to next. Without one, a check applies it.
// settings are the rules and roles, and unread is why they are not known.
func Reasons(old, next store.Snapshot, settings config.Config, unread error) []string {
	var reasons []string
	add := func(format string, args ...any) { reasons = append(reasons, fmt.Sprintf(format, args...)) }
	name := next.Marketplace.Name
	if name != old.Marketplace.Name {
		add("the marketplace is named %q now, and not %q", name, old.Marketplace.Name)
	}
	before, after := byName(old.Marketplace), byName(next.Marketplace)
	for _, pkg := range next.Marketplace.Packages {
		was := before[pkg.Name]
		serverReasons(was, pkg, add)
		markReasons(was, pkg, add)
		for _, dependency := range pkg.Dependencies {
			if slices.ContainsFunc(was.Dependencies, func(d pkgformat.Dependency) bool {
				return d.Name == dependency.Name && d.Marketplace == dependency.Marketplace
			}) {
				continue
			}
			target, ok := after[dependency.Name]
			if dependency.Marketplace != name || !ok || target.Unavailable != "" {
				add("%s has a new dependency on %s@%s", pkg.Name, dependency.Name, dependency.Marketplace)
			}
		}
	}
	if unread != nil {
		add("config.json cannot be read, so the rules and roles are not known: %v", unread)
		return reasons
	}
	had, has := catalog.Offers(old.Marketplace), catalog.Offers(next.Marketplace)
	// Only what was offered can go: a rule can name something that was never there.
	gone := func(ref config.Ref) bool { return ref.Marketplace == old.Marketplace.Name && had(ref) && !has(ref) }
	for _, mention := range settings.Mentions(gone) {
		for _, ref := range mention.Refs {
			add("%s names %s, which the new snapshot does not have or offer", mention.Where(), ref)
		}
	}
	return reasons
}

func byName(market pkgformat.Marketplace) map[string]pkgformat.Package {
	packages := map[string]pkgformat.Package{}
	for _, pkg := range market.Packages {
		packages[pkg.Name] = pkg
	}
	return packages
}

// declared decodes the declarations of one kind of component, by name. One that does not fit T is left out.
func declared[T any](pkg pkgformat.Package, kind string) map[string][]T {
	result := map[string][]T{}
	for _, component := range pkg.Components {
		var value T
		if component.Kind == kind && json.Unmarshal(component.Declaration, &value) == nil {
			result[component.Name] = append(result[component.Name], value)
		}
	}
	return result
}

type server struct {
	URL string `json:"url"`
}

type option struct {
	Sensitive bool `json:"sensitive"`
}

// serverReasons looks for new ways for a secret to reach a server, and for a new place that gets it.
func serverReasons(was, pkg pkgformat.Package, add func(string, ...any)) {
	oldVariables, newVariables := variables(was), variables(pkg)
	for _, name := range slices.Sorted(maps.Keys(newVariables)) {
		for _, found := range slices.Sorted(maps.Keys(newVariables[name])) {
			if !oldVariables[name][found] && !strings.HasPrefix(found, "CLAUDE_") &&
				found != "PLUGIN_ROOT" && found != "PLUGIN_DATA" {
				add("the MCP server %q of %s names a new variable: %s", name, pkg.Name, found)
			}
		}
	}

	oldServers, newServers := declared[server](was, "mcp-server"), declared[server](pkg, "mcp-server")
	for _, name := range slices.Sorted(maps.Keys(newServers)) {
		for _, found := range newServers[name] {
			if found.URL != "" && !slices.ContainsFunc(oldServers[name], func(s server) bool {
				return s.URL != "" && origin(s.URL) == origin(found.URL)
			}) {
				add("the MCP server %q of %s has a URL with a new origin: %s", name, pkg.Name, origin(found.URL))
			}
		}
	}

	oldOptions, newOptions := declared[option](was, "user-config"), declared[option](pkg, "user-config")
	sensitive := func(o option) bool { return o.Sensitive }
	// A value that becomes sensitive is new as a secret, also when its name is not.
	for _, name := range slices.Sorted(maps.Keys(newOptions)) {
		if slices.ContainsFunc(newOptions[name], sensitive) && !slices.ContainsFunc(oldOptions[name], sensitive) {
			add("%s has a new sensitive userConfig value: %s", pkg.Name, name)
		}
	}
}

// variables are the names that each MCP server of a package takes from the environment.
func variables(pkg pkgformat.Package) map[string]map[string]bool {
	result := map[string]map[string]bool{}
	for _, component := range pkg.Components {
		if component.Kind != "mcp-server" {
			continue
		}
		if result[component.Name] == nil {
			result[component.Name] = map[string]bool{}
		}
		for _, name := range named(component.Declaration) {
			result[component.Name][name] = true
		}
		// Each string counts, also a key.
		decoder := jsontext.NewDecoder(bytes.NewReader(component.Declaration))
		for {
			token, err := decoder.ReadToken()
			if err != nil {
				break // reason: the end, because the parser has read this text before
			}
			if token.Kind() != '"' {
				continue
			}
			for _, match := range variable.FindAllStringSubmatch(token.String(), -1) {
				result[component.Name][match[1]] = true
			}
		}
	}
	return result
}

// named are the variables that a server of Codex names without "${...}".
func named(declaration jsontext.Value) []string {
	var server map[string]jsontext.Value
	if json.Unmarshal(declaration, &server) != nil {
		return nil // reason: such a server has no keys
	}
	var values []jsontext.Value
	var headers map[string]jsontext.Value
	// reason: a key that is missing or has another form names nothing that Codex could read
	_ = json.Unmarshal(server["env_vars"], &values)
	_ = json.Unmarshal(server["env_http_headers"], &headers)
	values = append(values, server["bearer_token_env_var"])
	values = slices.AppendSeq(values, maps.Values(headers))

	var result []string
	for _, value := range values {
		var name string
		var object struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(value, &name) != nil && json.Unmarshal(value, &object) == nil {
			name = object.Name
		}
		if name != "" {
			result = append(result, name)
		}
	}
	return result
}

// origin is the scheme, host and port as they are written. A URL can hold variables, so it is not parsed,
// and each other spelling counts as another origin.
func origin(address string) string {
	start := 0
	if i := strings.Index(address, "://"); i >= 0 {
		start = i + len("://")
	}
	if end := strings.IndexAny(address[start:], "/?#"); end >= 0 {
		address = address[:start+end]
	}
	// The case of a variable name matters.
	if !strings.Contains(address, "$") {
		address = strings.ToLower(address)
	}
	return address
}

// markReasons looks for what an agent could start now and only a person could before.
func markReasons(was, pkg pkgformat.Package, add func(string, ...any)) {
	// marked is true for a name that only a person can run.
	marked := func(p pkgformat.Package) map[[2]string]bool {
		result := map[[2]string]bool{}
		for _, item := range p.Items {
			key := [2]string{item.Kind, item.Name}
			only, seen := result[key]
			result[key] = item.PersonOnly && (!seen || only)
		}
		return result
	}
	before, after := marked(was), marked(pkg)
	var added []string
	for _, item := range pkg.Items {
		if _, ok := before[[2]string{item.Kind, item.Name}]; !ok && !item.PersonOnly {
			added = append(added, fmt.Sprintf("%s %s:%s", item.Kind, pkg.Name, item.Name))
		}
	}
	for _, item := range was.Items {
		if !item.PersonOnly {
			continue
		}
		only, ok := after[[2]string{item.Kind, item.Name}]
		what := fmt.Sprintf("%s %s:%s", item.Kind, pkg.Name, item.Name)
		switch {
		case ok && !only:
			add("the %s lost the mark that only a person can run it", what)
		case !ok && len(added) > 0:
			add("the %s that only a person can run is gone, and the package has a new one without the mark: %s",
				what, strings.Join(added, ", "))
		}
	}
}
