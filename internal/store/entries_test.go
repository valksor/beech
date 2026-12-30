package store

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/testrepo"
)

// bed is a skill file whose text names where it is from.
func bed(text string) string { return "---\ndescription: a bed\n---\n" + text + "\n" }

// otherRepo has a package at its root and one in "plugins/beds", and another text on the branch "side".
func otherRepo(t *testing.T) (repo, first, side string) {
	t.Helper()
	repo = testrepo.New(t, map[string]string{
		"skills/s/SKILL.md": bed("first"), "plugins/beds/skills/t/SKILL.md": bed("sub"),
	})
	head := func() string { return testrepo.Git(t, repo, "", "rev-parse", "HEAD") }
	first = head()
	testrepo.Git(t, repo, "", "checkout", "--quiet", "-b", "side")
	testrepo.Write(t, repo, map[string]string{"skills/s/SKILL.md": bed("side")})
	testrepo.Commit(t, repo)
	side = head()
	testrepo.Git(t, repo, "", "checkout", "--quiet", "main")
	testrepo.Write(t, repo, map[string]string{"skills/s/SKILL.md": bed("second")})
	testrepo.Commit(t, repo)
	return repo, first, side
}

// entry is one package of another repository. source is the object without its braces.
func remoteEntry(name, source string) string {
	return fmt.Sprintf(`{"name": %q, "source": {%s}}`, name, source)
}

func byURL(address string, more ...string) string {
	return strings.Join(append([]string{fmt.Sprintf(`"source": "url", "url": %q`, address)}, more...), ", ")
}

func marketOf(t *testing.T, entries ...string) string {
	t.Helper()
	files := testrepo.Market("m")
	files[".claude-plugin/marketplace.json"] = `{"name": "m", "plugins": [{"name": "a", "source": "./a"}, ` +
		strings.Join(entries, ", ") + `]}`
	return testrepo.New(t, files)
}

func packageOf(t *testing.T, snapshot Snapshot, name string) pkgformat.Package {
	t.Helper()
	found := slices.IndexFunc(snapshot.Marketplace.Packages, func(p pkgformat.Package) bool { return p.Name == name })
	if found < 0 {
		t.Fatalf("no package %q", name)
	}
	return snapshot.Marketplace.Packages[found]
}

func copied(t *testing.T, snapshot Snapshot, name, file string) string {
	t.Helper()
	pkg := packageOf(t, snapshot, name)
	if pkg.Unavailable != "" {
		t.Fatalf("%s: %s", name, pkg.Unavailable)
	}
	return read(t, PackageDir(snapshot.Dir, "m", name, pkg.Version), file)
}

func TestEntriesOfOtherRepositories(t *testing.T) {
	testrepo.Isolate(t)
	other, first, side := otherRepo(t)
	second := testrepo.Git(t, other, "", "rev-parse", "HEAD")
	repo := marketOf(t,
		remoteEntry("whole", byURL(other)),
		remoteEntry("sub", fmt.Sprintf(`"source": "git-subdir", "url": %q, "path": "./plugins/beds"`, other)),
		remoteEntry("byref", byURL(other, `"ref": "side"`)),
		remoteEntry("bysha", byURL(other, fmt.Sprintf(`"sha": %q`, first))),
		remoteEntry("both", byURL(other, `"ref": "side"`, fmt.Sprintf(`"sha": %q`, first))),
		remoteEntry("gone", byURL(other, `"ref": "no-such-branch"`, fmt.Sprintf(`"sha": %q`, side))),
	)
	home := open(t)
	snapshot := add(t, home, repo)

	for name, want := range map[string]struct{ file, text, commit string }{
		"whole": {"skills/s/SKILL.md", "second", second},
		"sub":   {"skills/t/SKILL.md", "sub", second},
		"byref": {"skills/s/SKILL.md", "side", side},
		"bysha": {"skills/s/SKILL.md", "first", first},
		"both":  {"skills/s/SKILL.md", "first", first},
		"gone":  {"skills/s/SKILL.md", "side", side},
	} {
		pkg := packageOf(t, snapshot, name)
		if got := copied(t, snapshot, name, want.file); got != bed(want.text) {
			t.Errorf("%s: %q", name, got)
		}
		if pkg.Origin.Commit != want.commit || pkg.Version != want.commit[:12] || !pkg.VersionFromCommit || pkg.Dir != "" ||
			len(pkg.Items) != 1 {
			t.Errorf("%s: %+v %+v", name, pkg, pkg.Origin)
		}
		if !slices.Contains(snapshot.Commits, Commit{Source: other, Commit: want.commit, Package: name}) {
			t.Errorf("%s: %+v", name, snapshot.Commits)
		}
	}
	// Only the folder is copied, and nothing of an entry is in the marketplace folder.
	sub := PackageDir(snapshot.Dir, "m", "sub", second[:12])
	for _, absent := range []string{
		filepath.Join(sub, "plugins"), filepath.Join(snapshot.Dir, "marketplaces", "m", "skills"),
		filepath.Join(snapshot.Dir, staged),
	} {
		if _, err := os.Stat(absent); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v", absent, err)
		}
	}

	same := fetched(t, home, "m")
	if same.Snapshot.ID != snapshot.ID || same.Snapshot.Digest != snapshot.Digest {
		t.Errorf("the same commits give %s %s, not %s %s",
			same.Snapshot.ID, same.Snapshot.Digest, snapshot.ID, snapshot.Digest)
	}
}

// A server that does not give a commit by its name still has it in the history of the ref.
func TestEntryCommitThatTheServerDoesNotGiveByName(t *testing.T) {
	testrepo.Isolate(t)
	other, first, _ := otherRepo(t)
	testrepo.Write(t, os.Getenv("HOME"), map[string]string{".gitconfig": "[protocol]\n\tversion = 0\n"})
	repo := marketOf(t,
		remoteEntry("old", byURL(other, fmt.Sprintf(`"sha": %q`, first))),
		remoteEntry("absent", byURL(other, fmt.Sprintf(`"sha": %q`, strings.Repeat("a", 40)))),
	)
	snapshot := add(t, open(t), repo)
	if got := copied(t, snapshot, "old", "skills/s/SKILL.md"); got != bed("first") {
		t.Errorf("%q", got)
	}
	if got := packageOf(t, snapshot, "absent").Unavailable; !strings.Contains(got, "has no commit "+strings.Repeat("a", 40)) {
		t.Errorf("%q", got)
	}
}

func TestHostileEntries(t *testing.T) {
	testrepo.Isolate(t)
	marker := filepath.Join(t.TempDir(), "ran")
	testrepo.Write(t, os.Getenv("HOME"), map[string]string{".gitconfig": "[filter \"planted\"]\n\tsmudge = touch " +
		marker + "; cat\n\tclean = cat\n\trequired = true\n"})
	other := testrepo.New(t, map[string]string{
		".gitattributes": "* filter=planted\n", "secret.txt": "outside\n",
		"plugins/beds/skills/t/SKILL.md": bed("sub"), "plugins/out/skills/t/SKILL.md": bed("out"),
		"file": "x",
	})
	if err := os.Symlink("../../secret.txt", filepath.Join(other, "plugins", "out", "kept")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(other, "plugins", "gone"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../../secret.txt", filepath.Join(other, "plugins", "gone", "leak")); err != nil {
		t.Fatal(err)
	}
	testrepo.Git(t, other, "", "add", "--all")
	testrepo.Git(t, other, "", "update-index", "--add", "--cacheinfo",
		"160000,"+strings.Repeat("1", 40)+",plugins/beds/module")
	testrepo.Git(t, other, "", "commit", "--quiet", "--message", "links")
	folder := func(path string) string {
		return fmt.Sprintf(`"source": "git-subdir", "url": %q, "path": %q`, other, path)
	}
	refused := map[string]struct{ source, want string }{
		"up":        {folder("../x"), "leaves the repository"},
		"inside-up": {folder("plugins/../../x"), "leaves the repository"},
		"absolute":  {folder("/etc"), "leaves the repository"},
		"nopath":    {folder(""), `has no "path"`},
		"missing":   {folder("plugins/none"), `no folder "plugins/none"`},
		"afile":     {folder("file"), `no folder "file"`},
		"leak":      {folder("plugins/gone"), "leaves the repository"},
		"option":    {byURL("--upload-pack=touch " + marker), `starts with "-"`},
		"refoption": {byURL(other, `"ref": "--upload-pack=x"`), "is not a valid ref"},
		"http":      {byURL("http://garden.invalid/x.git"), "is not supported"},
		"ext":       {byURL("ext::sh -c touch"), "is not supported"},
		"file":      {byURL("file://" + other), "is not supported"},
		"password":  {byURL("https://u:hidden@garden.invalid/x.git"), "has a password"},
		"badsha":    {byURL(other, `"sha": "main"`), `"sha" must be`},
		"badrepo":   {`"source": "github", "repo": "-x/y"`, "owner/repo"},
		"npm":       {`"source": "npm", "package": "file:../x"`, `needs the name of a package`},
		"pip":       {`"source": "pip", "package": "x"`, `source kind "pip" is not supported yet`},
	}
	entries := []string{
		remoteEntry("module", folder("plugins/beds")), remoteEntry("out", folder("plugins/out")),
	}
	for name, c := range refused {
		entries = append(entries, remoteEntry(name, c.source))
	}
	snapshot := add(t, open(t), marketOf(t, entries...))

	for name, c := range refused {
		if got := packageOf(t, snapshot, name).Unavailable; !strings.Contains(got, c.want) ||
			strings.Contains(got, "hidden") || strings.Contains(got, "\n") {
			t.Errorf("%s: %q", name, got)
		}
	}
	// A link that stays in the repository is a real copy.
	kept := filepath.Join(PackageDir(snapshot.Dir, "m", "out", packageOf(t, snapshot, "out").Version), "kept")
	if info, err := os.Lstat(kept); err != nil || !info.Mode().IsRegular() || testrepo.Read(t, kept) != "outside\n" {
		t.Errorf("%v: %v", err, info)
	}
	module := packageOf(t, snapshot, "module")
	want := []pkgformat.Component{{Kind: "submodule", Name: "module"}}
	if module.Unavailable != "" || !slices.EqualFunc(module.Components, want,
		func(a, b pkgformat.Component) bool { return a.Kind == b.Kind && a.Name == b.Name }) {
		t.Errorf("%+v", module)
	}
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a program of the settings ran: %v", err)
	}
}

// A marketplace from a server must not make Beech read a repository of this computer.
func TestEntryFolderOfAServerMarketplace(t *testing.T) {
	other, _, _ := otherRepo(t)
	origin := &pkgformat.Origin{Address: other}
	dir := filepath.Join(t.TempDir(), "r")
	if _, _, err := fetchEntry(bg, dir, origin, false); err == nil || !strings.Contains(err.Error(), "only a marketplace") {
		t.Errorf("%v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Git ran: %v", err)
	}
	if _, _, err := fetchEntry(bg, dir, origin, true); err != nil {
		t.Errorf("a local marketplace: %v", err)
	}
}

func TestGitHubAddresses(t *testing.T) {
	short := &pkgformat.Origin{Address: pkgformat.GitHubAddress("garden/tools"), GitHub: "garden/tools"}
	want := []string{"https://github.com/garden/tools.git", "git@github.com:garden/tools.git"}
	if got := addresses(short); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	for _, address := range want {
		if err := checkAddress(address); err != nil {
			t.Error(err)
		}
	}
	if got := addresses(&pkgformat.Origin{Address: "https://garden.invalid/x.git"}); len(got) != 1 {
		t.Errorf("%q", got)
	}
	for text, want := range map[string]bool{
		"fatal: could not read Username for 'https://github.com': terminal prompts disabled": true,
		"remote: Repository not found.":                     true,
		"fatal: unable to access: Could not resolve host":   false,
		"fatal: couldn't find remote ref refs/heads/absent": false,
	} {
		if noAccess(errors.New(text)) != want {
			t.Error(text)
		}
	}
}

func TestUnreachableRepository(t *testing.T) {
	testrepo.Isolate(t)
	other, _, _ := otherRepo(t)
	absent := filepath.Join(t.TempDir(), "absent")
	repo := marketOf(t, remoteEntry("beds", byURL(other)), remoteEntry("never", byURL(absent)))
	home := open(t)
	snapshot := add(t, home, repo)
	if copied(t, snapshot, "beds", "skills/s/SKILL.md") != bed("second") || packageOf(t, snapshot, "a").Unavailable != "" {
		t.Error("the other packages are not there")
	}
	if got := packageOf(t, snapshot, "never").Unavailable; !strings.Contains(got, "is not a folder") {
		t.Errorf("%q", got)
	}
	// What was never there does not block an update.
	commit(t, repo, "new text")
	snapshot = update(t, home, "m")

	if err := os.Rename(other, other+"-gone"); err != nil {
		t.Fatal(err)
	}
	commit(t, repo, "newer text")
	before := source(t, home, "m")
	_, err := home.PrepareUpdate(bg, "m")
	if err == nil || !strings.Contains(err.Error(), `repository of the package "beds" cannot be read`) {
		t.Errorf("%v", err)
	}
	if after := source(t, home, "m"); after.Active != before.Active || after.Previous != before.Previous {
		t.Errorf("%+v", after)
	}
	kept, err := home.Load("m")
	if err != nil || kept.ID != snapshot.ID || copied(t, kept, "beds", "skills/s/SKILL.md") != bed("second") {
		t.Errorf("%v %s", err, kept.ID)
	}
}

func TestUpdateAndRollbackOfBothRepositories(t *testing.T) {
	testrepo.Isolate(t)
	other, _, _ := otherRepo(t)
	repo := marketOf(t, remoteEntry("beds", byURL(other)))
	home := open(t)
	old := add(t, home, repo)

	testrepo.Write(t, other, map[string]string{"skills/s/SKILL.md": bed("third")})
	testrepo.Commit(t, other)
	found := fetched(t, home, "m")
	if found.Snapshot.ID == old.ID {
		t.Fatal("a commit of the other repository must give another snapshot")
	}
	diff, err := found.Diff(bg, old)
	if err != nil || !strings.Contains(string(diff), "a/beds/skills/s/SKILL.md") ||
		!strings.Contains(string(diff), "-second\n+third") {
		t.Errorf("%v\n%s", err, diff)
	}
	changes, err := Compare(old, found.Snapshot)
	if err != nil || len(changes) != 1 || changes[0].Name != "beds" || changes[0].Old.Version != "" {
		t.Errorf("%v %+v", err, changes)
	}
	if err := home.Activate(bg, found); err != nil {
		t.Fatal(err)
	}
	rollback(t, home, "m")
	back, err := home.Load("m")
	if err != nil || back.ID != old.ID || copied(t, back, "beds", "skills/s/SKILL.md") != bed("second") {
		t.Errorf("%v %s", err, back.ID)
	}
}

// rewrite changes snapshot.json of the active snapshot as an earlier Beech could have left it.
func rewrite(t *testing.T, snapshot Snapshot, edit func(map[string]any)) {
	t.Helper()
	legacySnapshot(t, open(t), snapshot)
	file := filepath.Join(snapshot.Dir, snapshotFile)
	var stored map[string]any
	if err := json.Unmarshal([]byte(read(t, file)), &stored); err != nil {
		t.Fatal(err)
	}
	edit(stored)
	data, err := json.Marshal(stored, jsontext.WithIndent("  "))
	if err := errors.Join(err, os.Chmod(snapshot.Dir, 0o700), os.Chmod(file, 0o600),
		os.WriteFile(file, data, 0o600)); err != nil {
		t.Fatal(err)
	}
}

// legacySnapshot removes the approval record that an older Beech would not have written.
func legacySnapshot(t *testing.T, home Store, snapshot Snapshot) {
	t.Helper()
	current, err := home.state()
	if err != nil {
		t.Fatal(err)
	}
	market, folder := filepath.Base(filepath.Dir(snapshot.Dir)), filepath.Base(snapshot.Dir)
	seen := current.Marketplaces[market]
	switch folder {
	case seen.Active:
		seen.ActiveApproval = snapshotApproval{}
	case seen.Previous:
		seen.PreviousApproval = snapshotApproval{}
	default:
		t.Fatalf("%s is not a legacy snapshot path for %s", folder, market)
	}
	current.Marketplaces[market] = seen
	if err := WriteJSON(home.stateFile(), current); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotOfAnEarlierFormat(t *testing.T) {
	testrepo.Isolate(t)
	other, _, _ := otherRepo(t)
	repo := marketOf(t, remoteEntry("beds", byURL(other)))
	home := open(t)
	built := add(t, home, repo)
	stored, err := home.Load("m")
	if err != nil {
		t.Fatal(err)
	}

	rewrite(t, stored, func(m map[string]any) { m["format"] = 2 })
	again, err := home.Load("m")
	if err != nil {
		t.Fatal(err)
	}
	was, is := packageOf(t, stored, "beds"), packageOf(t, again, "beds")
	if is.Version != was.Version || *is.Origin != *was.Origin || !is.VersionFromCommit || len(is.Items) != 1 ||
		!packageOf(t, again, "a").VersionFromCommit || !slices.Equal(again.Commits, built.Commits) {
		t.Errorf("%+v %+v", is, is.Origin)
	}

	// An earlier Beech did not read other repositories, so it kept nothing of them.
	rewrite(t, stored, func(m map[string]any) {
		delete(m["marketplace"].(map[string]any), "packages")
		m["commits"] = m["commits"].([]any)[:1]
	})
	again, err = home.Load("m")
	if err != nil || !strings.Contains(packageOf(t, again, "beds").Unavailable, "no copy") {
		t.Errorf("%v %+v", err, again.Marketplace.Packages)
	}
	commit(t, repo, "new text")
	if got := copied(t, update(t, home, "m"), "beds", "skills/s/SKILL.md"); got != bed("second") {
		t.Errorf("%q", got)
	}
}
