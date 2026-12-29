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
	"github.com/valksor/beech/internal/servers"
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
		originReasons(was, pkg, add)
		serverReasons(was, pkg, add)
		bundleReasons(was, pkg, add)
		contentReasons(old, next, pkg.Name, add)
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
	movedMarkReasons(old.Marketplace, next.Marketplace, add)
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
	hookReasons(before, after, old.Marketplace.Name, settings, add)
	return reasons
}

// choiceReasons looks for a chosen package of another repository that the marketplace no longer has. A person chose
// it, as a rule names an item.
func choiceReasons(old, next store.Snapshot, chosen []string) []string {
	var reasons []string
	before, after := byName(old.Marketplace), byName(next.Marketplace)
	for _, name := range chosen {
		if _, ok := after[name]; !ok && before[name].Origin != nil {
			reasons = append(reasons, fmt.Sprintf("the chosen package %s is no longer in the marketplace", name))
		}
	}
	return reasons
}

// hookReasons looks for a required hook that guards less after the change. One that is gone is found as any other
// reference.
func hookReasons(
	before, after map[string]pkgformat.Package, market string, settings config.Config, add func(string, ...any),
) {
	for _, rule := range settings.Rules {
		for _, required := range rule.Required {
			ref, err := config.ParseRef(required.Hook)
			if err != nil || ref.Marketplace != market {
				continue // reason: the configuration was validated
			}
			fitting := func(pkg pkgformat.Package) []pkgformat.Handler {
				return slices.DeleteFunc(pkgformat.Handlers(pkg), func(h pkgformat.Handler) bool { return !h.Fits(ref.Name) })
			}
			was, is := fitting(before[ref.Package]), fitting(after[ref.Package])
			// Only what was there can guard less.
			if len(was) == 0 || len(is) == 0 {
				continue
			}
			idle := func(handlers []pkgformat.Handler) (count int, why string) {
				for _, h := range handlers {
					switch {
					case h.Async:
						count, why = count+1, "it is async"
					case h.Unsupported != "":
						count, why = count+1, h.Unsupported
					}
				}
				return count, why
			}
			oldCount, _ := idle(was)
			if count, why := idle(is); count > oldCount {
				add("the rule %q requires %s, which Beech cannot require in the new snapshot: %s",
					rule.Name, required.Hook, why)
				continue
			}
			for _, event := range required.Events {
				same := func(h pkgformat.Handler) bool { return h.Event == event.Event && h.Matcher == event.Matcher }
				if slices.ContainsFunc(was, same) && !slices.ContainsFunc(is, same) {
					add("the rule %q requires %s, which has no hook for %s in the new snapshot", rule.Name, required.Hook,
						strings.TrimSpace(event.Event+" "+event.Matcher))
				}
			}
		}
	}
}

// supportReasons looks for what only the new snapshot has, and what this Beech can use only after a new approval. What
// waited before stays off, and stops no commit.
func supportReasons(old, next store.Snapshot) []string {
	var reasons []string
	before := byName(old.Marketplace)
	for _, pkg := range next.Marketplace.Packages {
		if before[pkg.Name].NoCopy && pkg.Unavailable == "" {
			reasons = append(reasons, fmt.Sprintf(
				"this Beech can use %s, and the one with which you approved the source could not", pkg.Name))
		}
		reasons = append(reasons, newServers(before[pkg.Name], pkg)...)
		waited := pkgformat.Handlers(before[pkg.Name])
		for _, handler := range pkgformat.Handlers(pkg) {
			// The event has what the person and the agent write, so a person approves each address, variable and tool. One of
			// a hook that did not run was only shown as not supported.
			if handler.Sends() != "" && handler.Unsupported == "" &&
				!slices.ContainsFunc(waited, func(h pkgformat.Handler) bool { return h.Unsupported == "" && h.Sends() == handler.Sends() }) {
				reasons = append(reasons, fmt.Sprintf("%s has the hook %s that sends its event to something new: %s", pkg.Name,
					handler.Name, handler.Sends()))
			}
			if handler.Waits && handler.Unsupported != "" && !slices.ContainsFunc(waited, func(h pkgformat.Handler) bool {
				return h.Name == handler.Name && h.Waits
			}) {
				reasons = append(reasons, fmt.Sprintf("%s has a new hook %s of a kind that Beech could not run when you "+
					"approved the source", pkg.Name, handler.Name))
			}
		}
	}
	return reasons
}

// newServers are the servers that only the new package has, and that need a new approval.
func newServers(was, pkg pkgformat.Package) (reasons []string) {
	texts := map[string]string{
		pkgformat.KindServer: "the MCP server %s from a bundle", pkgformat.KindLanguage: "the language server %s",
	}
	for _, component := range pkg.Components {
		text, server := texts[component.Kind]
		if server && component.Waits && !slices.ContainsFunc(was.Components, component.SameDeclaration) {
			reasons = append(reasons, fmt.Sprintf("%s has "+text+", which Beech could not run when you approved "+
				"the source", pkg.Name, component.Name))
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

// originReasons looks for a new place that gives code, and for new code that the marketplace does not name.
func originReasons(was, pkg pkgformat.Package, add func(string, ...any)) {
	switch {
	// Nothing of it was read, so nothing of it can run.
	case pkg.Origin == nil || pkg.NotChosen:
	case was.Origin == nil || was.Origin.Address != pkg.Origin.Address:
		add("%s comes from a new address: %s", pkg.Name, pkg.Origin.Address)
	case pkg.Origin.Kind != "" && pkg.Origin.SHA == "" && pkg.Origin.Commit != "" && pkg.Origin.Commit != was.Origin.Commit:
		add("%s has new content at %s, and its entry does not pin it with \"sha256\"", pkg.Name, pkg.Origin.Address)
	case pkg.Origin.SHA == "" && pkg.Origin.Commit != "" && pkg.Origin.Commit != was.Origin.Commit:
		add("%s has a new commit %s in %s, and its entry does not pin it with \"sha\"",
			pkg.Name, pkg.Origin.Commit, pkg.Origin.Address)
	}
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
				return s.URL != "" && servers.Origin(s.URL) == servers.Origin(found.URL)
			}) {
				add("the MCP server %q of %s has a URL with a new origin: %s", name, pkg.Name, servers.Origin(found.URL))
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

// contentReasons looks for new content at the address of a bundle. A marketplace cannot pin it.
func contentReasons(old, next store.Snapshot, pkg string, add func(string, ...any)) {
	for _, commit := range next.Commits {
		if commit.Bundle && commit.Package == pkg && !slices.Contains(old.Commits, commit) {
			add("%s has new content of the MCP bundle %s: SHA-256 %s", pkg, commit.Source, commit.Commit)
		}
	}
}

// bundleReasons looks for a new place of a bundle. A check opens none from an address that nobody has seen.
func bundleReasons(was, pkg pkgformat.Package, add func(string, ...any)) {
	for _, component := range pkg.Components {
		known := func(c pkgformat.Component) bool { return c.Kind == component.Kind && c.Name == component.Name }
		if component.UntriedBundle() && !slices.ContainsFunc(was.Components, known) {
			add("%s has an MCP bundle with a new address: %s", pkg.Name, component.Name)
		}
	}
}

// marked is true for a name that only a person can run.
func marked(p pkgformat.Package) map[[2]string]bool {
	result := map[[2]string]bool{}
	for _, item := range p.Items {
		key := [2]string{item.Kind, item.Name}
		only, seen := result[key]
		result[key] = item.PersonOnly && (!seen || only)
	}
	return result
}

// movedMarkReasons looks for an item that only a person could run, and that another package of the source has now
// without the mark.
func movedMarkReasons(old, next pkgformat.Marketplace, add func(string, ...any)) {
	before, after := byName(old), byName(next)
	for _, was := range old.Packages {
		left := marked(after[was.Name])
		for _, item := range was.Items {
			key := [2]string{item.Kind, item.Name}
			if _, stays := left[key]; stays || !item.PersonOnly {
				continue
			}
			for _, other := range next.Packages {
				only, has := marked(other)[key]
				if _, had := marked(before[other.Name])[key]; has && !only && !had && other.Name != was.Name {
					add("the %s %s:%s that only a person can run is gone, and %s has a new one of that name without the mark",
						item.Kind, was.Name, item.Name, other.Name)
				}
			}
		}
	}
}

// markReasons looks for what an agent could start now and only a person could before.
func markReasons(was, pkg pkgformat.Package, add func(string, ...any)) {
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
