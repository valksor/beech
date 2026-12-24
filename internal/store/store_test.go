package store

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/valksor/beech/internal/testrepo"
)

func open(t *testing.T) Store {
	t.Helper()
	home, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	return home
}

func candidate(t *testing.T, home Store, repo, ref string) *Candidate {
	t.Helper()
	found, err := home.Prepare(context.Background(), repo, ref)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := found.Close(); err != nil {
			t.Error(err)
		}
	})
	return found
}

func add(t *testing.T, home Store, repo string) Snapshot {
	t.Helper()
	found := candidate(t, home, repo, "")
	if err := home.Activate(context.Background(), found); err != nil {
		t.Fatal(err)
	}
	return found.Snapshot
}

func read(t *testing.T, path ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(path...))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSnapshotLayout(t *testing.T) {
	beech := testrepo.Isolate(t)
	repo := testrepo.Example(t)
	home := open(t)
	snapshot := add(t, home, repo)

	commit := testrepo.Git(t, repo, "", "rev-parse", "HEAD")
	if len(snapshot.ID) != 32 || snapshot.ID != snapshotID([]Commit{{Source: repo, Commit: commit}}) {
		t.Errorf("ID %q", snapshot.ID)
	}
	dir := filepath.Join(beech, "store", "garden", snapshot.ID)
	for _, file := range []string{
		"snapshot.json",
		"marketplaces/garden/.claude-plugin/marketplace.json",
		"marketplaces/garden/plugins/tools/skills/pruning/SKILL.md",
		"cache/garden/tools/1.2.0/skills/pruning/scripts/count.sh",
		"cache/garden/seeds/" + commit[:12] + "/hooks/hooks.json",
	} {
		if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
			t.Error(err)
		}
	}
	err := filepath.WalkDir(dir, func(name string, found fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := found.Info()
		if err != nil {
			return err
		}
		want := fs.FileMode(0o444)
		if found.IsDir() || filepath.Ext(name) == ".sh" || filepath.Base(name) == "rows" {
			want = 0o555
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s has mode %o, want %o", name, info.Mode().Perm(), want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]fs.FileMode{beech: 0o700, filepath.Join(beech, "state.json"): 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s has mode %o, want %o", path, info.Mode().Perm(), want)
		}
	}
	loaded, err := home.Load("garden")
	if err != nil {
		t.Fatal(err)
	}
	// JSON keeps no difference between an empty list and no list.
	if loaded.ID != snapshot.ID || loaded.Digest != snapshot.Digest ||
		!reflect.DeepEqual(loaded.Marketplace, snapshot.Marketplace) {
		t.Errorf("loaded:\n%+v\nbuilt:\n%+v", loaded, snapshot)
	}
	if got, err := digest(dir); err != nil || got != snapshot.Digest {
		t.Errorf("the digest of the stored folder leaves out snapshot.json: %s %v", got, err)
	}

	// The same commit gives the same snapshot in another home folder.
	first := read(t, dir, "snapshot.json")
	t.Setenv("BEECH_HOME", filepath.Join(t.TempDir(), "second"))
	other := open(t)
	t.Cleanup(func() {
		if err := removeAll(other.dir); err != nil {
			t.Error(err)
		}
	})
	again := add(t, other, repo)
	if again.ID != snapshot.ID || again.Digest != snapshot.Digest ||
		read(t, other.dir, "store", "garden", again.ID, "snapshot.json") != first {
		t.Errorf("the second build differs: %s %s", again.ID, again.Digest)
	}
}

func TestDigestSeesEachChange(t *testing.T) {
	testrepo.Isolate(t)
	dir := t.TempDir()
	testrepo.Write(t, dir, map[string]string{"a": "1", "b": "2"})
	seen := map[string]bool{}
	changed := func(change func() error) {
		t.Helper()
		if err := change(); err != nil {
			t.Fatal(err)
		}
		sum, err := digest(dir)
		if err != nil {
			t.Fatal(err)
		}
		if seen[sum] {
			t.Error("a change kept the digest")
		}
		seen[sum] = true
	}
	changed(func() error { return nil })
	changed(func() error { return os.WriteFile(filepath.Join(dir, "a"), []byte("3"), 0o600) })
	changed(func() error { return os.Chmod(filepath.Join(dir, "a"), 0o700) })
	changed(func() error { return os.Rename(filepath.Join(dir, "a"), filepath.Join(dir, "c")) })
	changed(func() error { return os.Symlink("b", filepath.Join(dir, "l")) })
}

func TestNothingFromTheRepositoryRuns(t *testing.T) {
	beech := testrepo.Isolate(t)
	ran := filepath.Join(t.TempDir(), "ran")
	script := "#!/bin/sh\necho x >> '" + ran + "'\n"

	files := testrepo.Market("m")
	files[".gitattributes"] = "* filter=mark text eol=crlf ident\nhidden export-ignore\n"
	files["hidden"] = "still here\n"
	files["a/notes"] = "one\ntwo\n$Id$\n"
	repo := testrepo.New(t, files)
	testrepo.Git(t, repo, "", "update-index", "--add", "--cacheinfo",
		"160000,"+testrepo.Git(t, repo, "", "rev-parse", "HEAD")+",vendor/lib")
	testrepo.Git(t, repo, "", "commit", "--quiet", "--message", "submodule")

	hooks := t.TempDir()
	for _, hook := range []string{"reference-transaction", "post-checkout", "post-merge", "pre-auto-gc"} {
		for _, dir := range []string{hooks, filepath.Join(repo, ".git", "hooks")} {
			testrepo.Write(t, dir, map[string]string{hook: script})
			if err := os.Chmod(filepath.Join(dir, hook), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	// The user's own configuration stays, and it must not make the repository's files run or change.
	testrepo.Write(t, os.Getenv("HOME"), map[string]string{".gitconfig": "[core]\n\thooksPath = " + hooks +
		"\n\tautocrlf = true\n[filter \"mark\"]\n\tsmudge = echo x >> '" + ran + "'; cat\n\tclean = cat\n"})

	snapshot := add(t, open(t), repo)
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("something ran: %v", read(t, ran))
	}
	tree := filepath.Join(beech, "store", "m", snapshot.ID, "marketplaces", "m")
	for _, file := range []string{"hidden", "a/notes", ".gitattributes", "a/skills/s/SKILL.md"} {
		if got := read(t, tree, file); got != files[file] {
			t.Errorf("%s is %q, want %q", file, got, files[file])
		}
	}
	if _, err := os.Lstat(filepath.Join(tree, "vendor")); !os.IsNotExist(err) {
		t.Errorf("a submodule must not be fetched: %v", err)
	}
	unsupported := snapshot.Marketplace.Unsupported
	if len(unsupported) != 1 || unsupported[0].Kind != "submodule" || unsupported[0].Name != "vendor/lib" {
		t.Errorf("unsupported: %+v", unsupported)
	}

	// The setup can fire: a normal clone runs it.
	testrepo.Git(t, t.TempDir(), "", "clone", "--quiet", repo, "clone")
	testrepo.Git(t, repo, "", "update-ref", "refs/heads/probe", "HEAD")
	if _, err := os.Stat(ran); err != nil {
		t.Error("the test hooks never run, so the test proves nothing")
	}
}

func TestRefAndLinks(t *testing.T) {
	beech := testrepo.Isolate(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	testrepo.Git(t, repo, "", "switch", "--quiet", "--create", "side")
	if err := os.Symlink("skills/s/SKILL.md", filepath.Join(repo, "a", "link")); err != nil {
		t.Fatal(err)
	}
	testrepo.Commit(t, repo)
	side := testrepo.Git(t, repo, "", "rev-parse", "HEAD")
	testrepo.Git(t, repo, "", "switch", "--quiet", "main")

	home := open(t)
	found := candidate(t, home, repo, "side")
	if found.Snapshot.Commits[0].Commit != side {
		t.Fatalf("fetched %s, want the side branch %s", found.Snapshot.Commits[0].Commit, side)
	}
	if err := home.Activate(context.Background(), found); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(beech, "store", "m", found.Snapshot.ID)
	for _, path := range []string{"marketplaces/m/a/link", "cache/m/a/" + side[:12] + "/link"} {
		target, err := os.Readlink(filepath.Join(dir, path))
		if err != nil || target != "skills/s/SKILL.md" || read(t, dir, path) == "" {
			t.Errorf("%s: %q %v", path, target, err)
		}
	}
	sources, err := home.Sources()
	if err != nil || sources["m"].choice() != (Source{Address: repo, Ref: "side", Active: found.Snapshot.ID}).choice() {
		t.Errorf("%+v %v", sources, err)
	}
	if _, err := home.Prepare(context.Background(), repo, "gone"); err == nil {
		t.Error("an unknown ref must be refused")
	}
}

func TestPackageFolderByLinkAndByOtherSpelling(t *testing.T) {
	beech := testrepo.Isolate(t)
	files := testrepo.Market("m")
	files[".claude-plugin/marketplace.json"] = `{"name":"m","plugins":[
		{"name":"linked","source":"./link","version":"1"},{"name":"spelled","source":"./A","version":"1"}]}`
	repo := testrepo.New(t, files)
	if err := os.Symlink("a", filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	testrepo.Commit(t, repo)

	snapshot := add(t, open(t), repo)
	linked, spelled := snapshot.Marketplace.Packages[0], snapshot.Marketplace.Packages[1]
	if linked.Dir != "a" || len(linked.Items) != 1 {
		t.Errorf("a linked folder is a package: %+v", linked)
	}
	read(t, beech, "store", "m", snapshot.ID, "cache", "m", "linked", "1", "skills", "s", "SKILL.md")
	// macOS finds "a" as "A", but the copy of the commit's files would be empty.
	if spelled.Unavailable == "" || len(spelled.Items) != 0 {
		t.Errorf("the commit has no folder A: %+v", spelled)
	}
}

func TestSecondSourceWithTheSameName(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	early := candidate(t, home, testrepo.New(t, testrepo.Market("GARDEN")), "")
	add(t, home, testrepo.New(t, testrepo.Market("garden")))
	before := read(t, home.stateFile())

	for _, name := range []string{"garden", "Garden"} {
		_, err := home.Prepare(context.Background(), testrepo.New(t, testrepo.Market(name)), "")
		if err == nil || !strings.Contains(err.Error(), "already added") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Another command can add the name while a person reads the question.
	if err := home.Activate(context.Background(), early); err == nil {
		t.Error("the second activation must be refused")
	}
	if read(t, home.stateFile()) != before {
		t.Error("state.json changed")
	}
	add(t, home, testrepo.New(t, testrepo.Market("garden2")))
}

// stopAfter is a context that is cancelled after some files are written.
type stopAfter struct {
	context.Context
	left *int
}

func (s stopAfter) Err() error {
	if *s.left--; *s.left < 0 {
		return context.Canceled
	}
	return nil
}

func TestInterruptedBuild(t *testing.T) {
	beech := testrepo.Isolate(t)
	home := open(t)
	found := candidate(t, home, testrepo.Example(t), "")
	dir := filepath.Join(beech, "store", "garden")

	files := 5
	err := home.Activate(stopAfter{context.Background(), &files}, found)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want a cancelled build, got %v", err)
	}
	sources, err := home.Sources()
	if err != nil || len(sources) != 0 {
		t.Errorf("no snapshot may be active: %v %v", sources, err)
	}
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Errorf("left behind: %v %v", left, err)
	}

	// A crash runs no cleanup.
	testrepo.Write(t, beech, map[string]string{
		"store/garden/.tmp-crash/marketplaces/half":   "x",
		"store/garden/" + found.Snapshot.ID + "/half": "x",
		"store/other/.tmp-crash/half":                 "x",
		"store/.DS_Store":                             "x",
		"state.json.tmp-crash":                        "{",
	})
	for _, path := range []string{"store/garden/.tmp-crash/marketplaces", "store/garden/.tmp-crash", "store/other/.tmp-crash"} {
		if err := os.Chmod(filepath.Join(beech, path), 0o555); err != nil {
			t.Fatal(err)
		}
	}
	if err := home.Activate(context.Background(), found); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"store/garden/.tmp-crash", "store/other/.tmp-crash", "state.json.tmp-crash",
		"store/garden/" + found.Snapshot.ID + "/half"} {
		if _, err := os.Lstat(filepath.Join(beech, path)); !os.IsNotExist(err) {
			t.Errorf("%s stays: %v", path, err)
		}
	}
	if _, err := home.Load("garden"); err != nil {
		t.Error(err)
	}
}

func TestBuildsAtTheSameTime(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	found := []*Candidate{
		candidate(t, home, testrepo.New(t, testrepo.Market("one")), ""),
		candidate(t, home, testrepo.New(t, testrepo.Market("two")), ""),
		candidate(t, home, testrepo.New(t, testrepo.Market("same")), ""),
		candidate(t, home, testrepo.New(t, testrepo.Market("Same")), ""),
	}
	errs := make([]error, len(found))
	var group sync.WaitGroup
	for i := range found {
		group.Go(func() { errs[i] = home.Activate(context.Background(), found[i]) })
	}
	group.Wait()
	if errs[0] != nil || errs[1] != nil || (errs[2] == nil) == (errs[3] == nil) {
		t.Fatalf("errors: %v", errs)
	}
	sources, err := home.Sources()
	if err != nil || len(sources) != 3 {
		t.Fatalf("%v %v", sources, err)
	}
	for name := range sources {
		if _, err := home.Load(name); err != nil {
			t.Error(err)
		}
	}
}

func TestLockWaitsAndStops(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	add(t, home, testrepo.New(t, testrepo.Market("one")))
	unlock, err := home.Lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	found := candidate(t, home, testrepo.New(t, testrepo.Market("two")), "")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := home.Activate(ctx, found); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("want a wait for the lock, got %v", err)
	}
	// Reading takes no lock.
	if _, err := home.Load("one"); err != nil {
		t.Error(err)
	}
	if err := unlock(); err != nil {
		t.Fatal(err)
	}
	if err := home.Activate(context.Background(), found); err != nil {
		t.Error(err)
	}
}

func TestMalformedState(t *testing.T) {
	id := strings.Repeat("a", 32)
	source := `{"source":"/x","active":"` + id + `"}`
	bad := map[string]struct{ content, names string }{
		"empty":            {"", "not a JSON object"},
		"null":             {"null", "not a JSON object"},
		"cut":              {`{"version":1,`, "EOF"},
		"text after":       {`{"version":1,"marketplaces":{}} x`, "after top-level value"},
		"unknown key":      {`{"version":1,"marketplaces":{},"extra":1}`, "extra"},
		"unknown, nested":  {`{"version":1,"marketplaces":{"m":{"source":"/x","active":"` + id + `","folow":true}}}`, "folow"},
		"duplicate key":    {`{"version":1,"marketplaces":{},"marketplaces":{}}`, "marketplaces"},
		"duplicate source": {`{"version":1,"marketplaces":{"m":` + source + `,"m":` + source + `}}`, "m"},
		"wrong type":       {`{"version":1,"marketplaces":{"m":{"source":5,"active":"` + id + `"}}}`, "source"},
		"other letter case": {`{"version":1,"marketplaces":{"m":` + source + `,"M":` + source + `}}`,
			"marketplaces."},
		"unsafe name": {`{"version":1,"marketplaces":{"..":` + source + `}}`, "marketplaces..."},
		"unsafe ID":   {`{"version":1,"marketplaces":{"m":{"source":"/x","active":"../../x"}}}`, "marketplaces.m.active"},
		"no source":   {`{"version":1,"marketplaces":{"m":{"active":"` + id + `"}}}`, "marketplaces.m.source"},
		"unsafe previous": {`{"version":1,"marketplaces":{"m":{"source":"/x","active":"` + id + `","previous":".."}}}`,
			"marketplaces.m.previous"},
		"new version": {`{"version":2,"marketplaces":{}}`, "version"},
	}
	for name, test := range bad {
		t.Run(name, func(t *testing.T) {
			beech := testrepo.Isolate(t)
			home := open(t)
			repo := testrepo.New(t, testrepo.Market("new"))
			found := candidate(t, home, repo, "")
			testrepo.Write(t, beech, map[string]string{"state.json": test.content})

			_, listErr := home.Sources()
			_, prepareErr := home.Prepare(context.Background(), repo, "")
			activateErr := home.Activate(context.Background(), found)
			for _, err := range []error{listErr, prepareErr, activateErr} {
				if err == nil || !strings.Contains(err.Error(), home.stateFile()) || !strings.Contains(err.Error(), test.names) {
					t.Errorf("want the file and %q, got %v", test.names, err)
				}
			}
			if !bytes.Equal([]byte(read(t, home.stateFile())), []byte(test.content)) {
				t.Error("the file changed")
			}
		})
	}
	beech := testrepo.Isolate(t)
	testrepo.Write(t, beech, map[string]string{"state.json": `{"version":1,"marketplaces":{"m":` + source + `}}` + "\n"})
	if sources, err := open(t).Sources(); err != nil || sources["m"].Active != id {
		t.Errorf("%v %v", sources, err)
	}
}

func TestHomeMustBeAbsolute(t *testing.T) {
	testrepo.Isolate(t)
	for _, value := range []string{"", "beech", "./beech"} {
		t.Setenv(HomeEnv, value)
		if _, err := Open(); err == nil {
			t.Errorf("%q must be refused", value)
		}
	}
	if err := os.Unsetenv(HomeEnv); err != nil {
		t.Fatal(err)
	}
	// HOME is a temporary folder here.
	if home, err := Open(); err != nil || home.dir != filepath.Join(os.Getenv("HOME"), ".beech") {
		t.Errorf("%q %v", home.dir, err)
	}
}
