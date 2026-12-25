package main

import (
	"context"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/manage"
	"github.com/valksor/beech/internal/projecthooks"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/transfer"
)

// show lists all of the import that runs code, gives access or turns a control off, against what is here.
func (in *imported) show(ctx context.Context, out io.Writer) error {
	for _, candidate := range in.candidates {
		if err := in.showSource(ctx, out, candidate); err != nil {
			return err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(in.follow)) {
		before := in.sources[name]
		switch {
		case in.follow[name]:
			line(out, "")
			line(out, "The marketplace %s is followed: each person who can push to the source can change code that runs "+
				"with your permissions, without your approval.", name)
		case before.Follow:
			line(out, "")
			line(out, "The marketplace %s is no longer followed.", name)
		}
	}
	if err := in.showChanges(out); err != nil {
		return err
	}
	in.showRequired(out)
	if len(in.left) > 0 {
		line(out, "")
	}
	for _, text := range in.left {
		line(out, "%s", text)
	}
	return nil
}

// showChanges shows each entry of the file that changes what is here, with what it does.
func (in *imported) showChanges(out io.Writer) error {
	view := installedView()
	for _, entry := range in.changes {
		line(out, "")
		what := "new"
		if entry.Here != nil {
			what = "changed"
		}
		line(out, "The %s %s, %s:", entry.Kind, entry.Name, what)
		if err := printSides(out, entry.Here, entry.File); err != nil {
			return err
		}
		notes, err := in.notes(view, entry)
		if err != nil {
			return err
		}
		for _, note := range notes {
			line(out, "  %s", note)
		}
	}
	return nil
}

// showSource shows a new marketplace as an install does, and a changed one as an update does.
func (in *imported) showSource(ctx context.Context, out io.Writer, candidate *store.Candidate) error {
	line(out, "")
	if candidate.Before == nil {
		describe(out, candidate.Snapshot)
		printChoosable(out, candidate.Snapshot, false)
		printRulesFor(out, in.home, candidate.Snapshot)
		return nil
	}
	old, err := in.home.Snapshot(candidate.Snapshot.Marketplace.Name, *candidate.Before)
	if err != nil {
		return err
	}
	if before, next := candidate.Before.Address, candidate.Snapshot.Source; before != next {
		line(out, "Marketplace %s: its source changes from %s to %s", candidate.Snapshot.Marketplace.Name, before, next)
	}
	if err := printDiff(ctx, out, candidate, old); err != nil {
		return err
	}
	return summarize(out, in.home, old, candidate.Snapshot)
}

// notes say what an entry does, in the words of the command that makes such a change.
func (in *imported) notes(view catalog.View, entry transfer.Entry) ([]string, error) {
	if entry.Kind == transfer.KindServer {
		return in.serverChange(view, entry.Name)
	}
	return in.otherNotes(view, entry), nil
}

// serverChange says what a server starts or contacts, and what it gets of what is stored here.
func (in *imported) serverChange(view catalog.View, name string) ([]string, error) {
	definition, err := servers.ReadOwn(catalog.OwnComponent(name, in.next.OwnServers[name]))
	if err != nil {
		return nil, err
	}
	notes := runs(in.home, name, definition)
	ref := store.OwnRef(name)
	if marks, ok := in.settings.Servers[ref]; ok {
		if _, kept := in.next.Servers[ref]; !kept {
			notes = append(notes, "Its approved read-only marks go: "+named(marks.ReadOnly))
		}
	}
	values, err := manage.ValueNotes(in.home, view, name, definition)
	if err != nil {
		return nil, err
	}
	return append(notes, values...), nil
}

func (in *imported) otherNotes(view catalog.View, entry transfer.Entry) []string {
	switch entry.Kind {
	case transfer.KindRule:
		return in.ruleChange(view, entry.Name)
	case transfer.KindRole:
		old, exists := in.settings.Roles[entry.Name]
		if !exists {
			return []string{"A new role."}
		}
		if wider := transfer.Wider(old, in.next.Roles[entry.Name]); len(wider) > 0 {
			return []string{"Wider than here: " + strings.Join(wider, ", ")}
		}
	case transfer.KindProject:
		return in.projectChange(entry)
	case transfer.KindProgram:
		declared := in.next.Programs[entry.Name]
		return programNotes(declared.Command, declared.Arguments)
	case transfer.KindGrant:
		return grantNotes(in.next.Grants[entry.Name])
	case transfer.KindMarks:
		tools := in.next.Servers[entry.Name].ReadOnly
		return []string{"An agent without write access can call these tools of it: " + named(slices.Sorted(slices.Values(tools)))}
	}
	return nil
}

func (in *imported) ruleChange(view catalog.View, name string) []string {
	find := func(rules []config.Rule) config.Rule {
		i := slices.IndexFunc(rules, func(r config.Rule) bool { return r.Name == name })
		if i < 0 {
			return config.Rule{}
		}
		return rules[i]
	}
	old, next := find(in.settings.Rules), find(in.next.Rules)
	var notes []string
	differ := func(label string, from, without []string) {
		only := slices.DeleteFunc(slices.Clone(from), func(text string) bool { return slices.Contains(without, text) })
		if len(only) > 0 {
			notes = append(notes, label+": "+strings.Join(only, ", "))
		}
	}
	differ("Turns off", next.Off, old.Off)
	differ("No longer turned off", old.Off, next.Off)
	differ("Removes the required hook", old.RequiredHooks(), next.RequiredHooks())
	differ("No longer in the sandbox", old.Sandbox, next.Sandbox)
	notes = append(notes, requiredChanges(old, next)...)
	return append(notes, ruleNotes(view, next)...)
}

func (in *imported) projectChange(entry transfer.Entry) []string {
	directory := transfer.Local(entry.Name)
	project, err := loadProject(in.next, directory)
	if err != nil {
		return []string{err.Error()}
	}
	notes := projectNotes(project.Entry, project)
	if pinned := project.Entry.Pinned; pinned != nil {
		notes = append(notes, "The file approves these hooks:")
		for _, hook := range pinned.Hooks {
			notes = append(notes, "  "+projecthooks.Text(hook))
		}
		if len(pinned.Hooks) == 0 {
			notes = append(notes, "  none")
		}
	}
	return notes
}

// showRequired names each hook that is required here and that the file does not require.
func (in *imported) showRequired(out io.Writer) {
	wanted := map[string]bool{}
	for _, rule := range in.file.Rules {
		for _, hook := range rule.RequiredHooks() {
			wanted[hook] = true
		}
	}
	first := true
	for _, rule := range in.settings.Rules {
		for _, hook := range rule.RequiredHooks() {
			if wanted[hook] {
				continue
			}
			if first {
				line(out, "")
				first = false
			}
			fate := "a yes removes it"
			if slices.ContainsFunc(in.next.Rules, func(r config.Rule) bool {
				return r.Name == rule.Name && slices.Contains(r.RequiredHooks(), hook)
			}) {
				fate = "it stays"
			}
			line(out, "The rule %s requires the hook %s here, and the file does not: %s.", rule.Name, hook, fate)
		}
	}
}
