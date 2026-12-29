package store

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

// The trees are built with mktree, because a checkout cannot make some of them.
type maker struct {
	t    *testing.T
	repo string
}

func (m maker) blob(mode, name, content string) string {
	id := testrepo.Git(m.t, m.repo, content, "hash-object", "-w", "--stdin")
	return mode + " blob " + id + "\t" + name
}

func (m maker) file(name, content string) string { return m.blob(modeFile, name, content) }

func (m maker) link(name, target string) string { return m.blob(modeLink, name, target) }

func (m maker) tree(lines ...string) string {
	return testrepo.Git(m.t, m.repo, strings.Join(lines, "\x00")+"\x00", "mktree", "-z")
}

func (m maker) folder(name string, lines ...string) string {
	return "040000 tree " + m.tree(lines...) + "\t" + name
}

// prepare makes a marketplace with the package plugins/a and the extra entries, and prepares it.
func prepare(t *testing.T, inRoot, inPackage func(maker) []string) error {
	t.Helper()
	testrepo.Isolate(t)
	m := maker{t, t.TempDir()}
	testrepo.Git(t, m.repo, "", "init", "--quiet", "--bare", ".")
	own := []string{m.folder("skills", m.folder("s", m.file("SKILL.md", "skill")))}
	if inPackage != nil {
		own = append(own, inPackage(m)...)
	}
	lines := []string{
		m.folder(".claude-plugin", m.file("marketplace.json",
			`{"name":"m","plugins":[{"name":"a","source":"./plugins/a"}]}`)),
		m.folder("plugins", m.folder("a", own...), m.folder("b", m.file("shared", "x"))),
		m.file("top", "x"),
	}
	if inRoot != nil {
		lines = append(lines, inRoot(m)...)
	}
	commit := testrepo.Git(t, m.repo, "", "commit-tree", "-m", "test", m.tree(lines...))
	testrepo.Git(t, m.repo, "", "update-ref", "HEAD", commit)

	home, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := home.Prepare(context.Background(), m.repo, "")
	if err != nil {
		return err
	}
	if err := candidate.Close(); err != nil {
		t.Fatal(err)
	}
	return nil
}

func TestRefusedPathsAndLinks(t *testing.T) {
	root := func(entries func(maker) []string) []func(maker) []string { return []func(maker) []string{entries, nil} }
	own := func(entries func(maker) []string) []func(maker) []string { return []func(maker) []string{nil, entries} }
	one := func(line func(maker) string) func(maker) []string {
		return func(m maker) []string { return []string{line(m)} }
	}
	file := func(name string) func(maker) []string {
		return one(func(m maker) string { return m.file(name, "x") })
	}
	folder := func(name string) func(maker) []string {
		return one(func(m maker) string { return m.folder(name, m.file("x", "x")) })
	}
	link := func(name, target string) func(maker) []string {
		return one(func(m maker) string { return m.link(name, target) })
	}
	refused := map[string]struct {
		entries []func(maker) []string
		reason  string
	}{
		"dot dot folder":       {root(folder("..")), `the part ".."`},
		"dot folder":           {root(folder(".")), `the part "."`},
		"git folder":           {root(folder(".git")), ".git part"},
		"git folder, capitals": {own(folder(".GiT")), ".git part"},
		"git file":             {root(file(".git")), ".git part"},
		"control character":    {root(file("a\x01b")), "control characters"},
		"two letter cases":     {root(func(m maker) []string { return []string{m.file("readme", "1"), m.file("README", "2")} }), "letter case"},
		"folder and link, letter case": {root(func(m maker) []string {
			return []string{m.folder("d", m.file("x", "x")), m.link("D", "plugins")}
		}), "letter case"},
		"the same path twice": {root(func(m maker) []string {
			return []string{m.link("twice", "top"), m.folder("twice", m.file("x", "x"))}
		}), "twice"},
		"absolute link":                           {root(link("l", "/etc/passwd")), "is absolute"},
		"link out of the tree":                    {root(link("l", "../outside")), "leaves the marketplace"},
		"link out, deeper":                        {root(link("l", "plugins/../../outside")), "leaves the marketplace"},
		"link to the tree's parent":               {root(link("l", "..")), "leaves the marketplace"},
		"link that leaves by a link":              {root(func(m maker) []string { return []string{m.link("d", "."), m.link("e", "d/..")} }), "leaves the marketplace"},
		"link to nothing":                         {root(link("l", "gone")), "points to nothing"},
		"link with other case":                    {root(link("l", "TOP")), "points to nothing"},
		"link through a file":                     {root(link("l", "top/..")), "points to nothing"},
		"link loop":                               {root(func(m maker) []string { return []string{m.link("x", "y"), m.link("y", "x")} }), "loop"},
		"link out of the package to the root":     {own(link("l", "../..")), "goes round in the repository"},
		"link out of the package to a parent":     {own(link("l", "..")), "goes round in the repository"},
		"link out of the package to .git":         {own(link("l", "../../.git")), "points to nothing"},
		"link out of the package and of the tree": {own(link("l", "../../../x")), "leaves the marketplace"},
		"folders that hold links to each other": {[]func(maker) []string{
			func(m maker) []string {
				return []string{
					m.folder("x", m.link("y", "../z")), m.folder("z", m.link("x", "../x")),
				}
			},
			func(m maker) []string { return []string{m.link("l", "../../x")} },
		}, "goes round in the repository"},
	}
	for name, test := range refused {
		t.Run(name, func(t *testing.T) {
			err := prepare(t, test.entries[0], test.entries[1])
			if err == nil || !strings.Contains(err.Error(), test.reason) {
				t.Errorf("want an error with %q, got %v", test.reason, err)
			}
		})
	}
	accepted := map[string][]func(maker) []string{
		"names with dots": root(func(m maker) []string {
			return []string{m.file("..a", "1"), m.file("a..b", "2"), m.folder(".github", m.file("x", "x"))}
		}),
		"two names":                    root(func(m maker) []string { return []string{m.file("a", "1"), m.file("b", "2")} }),
		"link to a file":               root(link("l", "top")),
		"link up inside the tree":      own(link("l", "skills/s/../s/SKILL.md")),
		"link to a folder":             own(link("l", "skills")),
		"link into a package":          root(link("l", "plugins/b/shared")),
		"link inside a link's folder":  own(func(m maker) []string { return []string{m.link("here", "."), m.link("l", "here/skills")} }),
		"link out of the package":      own(link("l", "../b/shared")),
		"link that leaves and returns": own(link("l", "../a/skills")),
		"link out of the package by a link": own(func(m maker) []string {
			return []string{m.link("here", "."), m.link("l", "here/../b")}
		}),
		"submodule": root(one(func(m maker) string {
			return "160000 commit 1111111111111111111111111111111111111111\tvendor"
		})),
	}
	for name, entries := range accepted {
		t.Run("accept "+name, func(t *testing.T) {
			if err := prepare(t, entries[0], entries[1]); err != nil {
				t.Error(err)
			}
		})
	}
}

// Git cannot make these paths with mktree.
func TestCheckPaths(t *testing.T) {
	for _, name := range []string{"/etc/passwd", "a//b", "a/../b", "a/./b", "a/", "a/\xff", strings.Repeat("a", maxPath+1), strings.Repeat("a/", maxParts) + "a"} {
		if err := checkPaths([]entry{{path: name, mode: modeFile}}); err == nil {
			t.Errorf("%q must be refused", name)
		}
	}
	if err := checkPaths([]entry{{path: strings.Repeat("a/", maxParts-1) + "a", mode: modeFile}}); err != nil {
		t.Error(err)
	}
	good := []entry{{path: "a/b", mode: modeFile}, {path: "a/c", mode: modeExec}, {path: "d", mode: modeGroupFile}}
	if err := checkPaths(good); err != nil {
		t.Error(err)
	}
	if err := checkPaths([]entry{{path: "a", mode: "100600"}}); err == nil {
		t.Error("an unknown mode must be refused")
	}
}

func TestLimits(t *testing.T) {
	add := func(count int, size int64) error {
		var total limits
		for range count {
			if err := total.add("x", size); err != nil {
				return err
			}
		}
		return nil
	}
	if err := add(maxFiles, 1); err != nil {
		t.Error(err)
	}
	if err := add(maxFiles+1, 0); err == nil {
		t.Error("too many files must be refused")
	}
	if err := add(1, maxFileBytes); err != nil {
		t.Error(err)
	}
	if err := add(1, maxFileBytes+1); err == nil {
		t.Error("a large file must be refused")
	}
	if err := add(4, maxFileBytes); err != nil {
		t.Error(err)
	}
	if err := add(5, maxFileBytes); err == nil {
		t.Error("a large total must be refused")
	}
}

func TestHostileNamesWriteNothing(t *testing.T) {
	beech := testrepo.Isolate(t)
	home, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../up", "$(reboot)", ".", ".."} {
		for _, market := range []string{
			`{"name":"` + name + `","plugins":[]}`,
			`{"name":"m","plugins":[{"name":"` + name + `","source":"./a"}]}`,
			`{"name":"m","plugins":[{"name":"a","source":"./a","version":"` + name + `"}]}`,
		} {
			repo := testrepo.New(t, map[string]string{".claude-plugin/marketplace.json": market, "a/x": "x"})
			if candidate, err := home.Prepare(context.Background(), repo, ""); err == nil {
				t.Errorf("%s must be refused: %+v", market, candidate.Snapshot)
			}
		}
	}
	if _, err := os.Lstat(beech); !os.IsNotExist(err) {
		t.Errorf("nothing may be written: %v", err)
	}
	if found, err := filepath.Glob(filepath.Join(filepath.Dir(beech), "*")); err != nil || len(found) != 0 {
		t.Errorf("nothing may be written next to the home folder: %v %v", found, err)
	}
}

// macOS treats two Unicode spellings as one name, so a folder in one could be written through a link in the other.
func TestSameNameInTwoUnicodeForms(t *testing.T) {
	const composed, decomposed = "\u00e9", "e\u0301"
	cases := map[string]func(maker) []string{
		"link and folder": func(m maker) []string {
			return []string{m.link(decomposed, "."), m.folder(composed, m.link("l", ".."))}
		},
		"two folders": func(m maker) []string {
			return []string{m.folder(decomposed, m.file("x", "1")), m.folder(composed, m.file("y", "2"))}
		},
		"two files": func(m maker) []string { return []string{m.file(decomposed, "1"), m.file(composed, "2")} },
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			err := prepare(t, entries, nil)
			// Linux keeps the two names apart, so the commit is safe there.
			if refused := runtime.GOOS == "darwin"; refused != (err != nil) {
				t.Errorf("refused: want %v, got %v", refused, err)
			}
		})
	}
}
