package transfer

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
)

// The kinds of the entries.
const (
	KindRule    = "rule"
	KindRole    = "role"
	KindProject = "project hooks of"
	KindServer  = "server"
	KindProgram = "program"
	KindGrant   = "grant"
	KindOption  = "option"
	KindMarks   = "read-only marks of"
)

// Entry is one named thing of a file, and what is here under that name.
type Entry struct {
	Kind, Name string
	// Here is nil when there is nothing here. Both are in the form of a file, so neither has a value that a file leaves
	// out.
	Here, File any
	// Same means that there is nothing to change.
	Same bool
	// Server is the server that a person added, for the marks that are approved for its declaration.
	Server string
	apply  func(*config.Config)
}

// Apply puts what the file has into the configuration, which must be a Clone.
func (e Entry) Apply(settings *config.Config) { e.apply(settings) }

// Clone is a copy that the entries can change.
func Clone(settings config.Config) config.Config {
	settings.Rules = slices.Clone(settings.Rules)
	settings.Projects = slices.Clone(settings.Projects)
	settings.Roles = maps.Clone(settings.Roles)
	settings.OwnServers = maps.Clone(settings.OwnServers)
	settings.Programs = maps.Clone(settings.Programs)
	settings.Grants = maps.Clone(settings.Grants)
	settings.Options = maps.Clone(settings.Options)
	settings.Servers = maps.Clone(settings.Servers)
	settings.Runtimes = maps.Clone(settings.Runtimes)
	return settings
}

// SameSource reports whether a source here has the content and the follow of one in a file.
func SameSource(here store.Source, snapshot store.Snapshot, file Source) (content, follow bool) {
	h := homeFolder()
	of := SourceOf(here, snapshot)
	commits := func(source Source) []string {
		var result []string
		for _, commit := range source.Commits {
			result = append(result, commit.Package+" "+commit.Commit)
		}
		slices.Sort(result)
		return result
	}
	content = h.long(of.Address) == h.long(file.Address) && of.Ref == file.Ref && of.Digest == file.Digest &&
		slices.Equal(commits(of), commits(file)) && equal(of.Chosen, file.Chosen)
	return content, of.Follow == file.Follow
}

func equal(a, b any) bool {
	text := func(value any) []byte {
		data, err := json.Marshal(value, json.Deterministic(true))
		if err != nil {
			return nil // reason: the values are of the file or of config.json, which can be encoded
		}
		return data
	}
	return bytes.Equal(text(a), text(b))
}

type comparison struct {
	h       home
	entries []Entry
	left    []string
}

// Entries compares all of a file but its sources with what is here. addresses are the sources that the marketplaces
// of the file have after the import, and packages their packages. The second result says what is left out.
func Entries(
	file File, settings config.Config, addresses map[string]string, packages map[string]pkgformat.Package,
) ([]Entry, []string) {
	c := &comparison{h: homeFolder()}
	local := file.local(c.h)
	c.rules(local, settings)
	c.roles(local, settings)
	c.projects(local, settings)
	c.servers(local, settings)

	// An approval for a source that will not be here would wait unseen for one with that address.
	fits := func(what, reference, source string) bool {
		ref, err := config.ParseRef(reference)
		if err != nil || c.h.long(addresses[ref.Marketplace]) != source {
			c.left = append(c.left, "Left out: "+what+", which is for another source than the marketplace has here.")
			return false
		}
		return true
	}
	c.programs(local, settings, fits)
	c.grants(local, settings, fits)
	c.options(local, settings, packages, fits)
	c.marks(local, settings, fits)
	return c.entries, c.left
}

func (c *comparison) add(entry Entry) { c.entries = append(c.entries, entry) }

func (c *comparison) rules(file File, settings config.Config) {
	for _, rule := range file.Rules {
		next := rule.Rule
		written := c.h.rule(rule.Rule)
		written.EnvNames = slices.Sorted(slices.Values(rule.EnvNames))
		entry := Entry{Kind: KindRule, Name: rule.Name, File: written}
		values := map[string]string{}
		i := slices.IndexFunc(settings.Rules, func(r config.Rule) bool { return r.Name == rule.Name })
		if i >= 0 {
			here := c.h.rule(settings.Rules[i])
			entry.Here = here
			// A value that is here stays for a name that the file has.
			missing := false
			for _, name := range here.EnvNames {
				if slices.Contains(written.EnvNames, name) {
					values[name] = settings.Rules[i].Env[name]
				} else {
					missing = true
				}
			}
			here.EnvNames = written.EnvNames
			entry.Same = !missing && equal(here, written)
		}
		if len(values) > 0 {
			next.Env = values
		}
		entry.apply = func(to *config.Config) {
			if i := slices.IndexFunc(to.Rules, func(r config.Rule) bool { return r.Name == next.Name }); i >= 0 {
				to.Rules[i] = next
			} else {
				to.Rules = append(to.Rules, next)
			}
		}
		c.add(entry)
	}
}

func (c *comparison) roles(file File, settings config.Config) {
	for _, name := range slices.Sorted(maps.Keys(file.Roles)) {
		role := file.Roles[name]
		entry := Entry{Kind: KindRole, Name: name, File: role}
		if here, ok := settings.Roles[name]; ok {
			entry.Here, entry.Same = here, equal(here, role)
		}
		entry.apply = func(to *config.Config) { put(&to.Roles, name, role) }
		c.add(entry)
	}
}

func (c *comparison) projects(file File, settings config.Config) {
	for _, project := range file.Projects {
		at := func(projects []config.Project) int {
			return slices.IndexFunc(projects, func(p config.Project) bool {
				return p.Directory == project.Directory || scope.SameDir(p.Directory, project.Directory)
			})
		}
		entry := Entry{Kind: KindProject, Name: c.h.short(project.Directory), File: c.h.project(project)}
		if i := at(settings.Projects); i >= 0 {
			here := c.h.project(settings.Projects[i])
			entry.Here = here
			here.Directory = c.h.short(project.Directory)
			entry.Same = equal(c.longProject(here), c.longProject(c.h.project(project)))
		}
		entry.apply = func(to *config.Config) {
			next := project
			if i := at(to.Projects); i >= 0 {
				next.Directory = to.Projects[i].Directory
				to.Projects[i] = next
			} else {
				to.Projects = append(to.Projects, next)
			}
		}
		c.add(entry)
	}
}

func canonical(declaration jsontext.Value) jsontext.Value {
	result := declaration.Clone()
	if result.Canonicalize() != nil {
		return declaration // reason: the file and config.json were decoded, so this cannot happen
	}
	return result
}

func (c *comparison) servers(file File, settings config.Config) {
	for _, name := range slices.Sorted(maps.Keys(file.OwnServers)) {
		declared := canonical(file.OwnServers[name])
		written := declarationPaths(declared, c.h.short)
		entry := Entry{Kind: KindServer, Name: name, File: servers.Shown(written), Server: name}
		if old, ok := settings.OwnServers[name]; ok {
			here, _, err := c.h.server(settings, name)
			if err != nil {
				// reason: it cannot be shown without its secrets, so nothing of it is shown
				entry.Here = "a declaration that a file cannot have"
			} else {
				entry.Here = servers.Shown(here)
			}
			entry.Same = bytes.Equal(canonical(old), declared) || err == nil && bytes.Equal(here, written)
		}
		entry.apply = func(to *config.Config) {
			put(&to.OwnServers, name, declared)
			// The approval of marks was for the declaration before.
			delete(to.Servers, store.OwnRef(name))
		}
		c.add(entry)
	}
}

func (c *comparison) programs(file File, settings config.Config, fits func(what, reference, source string) bool) {
	for _, name := range slices.Sorted(maps.Keys(file.Programs)) {
		program := file.Programs[name]
		if !fits("the program "+name, program.Package, program.Source) {
			continue
		}
		entry := Entry{Kind: KindProgram, Name: name, File: c.h.program(program)}
		if here, ok := settings.Programs[name]; ok {
			entry.Here = c.h.program(here)
			entry.Same = equal(entry.Here, entry.File)
		}
		entry.apply = func(to *config.Config) { put(&to.Programs, name, program) }
		c.add(entry)
	}
}

// long is a copy of the grant in which each path is written in full, so that two ways of writing one path are equal.
func (c *comparison) long(grant config.Grant) config.Grant {
	grant = c.h.grant(grant)
	for _, paths := range [][]string{grant.Read, grant.Write} {
		for i := range paths {
			paths[i] = c.h.long(paths[i])
		}
	}
	return grant
}

func (c *comparison) longProject(project config.Project) config.Project {
	if project.Grant != nil {
		grant := c.long(*project.Grant)
		project.Grant = &grant
	}
	return project
}

func (c *comparison) grants(file File, settings config.Config, fits func(what, reference, source string) bool) {
	for _, key := range slices.Sorted(maps.Keys(file.Grants)) {
		grant := file.Grants[key]
		if !fits("the grant of "+key, key, grant.Source) {
			continue
		}
		entry := Entry{Kind: KindGrant, Name: key, File: c.h.grant(grant)}
		if here, ok := settings.Grants[key]; ok {
			entry.Here = c.h.grant(here)
			entry.Same = equal(c.long(here), c.long(grant))
		}
		entry.apply = func(to *config.Config) { put(&to.Grants, key, grant) }
		c.add(entry)
	}
}

// Option is one value of an option, as an entry shows it.
type Option struct {
	Source string `json:"source"`
	Value  string `json:"value"`
}

func (c *comparison) options(
	file File, settings config.Config, packages map[string]pkgformat.Package,
	fits func(what, reference, source string) bool,
) {
	for _, key := range slices.Sorted(maps.Keys(file.Options)) {
		options := file.Options[key]
		if !fits("the option values of "+key, key, options.Source) {
			continue
		}
		types := plainOptions(packages[key])
		for _, name := range slices.Sorted(maps.Keys(options.Values)) {
			kind, declared := types[name]
			if !declared {
				c.left = append(c.left, fmt.Sprintf("Left out: the value of the option %s of %s, which the package does "+
					"not ask for as a plain one.", name, key))
				continue
			}
			value := options.Values[name]
			if pathType(kind) {
				value = c.h.long(value)
			}
			entry := Entry{
				Kind: KindOption, Name: key + " " + name,
				File: Option{c.h.short(options.Source), c.h.option(kind, value)},
			}
			if here := settings.Options[key]; here.Values != nil {
				if old, ok := here.Values[name]; ok {
					entry.Here = Option{c.h.short(here.Source), c.h.option(kind, old)}
					entry.Same = here.Source == options.Source && old == value
				}
			}
			entry.apply = func(to *config.Config) { *to = to.WithOption(key, options.Source, name, &value) }
			c.add(entry)
		}
	}
}

func (c *comparison) marks(file File, settings config.Config, fits func(what, reference, source string) bool) {
	for _, key := range slices.Sorted(maps.Keys(file.ReadOnly)) {
		marks := file.ReadOnly[key]
		ref, err := config.ParseRef(key)
		if err != nil || !ref.Own() && !fits("the read-only marks of "+key, key, marks.Source) {
			continue
		}
		entry := Entry{Kind: KindMarks, Name: key, File: c.h.marks(marks)}
		if ref.Own() {
			entry.Server = ref.Name
		}
		if here, ok := settings.Servers[key]; ok {
			entry.Here = c.h.marks(here)
			entry.Same = equal(entry.Here, entry.File)
		}
		entry.apply = func(to *config.Config) { put(&to.Servers, key, marks) }
		c.add(entry)
	}
}

// Wider says what the role gives that the old one did not.
func Wider(old, next config.Role) []string {
	var result []string
	if next.Write && !old.Write {
		result = append(result, "it may write")
	}
	if old.All {
		return result
	}
	if next.All {
		return append(result, "it gets all that the rules allow")
	}
	for _, list := range []struct{ old, next []string }{{old.Packages, next.Packages}, {old.Items, next.Items}} {
		for _, ref := range list.next {
			if !slices.Contains(list.old, ref) {
				result = append(result, "it gets "+ref)
			}
		}
	}
	return result
}
