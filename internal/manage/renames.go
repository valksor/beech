package manage

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/upstream"
)

// rename is a package that has another name in the active snapshot than in what a person set.
type rename struct {
	from, to string
	// was is the package of the old name, if the previous snapshot has it.
	was, is pkgformat.Package
	data    []store.DataFolder
	servers map[string]store.ServerName
	// moves are the stored values that can go to the new name, and stays are the others, each with the reason.
	moves map[secrets.Binding]secrets.Binding
	stays Lines
}

// renaming is what RenamePackages works on.
type renaming struct {
	name             string
	source           store.Source
	active, previous store.Snapshot
	settings         config.Config
	before           []byte
	entries          []secrets.Entry
	data             []store.DataFolder
	servers          map[string]store.ServerName
}

func (m Manager) renaming(name string) (r renaming, err error) {
	r.name = name
	if r.source, err = m.Home.Source(name); err != nil {
		return r, err
	}
	if r.active, err = m.Home.Snapshot(name, r.source); err != nil {
		return r, err
	}
	if r.source.Previous != "" {
		earlier := r.source
		earlier.Active = r.source.Previous
		// reason: without it, a value does not move, and the preview says so
		r.previous, _ = m.Home.Snapshot(name, earlier)
	}
	if r.settings, r.before, err = config.Read(m.Home.Dir()); err != nil {
		return r, err
	}
	if r.data, err = m.Home.DataFolders(name); err != nil {
		return r, err
	}
	if r.servers, err = m.Home.KeptServers(); err != nil {
		return r, err
	}
	entries, err := secrets.Open(m.Home, "").Entries()
	for _, entry := range entries {
		if entry.Source == r.source.Address {
			r.entries = append(r.entries, entry)
		}
	}
	return r, err
}

// used are the packages that something of a person names, and that the active snapshot does not have.
func (r renaming) used() []string {
	names := map[string]bool{}
	take := func(references ...string) {
		for _, text := range references {
			if ref, err := config.ParseRef(text); err == nil && ref.Marketplace == r.name {
				names[ref.Package] = true
			}
		}
	}
	for _, mention := range r.settings.Mentions(func(config.Ref) bool { return true }) {
		take(mention.Refs...)
	}
	take(slices.Collect(maps.Keys(r.settings.Servers))...)
	take(slices.Collect(maps.Keys(r.settings.Grants))...)
	take(slices.Collect(maps.Keys(r.settings.Options))...)
	for name, program := range r.settings.Programs {
		take(program.Ref(name))
	}
	for _, server := range r.servers {
		if server.Source == r.source.Address {
			take(server.Server)
		}
	}
	for _, entry := range r.entries {
		names[entry.Package] = true
	}
	for _, folder := range r.data {
		names[folder.Package] = true
	}
	for _, pkg := range r.active.Marketplace.Packages {
		delete(names, pkg.Name)
	}
	return slices.Sorted(maps.Keys(names))
}

// newName looks at the names of the active snapshot, and after a rollback at those of the one that was left.
func (r renaming) newName(old string) (string, bool) {
	if name, ok := r.active.Marketplace.Renamed(old); ok {
		return name, true
	}
	var found []string
	for _, pkg := range r.active.Marketplace.Packages {
		if name, ok := r.previous.Marketplace.Renamed(pkg.Name); ok && name == old {
			found = append(found, pkg.Name)
		}
	}
	if len(found) != 1 {
		return "", false
	}
	return found[0], true
}

// RenamePackages gives what a person set for a package to its new name in the marketplace.
func (m Manager) RenamePackages(ctx context.Context, name string) (*Change, error) {
	return repeatable(ctx, func(context.Context) (*Change, error) {
		r, err := m.renaming(name)
		if err != nil {
			return nil, err
		}
		basis := append([]string{sourceBasis(r.source), string(r.before)}, entryBasis(r.entries)...)
		found, lines := r.find()
		if len(found) == 0 {
			if len(lines) == 0 {
				line(&lines, "Nothing here names a package of %s that has a new name.", name)
			}
			return &Change{Preview: Preview{Lines: lines, Nothing: true}, basis: basis}, nil
		}
		next := r.settings
		question, offer, onlyValues := "Type yes to use the new names: ", "", true
		for _, one := range found {
			next = next.Renamed(one.from+"@"+name, one.to+"@"+name)
			if len(one.moves) > 0 {
				offer = "Type yes to give the stored values to the new names too: "
			}
			onlyValues = onlyValues && !one.works(r)
		}
		if onlyValues {
			question, offer = "Type yes to give the stored values to the new names: ", ""
		}
		return &Change{
			Preview:    Preview{Lines: lines, Question: question, Offer: offer},
			OnlyValues: onlyValues,
			basis:      basis,
			apply: func(ctx context.Context, answer Answer) (Report, error) {
				var done Report
				err := m.applyRenames(ctx, r, found, next, answer.Yes || onlyValues)
				if err != nil {
					return done, fmt.Errorf("not every step is done: run \"beech source rename %s\" again: %w", name, err)
				}
				line(&done.Lines, "The new names are in use.")
				m.cleanup(ctx, &done)
				m.printMissing(&done.After, name)
				return done, nil
			},
		}, nil
	})
}

// printRenames says after a change of the snapshot that some packages have other names now.
func (m Manager) printRenames(ctx context.Context, out *Lines, name string) {
	// reason: the change has succeeded, and the command gives the error
	change, err := m.RenamePackages(ctx, name)
	if err == nil && !change.Nothing {
		line(out, "Packages of %s have other names now. \"beech source rename %s\" gives them what you set for the old ones.",
			name, name)
	}
}

// applyRenames writes in an order in which a second run finishes a stopped one: what the old name has goes first, and
// the configuration that names it last but one.
func (m Manager) applyRenames(ctx context.Context, r renaming, found []rename, next config.Config, values bool) error {
	for _, one := range found {
		if values && len(one.moves) > 0 {
			if err := secrets.Open(m.Home, r.settings.SecretStore).Rename(ctx, one.moves); err != nil {
				return fmt.Errorf("move the stored values of %s: %w", one.from, err)
			}
		}
		if err := m.Home.MoveData(ctx, r.name, one.from, one.to); err != nil {
			return err
		}
	}
	if err := config.Write(ctx, m.Home, r.before, next); err != nil {
		return err
	}
	for _, one := range found {
		if err := m.Home.RenameServers(ctx, one.from, one.to, r.active, r.source); err != nil {
			return err
		}
		var quiet Lines
		if err := upstream.RemoveFiles(SavedFiles(&quiet, m.Home, func(ref config.Ref) bool {
			return ref.Marketplace == r.name && ref.Package == one.from
		})); err != nil {
			return err
		}
	}
	return nil
}

// find lists the renames, and says what each of them changes.
func (r renaming) find() (found []rename, lines Lines) {
	from := map[string][]string{}
	for _, old := range r.used() {
		if name, ok := r.newName(old); ok {
			from[name] = append(from[name], old)
		}
	}
	for _, to := range slices.Sorted(maps.Keys(from)) {
		if len(from[to]) > 1 {
			line(&lines, "problem: %s all have the name %s now, so change the rules by hand", strings.Join(from[to], ", "), to)
			continue
		}
		one := rename{from: from[to][0], to: to, was: packageOf(r.previous, from[to][0]), is: packageOf(r.active, to)}
		if taken := r.taken(one); len(taken) > 0 {
			line(&lines, "problem: %s has the name %s now, which is in use already: %s. Change it by hand", one.from, to,
				strings.Join(taken, ", "))
			continue
		}
		one.servers = store.MovedServers(r.servers, one.from, one.to, r.source.Address, r.active.Marketplace)
		r.values(&one)
		r.describe(&lines, &one)
		if one.works(r) || len(one.moves) > 0 {
			found = append(found, one)
		}
	}
	return found, lines
}

func packageOf(snapshot store.Snapshot, name string) pkgformat.Package {
	for _, pkg := range snapshot.Marketplace.Packages {
		if pkg.Name == name {
			return pkg
		}
	}
	return pkgformat.Package{}
}

// taken is what both names have and what cannot be joined.
func (r renaming) taken(one rename) []string {
	was, is := one.from+"@"+r.name, one.to+"@"+r.name
	both := slices.DeleteFunc(r.settings.Holds(is), func(text string) bool {
		return !slices.Contains(r.settings.Holds(was), strings.Replace(text, is, was, 1))
	})
	// A package has its data folder and the one of its sandbox. A change that stopped has moved only the first one.
	folders := map[string]bool{}
	for _, folder := range r.data {
		if folder.Package == one.from && folder.Size > 0 {
			folders[filepath.Dir(folder.Path)] = true
		}
	}
	if slices.ContainsFunc(r.data, func(f store.DataFolder) bool {
		return f.Package == one.to && f.Size > 0 && folders[filepath.Dir(f.Path)]
	}) {
		both = append(both, "the data of "+is)
	}
	return both
}

// values decides for each stored value if the new package may get it: only from the same repository, and only for the
// same server at the same address, or for an option of the same name.
func (r renaming) values(one *rename) {
	one.moves = map[secrets.Binding]secrets.Binding{}
	for _, entry := range r.entries {
		if entry.Package != one.from {
			continue
		}
		next := entry.Binding
		next.Package = one.to
		var list Lines
		PrintValues(&list, []secrets.Entry{entry})
		if why := one.refuse(entry.Binding); why != "" {
			one.stays = append(one.stays, strings.TrimSpace(list[0])+": "+why)
			continue
		}
		if slices.ContainsFunc(r.entries, func(e secrets.Entry) bool { return e.Binding == next }) {
			one.stays = append(one.stays, strings.TrimSpace(list[0])+": the new name has such a value already")
			continue
		}
		one.moves[entry.Binding] = next
	}
}

// works reports whether there is something to change besides the stored values.
func (one rename) works(r renaming) bool {
	was := one.from + "@" + r.name
	fits := func(ref config.Ref) bool { return ref.PackageRef() == was }
	return len(one.data)+len(one.servers)+len(r.settings.Mentions(fits))+len(r.settings.Holds(was))+
		len(DeclaredPrograms(r.settings, fits)) > 0
}

func repositoryOf(pkg pkgformat.Package) string {
	if pkg.Origin == nil {
		return "the marketplace's own repository"
	}
	return pkg.Origin.Address
}

// refuse says why the new package may not get a value of the old one.
func (one rename) refuse(binding secrets.Binding) string {
	switch {
	case one.was.Name == "":
		return "the package of the old name is not in the previous snapshot, so its repository is not known. Store the value again"
	case repositoryOf(one.was) != repositoryOf(one.is):
		return "the new package is from another repository"
	case binding.Option:
		if !slices.ContainsFunc(pkgformat.Options(one.is), func(o pkgformat.Option) bool {
			return o.Key == binding.Variable && o.Sensitive
		}) {
			return "the new package has no such sensitive option"
		}
	case binding.Server != "":
		for _, component := range one.is.Components {
			if component.Kind != pkgformat.KindServer || component.Name != binding.Server {
				continue
			}
			definition, err := servers.Read(component, one.is.Layout)
			if err == nil && definition.Origin() == binding.Origin {
				return ""
			}
			return "the server of the new package has another address"
		}
		return "the new package has no such server"
	}
	return ""
}

func (r renaming) describe(lines *Lines, one *rename) {
	line(lines, "%s@%s has the name %s now.", one.from, r.name, one.to)
	line(lines, "  repository: %s", repositoryOf(one.is))
	if was := repositoryOf(one.was); one.was.Name != "" && was != repositoryOf(one.is) {
		line(lines, "    was: %s", was)
	}
	fits := func(ref config.Ref) bool { return ref.Marketplace == r.name && ref.Package == one.from }
	for _, mention := range r.settings.Mentions(fits) {
		line(lines, "  %s names %s", mention.Where(), strings.Join(mention.Refs, ", "))
	}
	for _, held := range r.settings.Holds(one.from + "@" + r.name) {
		if !strings.HasPrefix(held, "the required hook ") { // the rule above has it
			line(lines, "  %s", held)
		}
	}
	PrintPrograms(lines, DeclaredPrograms(r.settings, fits))
	for _, folder := range r.data {
		if folder.Package == one.from {
			one.data = append(one.data, folder)
		}
	}
	PrintData(lines, one.data)
	for _, name := range slices.Sorted(maps.Keys(one.servers)) {
		line(lines, "  the server keeps its name %s in the tools of agents", name)
	}
	for _, binding := range slices.SortedFunc(maps.Keys(one.moves), func(a, b secrets.Binding) int {
		return cmp.Or(strings.Compare(a.Server, b.Server), strings.Compare(a.Variable, b.Variable))
	}) {
		what := "stored value " + binding.Variable
		if binding.Login {
			what = "stored login"
		}
		line(lines, "  %s for %s", what, Holder(one.from, binding))
	}
	for _, text := range one.stays {
		line(lines, "  stays with the old name: %s", text)
	}
}
