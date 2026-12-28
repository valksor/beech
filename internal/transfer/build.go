package transfer

import (
	"fmt"
	"maps"
	"slices"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
)

// Packages are the packages of the active snapshots, by "<package>@<marketplace>".
func Packages(snapshots map[string]store.Snapshot) map[string]pkgformat.Package {
	result := map[string]pkgformat.Package{}
	for market, snapshot := range snapshots {
		for _, pkg := range snapshot.Marketplace.Packages {
			result[pkg.Name+"@"+market] = pkg
		}
	}
	return result
}

// SourceOf is an added source as a file has it. A followed source that a rollback paused is not followed there.
func SourceOf(source store.Source, snapshot store.Snapshot) Source {
	h := homeFolder()
	commits := slices.Clone(snapshot.Commits)
	for i := range commits {
		commits[i].Source = h.short(commits[i].Source)
	}
	return Source{
		Address: h.short(source.Address), Ref: source.Ref, Commits: commits, Digest: snapshot.Digest,
		Chosen: source.Chosen, Follow: source.Follow && !source.Paused,
	}
}

// From is the file of what is here. The notes say what the file does not have, and where it has a name in the place
// of a value.
func From(settings config.Config, sources map[string]store.Source, snapshots map[string]store.Snapshot) (File, []string) {
	h := homeFolder()
	var notes []string
	note := func(format string, args ...any) { notes = append(notes, fmt.Sprintf(format, args...)) }
	file := File{Version: version, Sources: map[string]Source{}, Roles: settings.Roles}
	for _, name := range slices.Sorted(maps.Keys(sources)) {
		file.Sources[name] = SourceOf(sources[name], snapshots[name])
		if sources[name].Follow && sources[name].Paused {
			note("The marketplace %s is paused after a rollback, so the file does not follow it.", name)
		}
	}
	for _, rule := range settings.Rules {
		file.Rules = append(file.Rules, h.rule(rule))
	}
	for _, project := range settings.Projects {
		file.Projects = append(file.Projects, h.project(project))
	}

	for _, name := range slices.Sorted(maps.Keys(settings.OwnServers)) {
		declaration, replaced, err := h.server(settings, name)
		if err != nil {
			note("Not in the file: your server %s: %v.", name, err)
			continue
		}
		for _, text := range replaced {
			note("Your server %s: %s. The file has no value there.", name, text)
		}
		put(&file.OwnServers, name, declaration)
	}

	// bound says whether an approval is for the source that the file has, and else why it is left out.
	bound := func(what, reference, source string) bool {
		ref, err := config.ParseRef(reference)
		if err != nil || sources[ref.Marketplace].Address != source {
			note("Not in the file: %s, which is for another source of the marketplace.", what)
			return false
		}
		return true
	}
	for _, key := range slices.Sorted(maps.Keys(settings.Grants)) {
		if grant := settings.Grants[key]; bound("the grant of "+key, key, grant.Source) {
			put(&file.Grants, key, h.grant(grant))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(settings.Programs)) {
		program := settings.Programs[name]
		if !bound("the program "+name, program.Package, program.Source) {
			continue
		}
		if secretWords(program.Command) {
			note("Not in the file: the program %s, because its command seems to have a secret in it.", name)
			continue
		}
		put(&file.Programs, name, h.program(program))
	}
	packages := Packages(snapshots)
	for _, key := range slices.Sorted(maps.Keys(settings.Options)) {
		options := settings.Options[key]
		if !bound("the option values of "+key, key, options.Source) {
			continue
		}
		types := plainOptions(packages[key])
		values := map[string]string{}
		for _, option := range slices.Sorted(maps.Keys(options.Values)) {
			declaration, declared := types[option]
			if !declared {
				note("Not in the file: the value of the option %s of %s, which the package does not ask for as a plain one.",
					option, key)
				continue
			}
			values[option] = h.option(declaration, options.Values[option])
		}
		if len(values) > 0 {
			put(&file.Options, key, config.Options{Source: h.short(options.Source), Values: values})
		}
	}
	for _, key := range slices.Sorted(maps.Keys(settings.Servers)) {
		marks := settings.Servers[key]
		ref, err := config.ParseRef(key)
		switch {
		case err != nil:
		case ref.Own() && file.OwnServers[ref.Name] == nil:
			note("Not in the file: the read-only marks of %s, which is not in it.", key)
		case ref.Own() || bound("the read-only marks of "+key, key, marks.Source):
			put(&file.ReadOnly, key, h.marks(marks))
		}
	}
	for name, runtime := range settings.Runtimes {
		put(&file.Runtimes, name, runtime.Minimum)
	}
	return file, notes
}

func put[V any](into *map[string]V, key string, value V) {
	if *into == nil {
		*into = map[string]V{}
	}
	(*into)[key] = value
}

// plainOptions are the options of a package that are no secret, by key.
func plainOptions(pkg pkgformat.Package) map[string]pkgformat.Option {
	result := map[string]pkgformat.Option{}
	for _, option := range pkgformat.Options(pkg) {
		if !option.Sensitive && option.Broken == "" {
			result[option.Key] = option
		}
	}
	return result
}

func pathType(kind string) bool { return kind == "directory" || kind == "file" }

func (h home) option(option pkgformat.Option, value string) string {
	if pathType(option.Type) {
		return option.Each(value, h.short)
	}
	return value
}

func (h home) rule(rule config.Rule) Rule {
	result := Rule{Rule: rule, EnvNames: slices.Sorted(maps.Keys(rule.Env))}
	result.Env, result.Directory = nil, h.short(rule.Directory)
	return result
}

// project leaves out a command that seems to hold a secret. It is only shown, and the digest is what counts.
func (h home) project(project config.Project) config.Project {
	project.Directory = h.short(project.Directory)
	if project.Grant != nil {
		grant := h.grant(*project.Grant)
		project.Grant = &grant
	}
	if project.Pinned == nil {
		return project
	}
	pinned := &config.Approval{Hooks: slices.Clone(project.Pinned.Hooks)}
	for i := range pinned.Hooks {
		if secretWords(pkgformat.ShellWords(pinned.Hooks[i].Command)) {
			pinned.Hooks[i].Command = "(not in the file, because it seems to have a secret in it)"
		}
	}
	project.Pinned = pinned
	return project
}

func (h home) grant(grant config.Grant) config.Grant {
	grant.Source = h.short(grant.Source)
	for _, paths := range []*[]string{&grant.Read, &grant.Write} {
		*paths = slices.Clone(*paths)
		for i := range *paths {
			(*paths)[i] = h.short((*paths)[i])
		}
	}
	return grant
}

func (h home) program(program config.Program) config.Program {
	program.Source = h.short(program.Source)
	program.Command = slices.Clone(program.Command)
	for i := range program.Command {
		program.Command[i] = word(program.Command[i], h.short)
	}
	return program
}

func (h home) marks(marks config.Server) config.Server {
	marks.Source = h.short(marks.Source)
	marks.ReadOnly = slices.Sorted(slices.Values(marks.ReadOnly))
	return marks
}

// server is the declaration of a server that a person added, as a file has it.
func (h home) server(settings config.Config, name string) (declaration []byte, replaced []string, err error) {
	declared, err := settings.Declaration(name)
	if err != nil {
		return nil, nil, err
	}
	definition, err := servers.ReadOwn(catalog.OwnComponent(name, declared))
	if err != nil {
		// reason: the error can repeat a part of the declaration, which can be a secret
		return nil, nil, fmt.Errorf("its declaration cannot be read: %q shows it", "beech server list")
	}
	result, replaced, err := withoutSecrets(declarationPaths(declared, h.short), definition.Unread)
	if err != nil {
		return nil, nil, err
	}
	return result, replaced, nil
}
