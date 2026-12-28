package catalog

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/pkgformat"
)

// byChild is why a child session does not get what its parent gets.
const byChild = "the agent of this child session does not allow it"

// mcpPrefix starts the name that Claude gives a server or one of its tools.
const mcpPrefix = "mcp__"

var outsideClaude = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// ClaudeWord is a name as Claude writes it.
func ClaudeWord(name string) string { return outsideClaude.ReplaceAllString(name, "_") }

// ClaudePrefix starts the name that Claude gives each tool of the server.
func (s Server) ClaudePrefix() string {
	if s.Own() {
		return mcpPrefix + ClaudeWord(s.Name) + "__"
	}
	return mcpPrefix + "plugin_" + ClaudeWord(s.Package) + "_" + ClaudeWord(s.Declared) + "__"
}

// Child is what the agents of a child session leave to its host.
type Child struct {
	// Allowed are the tools of the client that the host must enforce, or nil when no agent names tools.
	Allowed, Disallowed []string
	// Unresolved are the names of MCP tools of the agent that fit no server, or more than one.
	Unresolved []string
}

// MayRun reports whether the caller gets to run programs.
func (v View) MayRun() bool { return v.Write && !v.noPrograms }

// limitToAgents gives a child session no more than each of its agents names, the one of the first parent first.
func (v *View) limitToAgents(agents []string) {
	for _, name := range agents {
		i := slices.IndexFunc(v.Items, func(item Item) bool {
			return item.Offered() && item.Info.Kind == "agent" && item.PackageName()+":"+item.Info.Name == name
		})
		if i < 0 {
			v.Problems = append(v.Problems,
				fmt.Sprintf("the agent %q of this child session is not available, so it gets nothing", name))
			v.limitTo(pkgformat.Item{AllowedTools: []string{}}, "")
			v.Write = false
			return
		}
		v.limitTo(v.Items[i].Info, v.Items[i].PackageName())
	}
}

// grants reports whether the agent gives the tool with one of the names. A restricted form, as "Bash(git *)", does not
// give it, because Beech cannot enforce the restriction, and each form of "disallowedTools" takes it away.
func grants(agent pkgformat.Item, names ...string) bool {
	denied := slices.ContainsFunc(agent.DisallowedTools, func(entry string) bool {
		return slices.Contains(names, unrestricted(entry))
	})
	return !denied && (agent.AllowedTools == nil || slices.ContainsFunc(agent.AllowedTools, func(entry string) bool {
		return entry == "*" || slices.Contains(names, entry)
	}))
}

func unrestricted(entry string) string {
	name, _, _ := strings.Cut(entry, "(")
	return name
}

func (v *View) limitTo(agent pkgformat.Item, key string) {
	skills, helpers := grants(agent, "Skill"), grants(agent, "Task", "Agent")
	for i := range v.Items {
		item := &v.Items[i]
		if allowed := item.Info.Kind == "agent" && helpers || item.Info.Kind != "agent" && skills; item.Allowed && !allowed {
			item.Allowed, item.Reason, item.byAgent = false, byChild, true
		}
	}
	if !grants(agent, "Bash") {
		v.noPrograms = true
		for i := range v.Programs {
			if v.Programs[i].Offered() {
				v.Programs[i].Reason = byChild
			}
		}
	}
	v.noLanguages = v.noLanguages || !grants(agent, "LSP")
	unresolved := v.limitServers(agent, key)
	v.limitClient(agent, unresolved)
}

// meant are the servers that the Claude name means, each with the tool, or "*" for all of its tools.
func meant(entry string, servers []Server, counts func(Server) bool) map[string]string {
	found := map[string]string{}
	for _, s := range servers {
		if !counts(s) {
			continue
		}
		forms := []string{strings.TrimSuffix(s.ClaudePrefix(), "__")}
		// An agent can also name a server of a package as the package declares it.
		if !s.Own() {
			forms = append(forms, mcpPrefix+ClaudeWord(s.Declared))
		}
		for _, form := range forms {
			if tool, ok := strings.CutPrefix(entry, form+"__"); ok {
				found[s.Ref()] = tool
				break
			}
			if entry == form {
				found[s.Ref()] = "*"
				break
			}
		}
	}
	return found
}

// needed are the package and each one that it needs, also indirectly.
func (v View) needed(key string) map[string]bool {
	found := map[string]bool{key: true}
	for keys := []string{key}; len(keys) > 0; keys = keys[1:] {
		for _, dependency := range v.packages[keys[0]].pkg.Dependencies {
			if other := dependencyKey(dependency); !found[other] {
				found[other] = true
				keys = append(keys, other)
			}
		}
	}
	return found
}

// limitServers applies the MCP names of the agent of the package, and returns those that it could not resolve. A name
// that gives a tool counts only for the package, what it needs and the servers of the person; one that takes a tool
// away counts for each server that it can mean.
func (v *View) limitServers(agent pkgformat.Item, key string) (unresolved []string) {
	needed := v.needed(key)
	given, taken := map[string][]string{}, map[string][]string{}
	read := func(entries []string, into map[string][]string, one bool, counts func(Server) bool) {
		for _, entry := range entries {
			if !strings.HasPrefix(entry, mcpPrefix) {
				continue
			}
			found := meant(entry, v.Servers, counts)
			if len(found) != 1 {
				unresolved = append(unresolved, entry)
				if one {
					continue
				}
			}
			for ref, tool := range found {
				into[ref] = append(into[ref], tool)
			}
		}
	}
	read(agent.AllowedTools, given, true, func(s Server) bool {
		return s.Offered() && (s.Own() || needed[s.PackageName()])
	})
	read(agent.DisallowedTools, taken, false, func(Server) bool { return true })

	listed := agent.AllowedTools != nil && !slices.Contains(agent.AllowedTools, "*")
	for i := range v.Servers {
		s := &v.Servers[i]
		if !s.Offered() {
			continue
		}
		tools := given[s.Ref()]
		if listed && !slices.Contains(tools, "*") {
			if s.only != nil {
				tools = slices.DeleteFunc(slices.Clone(tools), func(t string) bool { return !slices.Contains(s.only, t) })
			}
			s.only = append([]string{}, tools...)
		}
		s.denied = slices.Concat(s.denied, taken[s.Ref()])
		if slices.Contains(taken[s.Ref()], "*") || s.only != nil && len(s.only) == 0 {
			s.Allowed, s.Reason, s.byAgent = false, byChild, true
		}
	}
	return unresolved
}

// limitClient adds the tools of the client that the agent names to those that the host enforces.
func (v *View) limitClient(agent pkgformat.Item, unresolved []string) {
	if v.Child == nil {
		v.Child = &Child{}
	}
	ofClient := func(entries []string) []string {
		return slices.DeleteFunc(slices.Clone(entries), func(e string) bool { return strings.HasPrefix(e, mcpPrefix) })
	}
	v.Child.Unresolved = unresolved
	v.Child.Disallowed = slices.Compact(slices.Sorted(slices.Values(
		slices.Concat(v.Child.Disallowed, ofClient(agent.DisallowedTools)))))
	if agent.AllowedTools == nil || slices.Contains(agent.AllowedTools, "*") {
		return
	}
	next, before := ofClient(agent.AllowedTools), v.Child.Allowed
	if before == nil {
		v.Child.Allowed = append([]string{}, next...)
		return
	}
	// Both lists count: a tool stays in its narrower form.
	within := func(entry string, list []string) bool {
		return slices.Contains(list, entry) || slices.Contains(list, unrestricted(entry))
	}
	both := slices.DeleteFunc(append([]string{}, next...), func(e string) bool { return !within(e, before) })
	for _, entry := range before {
		if within(entry, next) && !slices.Contains(both, entry) {
			both = append(both, entry)
		}
	}
	v.Child.Allowed = both
}
