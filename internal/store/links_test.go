package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

// A link from a package to a file or a folder of its repository is a real copy in the snapshot, also for the parser.
func TestLinksOutOfAPackage(t *testing.T) {
	testrepo.Isolate(t)
	files := testrepo.Market("m")
	files["shared/note.md"] = "shared\n"
	files["shared/skills/pot/SKILL.md"] = bed("pot")
	files["shared/skills/pot/more/list.txt"] = "list\n"
	files["shared/commands/water.md"] = bed("water")
	repo := testrepo.New(t, files)
	for name, target := range map[string]string{
		"a/note.md":    "../shared/note.md",
		"a/skills/pot": "../../shared/skills/pot",
		"a/commands":   "../shared/commands",
		"a/stays.md":   "skills/s/SKILL.md",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(repo, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(repo, name)); err != nil {
			t.Fatal(err)
		}
	}
	testrepo.Commit(t, repo)
	home := open(t)
	snapshot := add(t, home, repo)
	pkg := packageOf(t, snapshot, "a")
	var items []string
	for _, item := range pkg.Items {
		items = append(items, item.Kind+" "+item.Name)
		if item.Name == "pot" && (len(item.SupportingFiles) != 1 || item.SupportingFiles[0] != "skills/pot/more/list.txt") {
			t.Errorf("%+v", item)
		}
	}
	if got := strings.Join(items, ", "); got != "skill pot, skill s, command water" || pkg.Unavailable != "" {
		t.Errorf("%q %s %+v", got, pkg.Unavailable, pkg.Components)
	}
	dir := PackageDir(snapshot.Dir, "m", "a", pkg.Version)
	for name, want := range map[string]string{
		"note.md": "shared\n", "skills/pot/SKILL.md": bed("pot"), "skills/pot/more/list.txt": "list\n",
		"commands/water.md": bed("water"),
	} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || !info.Mode().IsRegular() || testrepo.Read(t, filepath.Join(dir, name)) != want {
			t.Errorf("%s: %v %v", name, err, info)
		}
	}
	for _, name := range []string{"skills/pot", "commands"} {
		if info, err := os.Lstat(filepath.Join(dir, name)); err != nil || !info.IsDir() {
			t.Errorf("%s: %v %v", name, err, info)
		}
	}
	if target, err := os.Readlink(filepath.Join(dir, "stays.md")); err != nil || target != "skills/s/SKILL.md" {
		t.Errorf("a link that stays in the folder stays a link: %q %v", target, err)
	}
	// The marketplace folder stays as it is.
	kept := filepath.Join(snapshot.Dir, "marketplaces", "m", "a", "note.md")
	if target, err := os.Readlink(kept); err != nil || target != "../shared/note.md" {
		t.Errorf("%q %v", target, err)
	}

	// An older format is read again from the copy, and gives the same items.
	stored := loaded(t, home)
	rewrite(t, stored, func(m map[string]any) { m["format"] = 2 })
	again := loaded(t, home)
	if got := packageOf(t, again, "a"); len(got.Items) != len(pkg.Items) || got.Unavailable != "" {
		t.Errorf("%+v", got)
	}

	// The content that a link points to is part of the package, so a change of it is a change of the package.
	testrepo.Write(t, repo, map[string]string{"shared/note.md": "other\n"})
	testrepo.Commit(t, repo)
	found := fetched(t, home, "m")
	changes, err := Compare(loaded(t, home), found.Snapshot)
	if err != nil || len(changes) != 1 || len(changes[0].Files.Changed) != 1 {
		t.Errorf("%v %+v", err, changes)
	}
}

// Each copy counts, also a folder that only holds links.
func TestCopiedLinksCount(t *testing.T) {
	entries := []entry{{path: "p/l", mode: modeLink}}
	// d0 holds two links to d1, which holds two links to d2, and so on. The last one holds a file.
	name := func(i int) string { return "d" + strings.Repeat("x", i) }
	entries[0].target = "../" + name(0)
	for i := range 20 {
		entries = append(entries,
			entry{path: name(i) + "/a", mode: modeLink, target: "../" + name(i+1)},
			entry{path: name(i) + "/b", mode: modeLink, target: "../" + name(i+1)})
	}
	entries = append(entries, entry{path: name(20) + "/f", mode: modeFile})
	var copies limits
	_, err := newTree(entries).expand(entries, "p", &copies)
	if err == nil || !strings.Contains(err.Error(), "more than") {
		t.Errorf("%v", err)
	}
	// A large file is counted each time that it is copied.
	entries = []entry{{path: "shared", mode: modeFile, size: maxFileBytes}}
	for _, link := range []string{"p/1", "p/2", "p/3", "p/4", "p/5"} {
		entries = append(entries, entry{path: link, mode: modeLink, target: "../shared"})
	}
	copies = limits{}
	if _, err := newTree(entries).expand(entries, "p", &copies); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("%v", err)
	}
}
