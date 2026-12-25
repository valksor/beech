package store

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/pkgformat"
)

// Delta is what differs between an old and a new list.
type Delta[T any] struct {
	Added, Removed []T
	Changed        []Pair[T]
}

// Pair is one thing before and after a change.
type Pair[T any] struct{ Old, New T }

// Empty reports that nothing differs.
func (d Delta[T]) Empty() bool { return len(d.Added)+len(d.Removed)+len(d.Changed) == 0 }

// Program is an executable file of a skill.
type Program struct {
	Item pkgformat.Item
	File string
}

// FileState is one file of a package.
type FileState struct {
	Path string
	File
}

// PackageChange is what differs in one package between two snapshots.
type PackageChange struct {
	Name string
	// Old is nil for an added package, and New for a removed one. A version that only names the commit is empty.
	Old, New     *pkgformat.Package
	Dependencies Delta[pkgformat.Dependency]
	Components   Delta[pkgformat.Component]
	Items        Delta[pkgformat.Item]
	// InlineShell and Programs are the items that hold inline shell, and the executable files of items.
	InlineShell Delta[pkgformat.Item]
	Programs    Delta[Program]
	Files       Delta[FileState]
}

// Compare lists the packages that differ between two snapshots of one marketplace, by name.
func Compare(old, next Snapshot) ([]PackageChange, error) {
	packages := map[string]*PackageChange{}
	at := func(name string) *PackageChange {
		if packages[name] == nil {
			packages[name] = &PackageChange{Name: name}
		}
		return packages[name]
	}
	for _, pkg := range old.Marketplace.Packages {
		at(pkg.Name).Old = &pkg
	}
	for _, pkg := range next.Marketplace.Packages {
		at(pkg.Name).New = &pkg
	}
	var result []PackageChange
	for _, name := range slices.Sorted(maps.Keys(packages)) {
		change := packages[name]
		if change.Old == nil || change.New == nil {
			result = append(result, *change)
			continue
		}
		differs, err := change.compare(old, next)
		if err != nil {
			return nil, fmt.Errorf("compare the package %q: %w", name, err)
		}
		if differs {
			result = append(result, *change)
		}
	}
	return result, nil
}

// compare fills the differences of a package that both snapshots have.
func (c *PackageChange) compare(old, next Snapshot) (bool, error) {
	if c.Old.Unavailable != "" || c.New.Unavailable != "" {
		return (c.Old.Unavailable == "") != (c.New.Unavailable == "") || c.Old.NotChosen != c.New.NotChosen, nil
	}
	before, err := readPackage(old, c.Old)
	if err != nil {
		return false, err
	}
	after, err := readPackage(next, c.New)
	if err != nil {
		return false, err
	}
	// Without a declared version, each commit gives another one.
	for _, pkg := range []*pkgformat.Package{c.Old, c.New} {
		if pkg.VersionFromCommit {
			pkg.Version = ""
		}
	}
	same := func(file string) bool {
		return before.files[file] == after.files[file] && before.reached(file) == after.reached(file)
	}

	c.Dependencies = delta(c.Old.Dependencies, c.New.Dependencies,
		func(d pkgformat.Dependency) string { return d.Name + "@" + d.Marketplace },
		func(a, b pkgformat.Dependency) bool { return a == b })
	c.Components = delta(c.Old.Components, c.New.Components,
		func(component pkgformat.Component) string {
			return component.Kind + "\x00" + component.Name + "\x00" + component.File
		},
		func(a, b pkgformat.Component) bool {
			// The digest of a declaration is of its whole file, so only the declaration itself counts.
			if a.Declaration != nil || b.Declaration != nil {
				return bytes.Equal(a.Declaration, b.Declaration)
			}
			return a.Digest == b.Digest && same(a.File)
		})

	itemKey := func(item pkgformat.Item) string { return item.Kind + "\x00" + item.Name }
	var failed error
	encoded := func(item pkgformat.Item) string {
		data, err := json.Marshal(item, json.Deterministic(true))
		failed = errors.Join(failed, err)
		return string(data)
	}
	c.Items = delta(c.Old.Items, c.New.Items, itemKey, func(a, b pkgformat.Item) bool {
		files := slices.Concat(a.SupportingFiles, b.SupportingFiles)
		// An inline text is in the item. The other content of its declaring file does not change it.
		if a.Content == "" {
			files = append(files, a.File, b.File)
		}
		return encoded(a) == encoded(b) && !slices.ContainsFunc(files, func(f string) bool { return !same(f) })
	})
	inline := func(items []pkgformat.Item) []pkgformat.Item {
		return slices.DeleteFunc(slices.Clone(items), func(i pkgformat.Item) bool { return !i.InlineShell })
	}
	c.InlineShell = delta(inline(c.Old.Items), inline(c.New.Items), itemKey,
		func(a, b pkgformat.Item) bool {
			return a.File == b.File && a.Content == b.Content && (a.Content != "" || same(a.File))
		})
	programs := func(items []pkgformat.Item) (result []Program) {
		for _, item := range items {
			for _, file := range item.Executables {
				result = append(result, Program{item, file})
			}
		}
		return result
	}
	c.Programs = delta(programs(c.Old.Items), programs(c.New.Items),
		func(p Program) string { return itemKey(p.Item) + "\x00" + p.File },
		func(a, b Program) bool { return same(a.File) })
	states := func(files map[string]File) (result []FileState) {
		for name, file := range files {
			result = append(result, FileState{name, file})
		}
		return result
	}
	c.Files = delta(states(before.files), states(after.files),
		func(f FileState) string { return f.Path },
		func(a, b FileState) bool { return a == b })

	moved := (c.Old.Origin == nil) != (c.New.Origin == nil) || c.Old.Origin != nil && *c.Old.Origin != *c.New.Origin
	return moved || c.Old.Version != c.New.Version || c.Old.License != c.New.License || !c.Dependencies.Empty() ||
		!c.Components.Empty() || !c.Items.Empty() || !c.Files.Empty(), failed
}

// packageFiles are the files of the copy of one package.
type packageFiles struct {
	root  string // with its links resolved
	files map[string]File
}

func readPackage(snapshot Snapshot, pkg *pkgformat.Package) (packageFiles, error) {
	dir := PackageDir(snapshot.Dir, snapshot.Marketplace.Name, pkg.Name, pkg.Version)
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return packageFiles{}, fmt.Errorf("resolve %s: %w", dir, err)
	}
	files, err := fileList(root)
	return packageFiles{root, files}, err
}

// reached is the file that a reader of the name gets, also through links to a file or to a folder on the way.
func (p packageFiles) reached(name string) File {
	found, err := filepath.EvalSymlinks(filepath.Join(p.root, filepath.FromSlash(name)))
	if err != nil {
		return File{} // reason: nothing can be read there
	}
	relative, err := filepath.Rel(p.root, found)
	if err != nil {
		return File{} // reason: a link cannot leave the package, so this cannot happen
	}
	return p.files[filepath.ToSlash(relative)]
}

// delta matches two lists by key, in the order of the keys. A key can name more than one thing.
func delta[T any](old, next []T, key func(T) string, same func(a, b T) bool) (result Delta[T]) {
	before, after, keys := map[string][]T{}, map[string][]T{}, map[string]bool{}
	for _, value := range old {
		before[key(value)], keys[key(value)] = append(before[key(value)], value), true
	}
	for _, value := range next {
		after[key(value)], keys[key(value)] = append(after[key(value)], value), true
	}
	for _, name := range slices.Sorted(maps.Keys(keys)) {
		var gone []T
		left := after[name]
		for _, value := range before[name] {
			if i := slices.IndexFunc(left, func(other T) bool { return same(value, other) }); i >= 0 {
				left = slices.Delete(slices.Clone(left), i, i+1)
			} else {
				gone = append(gone, value)
			}
		}
		paired := min(len(gone), len(left))
		for i := range paired {
			result.Changed = append(result.Changed, Pair[T]{gone[i], left[i]})
		}
		result.Removed = append(result.Removed, gone[paired:]...)
		result.Added = append(result.Added, left[paired:]...)
	}
	return result
}

// Diff is the text diff of the marketplace folder from old to the candidate, and then of the packages of other
// repositories. Its paths are relative to the marketplace folder, and begin with the package name for those.
func (c *Candidate) Diff(ctx context.Context, old Snapshot) ([]byte, error) {
	market, packages := filepath.Join(c.temp, "diff"), filepath.Join(c.temp, "diff-remote")
	// The page shows a candidate again before the apply, and a copy of the time before would be in the way.
	if err := errors.Join(removeAll(market), removeAll(packages)); err != nil {
		return nil, err
	}
	if err := copySides(old, c.Snapshot, market, packages); err != nil {
		return nil, err
	}
	text, err := c.diffFolders(ctx, market)
	if err != nil {
		return nil, err
	}
	others, err := c.diffFolders(ctx, packages)
	if err != nil || len(others) == 0 {
		return text, err
	}
	return slices.Concat(text, []byte("Packages of other repositories:\n"), others), nil
}

// Diff is Candidate.Diff for two snapshots that the store has, as a rollback compares them.
func (s Store) Diff(ctx context.Context, old, next Snapshot) (_ []byte, err error) {
	temp, err := s.fetchFolder()
	if err != nil {
		return nil, err
	}
	candidate := &Candidate{Snapshot: next, temp: temp}
	defer func() { err = errors.Join(err, candidate.Close()) }()
	if _, err := runGit(ctx, "init", "--quiet", "--bare", "--template=", candidate.repo()); err != nil {
		return nil, fmt.Errorf("make a temporary repository: %w", err)
	}
	return candidate.Diff(ctx, old)
}

// copySides puts the old and the new files below "a" and "b": the marketplace folder, and each remote package.
func copySides(old, next Snapshot, market, packages string) error {
	name := next.Marketplace.Name
	remote := map[string]bool{}
	for _, pkg := range slices.Concat(old.Marketplace.Packages, next.Marketplace.Packages) {
		remote[pkg.Name] = remote[pkg.Name] || pkg.Origin != nil
	}
	for side, snapshot := range map[string]Snapshot{"a": old, "b": next} {
		copies := map[string]string{filepath.Join(market, side): filepath.Join(snapshot.Dir, "marketplaces", name)}
		if err := os.MkdirAll(filepath.Join(packages, side), 0o700); err != nil {
			return fmt.Errorf("make a temporary folder: %w", err)
		}
		for _, pkg := range snapshot.Marketplace.Packages {
			if remote[pkg.Name] && pkg.Unavailable == "" {
				copies[filepath.Join(packages, side, pkg.Name)] = PackageDir(snapshot.Dir, name, pkg.Name, pkg.Version)
			}
		}
		for to, from := range copies {
			if err := os.CopyFS(to, os.DirFS(from)); err != nil {
				return fmt.Errorf("copy %s for the diff: %w", from, err)
			}
		}
	}
	return nil
}

// diffFolders compares the folders "a" and "b" of dir. Git names the files by them, so the output shows no path of
// this computer.
func (c *Candidate) diffFolders(ctx context.Context, dir string) ([]byte, error) {
	// The attributes file of the person is read also without their configuration.
	// In a work tree Git reads the .gitattributes of the compared files, and the bare repository keeps it out of one.
	command := gitCommand(ctx, "--git-dir="+c.repo(), "-c", "core.attributesFile="+os.DevNull, "-c", "core.quotePath=false",
		"diff", "--no-index", "--no-prefix", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-color", "--", "a", "b")
	command.Dir = dir
	command.Env = append(command.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_ATTR_NOSYSTEM=1")
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	// Git ends with 1 when the folders differ, and also for some errors.
	err := command.Run()
	message := strings.TrimSpace(stderr.String())
	if err != nil && (command.ProcessState == nil || command.ProcessState.ExitCode() != 1 || message != "") {
		return nil, fmt.Errorf("git diff: %w: %s", err, message)
	}
	return stdout.Bytes(), nil
}
