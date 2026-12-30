package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/testrepo"
)

var bg = context.Background()

// commit writes a new text into the skill of the small marketplace and commits it.
func commit(t *testing.T, repo, text string) {
	t.Helper()
	testrepo.Write(t, repo, map[string]string{"a/skills/s/SKILL.md": "---\ndescription: one\n---\n" + text + "\n"})
	testrepo.Commit(t, repo)
}

func fetched(t *testing.T, home Store, name string) *Candidate {
	t.Helper()
	found, err := home.PrepareUpdate(bg, name)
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

func update(t *testing.T, home Store, name string) Snapshot {
	t.Helper()
	found := fetched(t, home, name)
	if err := home.Activate(bg, found); err != nil {
		t.Fatal(err)
	}
	return found.Snapshot
}

func source(t *testing.T, home Store, name string) Source {
	t.Helper()
	found, err := home.Source(name)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func rollback(t *testing.T, home Store, name string) {
	t.Helper()
	if err := home.Rollback(bg, name, source(t, home, name)); err != nil {
		t.Fatal(err)
	}
}

func forget(t *testing.T, home Store, name string) {
	t.Helper()
	if err := home.RemoveSource(bg, name, source(t, home, name)); err != nil {
		t.Fatal(err)
	}
}

func clean(t *testing.T, home Store) {
	t.Helper()
	if err := home.Cleanup(bg); err != nil {
		t.Fatal(err)
	}
}

// later sets the time of the cleanup, counted from the real time of now.
func later(t *testing.T, after time.Duration) {
	t.Helper()
	at := time.Now().Add(after)
	now = func() time.Time { return at }
	t.Cleanup(func() { now = time.Now })
}

func stored(t *testing.T, path ...string) bool {
	t.Helper()
	_, err := os.Lstat(filepath.Join(path...))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

// writable opens a read-only file of a snapshot, as a package program could.
func writable(t *testing.T, file, content string) {
	t.Helper()
	if err := errors.Join(os.Chmod(file, 0o600), os.WriteFile(file, []byte(content), 0o600), os.Chmod(file, 0o444)); err != nil {
		t.Fatal(err)
	}
}

const day = 24 * time.Hour

func TestUpdateSwitchesAndKeepsThePrevious(t *testing.T) {
	beech := testrepo.Isolate(t)
	home := open(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	first := add(t, home, repo)

	if same := fetched(t, home, "m"); same.Snapshot.ID != first.ID || same.Before.Active != first.ID {
		t.Errorf("the same commit must give the same snapshot: %s %+v", same.Snapshot.ID, same.Before)
	}
	commit(t, repo, "Second.")
	second := update(t, home, "m")
	if got := source(t, home, "m"); got.choice() != (Source{Address: repo, Active: second.ID, Previous: first.ID}).choice() {
		t.Errorf("%+v", got)
	}
	for _, id := range []string{first.ID, second.ID} {
		if !stored(t, beech, "store", "m", id, "snapshot.json") {
			t.Errorf("%s is gone", id)
		}
	}
	if _, previous, err := home.Previous("m"); err != nil || previous.ID != first.ID {
		t.Errorf("%s %v", previous.ID, err)
	}
	if _, err := home.PrepareUpdate(bg, "other"); err == nil {
		t.Error("an unknown marketplace must be refused")
	}

	testrepo.Write(t, repo, map[string]string{".claude-plugin/marketplace.json": testrepo.Market("M")[".claude-plugin/marketplace.json"]})
	testrepo.Commit(t, repo)
	before := read(t, home.stateFile())
	if _, err := home.PrepareUpdate(bg, "m"); err == nil || !strings.Contains(err.Error(), `names the marketplace "M"`) {
		t.Errorf("a renamed marketplace must be refused: %v", err)
	}
	if read(t, home.stateFile()) != before {
		t.Error("state.json changed")
	}
}

func TestAChangedSourceIsRefused(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	add(t, home, repo)
	if _, _, err := home.Previous("m"); err == nil || !strings.Contains(err.Error(), "no previous snapshot") {
		t.Errorf("%v", err)
	}
	if err := home.Rollback(bg, "m", source(t, home, "m")); err == nil {
		t.Error("a rollback without a previous snapshot must be refused")
	}
	commit(t, repo, "Second.")
	early := fetched(t, home, "m")
	seen := source(t, home, "m")
	commit(t, repo, "Third.")
	update(t, home, "m")

	before := read(t, home.stateFile())
	for name, err := range map[string]error{
		"update": home.Activate(bg, early), "rollback": home.Rollback(bg, "m", seen),
		"remove": home.RemoveSource(bg, "m", seen),
	} {
		if !errors.Is(err, errChanged) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if read(t, home.stateFile()) != before {
		t.Error("state.json changed")
	}
	// A candidate for a source that is gone is refused too.
	commit(t, repo, "Fourth.")
	late := fetched(t, home, "m")
	forget(t, home, "m")
	if err := home.Activate(bg, late); !errors.Is(err, errChanged) {
		t.Errorf("%v", err)
	}
}

func TestAStoredSnapshotIsReusedOrReplaced(t *testing.T) {
	beech := testrepo.Isolate(t)
	home := open(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	first := add(t, home, repo)
	old := testrepo.Git(t, repo, "", "rev-parse", "HEAD")
	commit(t, repo, "Second.")
	update(t, home, "m")
	testrepo.Git(t, repo, "", "reset", "--quiet", "--hard", old)

	dir := filepath.Join(beech, "store", "m", first.ID)
	rel := filepath.Join("cache", "m", "a", old[:12], "skills", "s", "SKILL.md")
	skill := filepath.Join(dir, rel)
	stat := func() os.FileInfo {
		info, err := os.Stat(skill)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	text, kept := read(t, skill), stat()
	if got := update(t, home, "m"); got.ID != first.ID || !os.SameFile(kept, stat()) {
		t.Errorf("a whole folder must be reused: %s", got.ID)
	}
	for name, damage := range map[string]func(){
		"a file":        func() { writable(t, skill, "planted") },
		"snapshot.json": func() { writable(t, filepath.Join(dir, "snapshot.json"), "{}") },
		"a new file": func() {
			parent := filepath.Dir(skill)
			if err := os.Chmod(parent, 0o700); err != nil {
				t.Fatal(err)
			}
			testrepo.Write(t, parent, map[string]string{"planted": "x"})
		},
	} {
		rollback(t, home, "m")
		damage()
		update(t, home, "m")
		loaded, err := home.Load("m")
		if err != nil || loaded.ID != first.ID || loaded.Dir == dir ||
			read(t, filepath.Join(loaded.Dir, rel)) != text || stored(t, filepath.Dir(filepath.Join(loaded.Dir, rel)), "planted") {
			t.Errorf("%s: a changed folder must be replaced: %v", name, err)
		}
		if !stored(t, dir) {
			t.Errorf("%s: the previously published directory disappeared", name)
		}
		dir, skill = loaded.Dir, filepath.Join(loaded.Dir, rel)
	}
	later(t, 8*day)
	clean(t, home)
	if entries, err := os.ReadDir(filepath.Join(beech, "store", "m")); err != nil || len(entries) != 2 {
		t.Errorf("the old generations must go after their retention period: %v %v", entries, err)
	}
}

func TestRepairKeepsTheOldGenerationWhenPublicationFails(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	add(t, home, repo)
	before := source(t, home, "m")
	old, err := home.CheckSnapshot("m", before)
	if err != nil {
		t.Fatal(err)
	}
	rel := filepath.Join("cache", "m", "a", old.Commits[0].Commit[:12], "skills", "s", "SKILL.md")
	skill := filepath.Join(old.Dir, rel)
	body := read(t, skill)
	writable(t, skill, "damaged")
	candidate := fetched(t, home, "m")
	if candidate.SameChoice() || candidate.ReviewAgain == "" {
		t.Fatal("repair was not selected")
	}
	unpublished, err := home.state()
	if err != nil {
		t.Fatal(err)
	}
	if err := home.activate(bg, &unpublished, candidate); err != nil {
		t.Fatal(err)
	}
	// Stop after publishing the sealed directory but before replacing state.json.
	if _, err := home.CheckSnapshot("m", unpublished.Marketplaces["m"]); err != nil {
		t.Fatalf("the unpublished generation is incomplete: %v", err)
	}
	if !source(t, home, "m").sameState(before) {
		t.Fatal("staging changed the live source before the state write")
	}
	if read(t, skill) != "damaged" {
		t.Fatal("failed publication replaced the old path")
	}
	publishWithSnapshotReader(t, home, before, rel, candidate)
	repaired, err := home.CheckSnapshot("m", source(t, home, "m"))
	if err != nil || repaired.ID != old.ID || repaired.Dir == old.Dir || read(t, filepath.Join(repaired.Dir, rel)) != body {
		t.Fatalf("repair did not publish new files with the same logical snapshot ID: %v", err)
	}
	if found, err := home.Snapshot("m", before); err != nil || found.Dir != old.Dir {
		t.Fatalf("a reader of the previous state lost the old directory: %v", err)
	}
}

func publishWithSnapshotReader(t *testing.T, home Store, before Source, rel string, candidate *Candidate) {
	t.Helper()
	release, reading := make(chan struct{}), make(chan struct{})
	reader := make(chan error, 1)
	go func() {
		found, err := home.Snapshot("m", before)
		close(reading)
		<-release
		if err == nil {
			_, err = os.ReadFile(filepath.Join(found.Dir, rel))
		}
		reader <- err
	}()
	<-reading
	published := home.Activate(bg, candidate)
	close(release)
	if err := errors.Join(published, <-reader); err != nil {
		t.Fatalf("publish while an existing snapshot reader is active: %v", err)
	}
}

func TestRollbackRefusesDamagedPreviousPayload(t *testing.T) {
	testrepo.Isolate(t)
	home, repo := open(t), testrepo.New(t, testrepo.Market("m"))
	add(t, home, repo)
	previous := loaded(t, home)
	commit(t, repo, "second")
	update(t, home, "m")
	seen, _, err := home.Previous("m")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(PackageDir(previous.Dir, "m", "a", previous.Revision("a")[:12]), "skills", "s", "SKILL.md")
	writable(t, file, "changed")
	for _, action := range []func() error{
		func() error { _, _, err := home.Previous("m"); return err },
		func() error { return home.Rollback(bg, "m", seen) },
	} {
		if err := action(); err == nil || !strings.Contains(err.Error(), "differ from the approved files") {
			t.Fatalf("damaged rollback accepted: %v", err)
		}
	}
	if !source(t, home, "m").sameState(seen) {
		t.Fatal("rollback changed the active snapshot")
	}
}

func TestCleanupWaitsSevenDays(t *testing.T) {
	beech := testrepo.Isolate(t)
	home := open(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	ids := []string{add(t, home, repo).ID}
	next := func(text string) {
		commit(t, repo, text)
		ids = append(ids, update(t, home, "m").ID)
	}
	has := func(n int) bool { return stored(t, beech, "store", "m", ids[n], "snapshot.json") }
	// All snapshots were built long ago, so only the time when one stops being named counts.
	old := func() {
		for _, id := range ids {
			long := time.Now().Add(-100 * day)
			if err := stamp(filepath.Join(beech, "store", "m", id), long); err != nil {
				t.Fatal(err)
			}
		}
	}
	next("Second.")
	next("Third.")
	old()
	next("Fourth.") // the second one stops being named, and the first one did so before
	later(t, 7*day-time.Hour)
	clean(t, home)
	if has(0) || !has(1) || !has(2) || !has(3) {
		t.Errorf("before 7 days: %v %v %v %v", has(0), has(1), has(2), has(3))
	}
	later(t, 7*day+time.Hour)
	clean(t, home)
	if has(1) || !has(2) || !has(3) {
		t.Errorf("after 7 days: %v %v %v", has(1), has(2), has(3))
	}

	// A rollback brings the third one back, and it starts a new 7 days when it is replaced again.
	later(t, 0)
	old()
	rollback(t, home, "m")
	next("Fifth.") // replaces the third one as active; the fourth one stops being named
	next("Sixth.") // now the third one stops being named
	later(t, 7*day-time.Hour)
	clean(t, home)
	if !has(2) || !has(3) {
		t.Errorf("a new 7 days: %v %v", has(2), has(3))
	}

	// One in use stays.
	held, err := Share(filepath.Join(beech, "store", "m", ids[2]))
	if err != nil {
		t.Fatal(err)
	}
	later(t, 30*day)
	clean(t, home)
	if !has(2) || has(3) || !has(4) || !has(5) {
		t.Errorf("in use: %v %v %v %v", has(2), has(3), has(4), has(5))
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	clean(t, home)
	if has(2) || !has(4) || !has(5) {
		t.Errorf("after the use: %v %v %v", has(2), has(4), has(5))
	}
}

func TestARemovedSourceGoesAtOnce(t *testing.T) {
	beech := testrepo.Isolate(t)
	home := open(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	first := add(t, home, repo)
	commit(t, repo, "Second.")
	second := update(t, home, "m")
	other := add(t, home, testrepo.New(t, testrepo.Market("other")))
	testrepo.Write(t, beech, map[string]string{"data/m/a/x": "1", "data/other/a/x": "1"})

	held, err := Share(filepath.Join(beech, "store", "m", first.ID))
	if err != nil {
		t.Fatal(err)
	}
	forget(t, home, "m")
	clean(t, home)
	if stored(t, beech, "store", "m", second.ID) || stored(t, beech, "data", "m") {
		t.Error("the snapshot and the data must be gone")
	}
	if !stored(t, beech, "store", "m", first.ID, "snapshot.json") {
		t.Error("a snapshot in use must stay")
	}
	if !stored(t, beech, "store", "other", other.ID) || !stored(t, beech, "data", "other", "a", "x") {
		t.Error("another source must keep its files")
	}

	// The same name again, with a commit that the held folder does not have.
	commit(t, repo, "Third.")
	third := add(t, home, repo)
	clean(t, home)
	if !stored(t, beech, "store", "m", first.ID, "snapshot.json") || !stored(t, beech, "store", "m", third.ID) {
		t.Error("the held snapshot must stay after the source is added again")
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	clean(t, home)
	if stored(t, beech, "store", "m", first.ID) || !stored(t, beech, "store", "m", third.ID) {
		t.Error("the held snapshot must go at the next cleanup after the use")
	}

	// A name in other letters can use the same folder. Its active snapshot must stay.
	forget(t, home, "m")
	held, err = Share(filepath.Join(beech, "store", "m", third.ID))
	if err != nil {
		t.Fatal(err)
	}
	spelled := add(t, home, testrepo.New(t, testrepo.Market("M")))
	later(t, 30*day)
	clean(t, home)
	if _, err := home.Load("M"); err != nil {
		t.Error(err)
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	forget(t, home, "M")
	clean(t, home)
	if stored(t, beech, "store", "M", spelled.ID) || stored(t, beech, "store", "m", third.ID) {
		t.Error("nothing of the removed source may stay")
	}
}

func TestClaudeFolders(t *testing.T) {
	beech := testrepo.Isolate(t)
	home := open(t)
	project := filepath.Join(t.TempDir(), "project")
	identity := `{"directory":"` + project + `","rules":[]}`
	testrepo.Write(t, beech, map[string]string{
		"claude/one/beech.json": identity, "claude/one/kept": "x",
		"claude/unnamed/kept": "x", "claude/broken/beech.json": "{", "claude/relative/beech.json": `{"directory":"x"}`,
		"claude/.DS_Store": "x",
	})
	there := func(made bool) {
		if made {
			if err := os.MkdirAll(project, 0o700); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Remove(project); err != nil {
			t.Fatal(err)
		}
	}
	has := func() bool { return stored(t, beech, "claude", "one", "kept") }
	mark := func() bool { return stored(t, beech, "claude", "one", missingFile) }

	there(true)
	later(t, 0)
	clean(t, home)
	if !has() || mark() {
		t.Error("a folder of a project that exists stays without a mark")
	}
	there(false)
	clean(t, home)
	if !has() || !mark() {
		t.Error("the first time without the project must be recorded")
	}
	later(t, 7*day-time.Hour)
	clean(t, home)
	if !has() {
		t.Error("less than 7 days")
	}
	there(true)
	clean(t, home)
	if !has() || mark() {
		t.Error("the mark must go when the directory is back")
	}
	there(false)
	later(t, 8*day)
	clean(t, home)
	if !has() {
		t.Error("the 7 days start again")
	}
	later(t, 16*day)
	clean(t, home)
	if stored(t, beech, "claude", "one") {
		t.Error("a folder must go after 7 days")
	}
	for _, name := range []string{"unnamed", "broken", "relative"} {
		if !stored(t, beech, "claude", name) || stored(t, beech, "claude", name, missingFile) {
			t.Errorf("%s: a folder without a readable beech.json stays", name)
		}
	}
}

// protect makes a folder that cannot be written or read until the test calls the returned function.
func protect(t *testing.T, dir string, mode os.FileMode) func() {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("permissions do not stop root")
	}
	if err := os.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
	restore := func() {
		if err := os.Chmod(dir, 0o700); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	t.Cleanup(restore)
	return restore
}

// named checks that state.json names only snapshots that exist.
func named(t *testing.T, home Store) {
	t.Helper()
	sources, err := home.Sources()
	if err != nil {
		t.Fatal(err)
	}
	for name, found := range sources {
		for _, id := range []string{found.SnapshotFolder(), found.swapSnapshots().SnapshotFolder()} {
			if id != "" && !stored(t, home.marketDir(name), id, snapshotFile) {
				t.Errorf("%s names %s, which does not exist", name, id)
			}
		}
	}
}

func TestInterruptedChanges(t *testing.T) {
	beech := testrepo.Isolate(t)
	home := open(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	first := add(t, home, repo)
	commit(t, repo, "Second.")
	second := update(t, home, "m")
	commit(t, repo, "Third.")
	dir := filepath.Join(beech, "store", "m")
	before := read(t, home.stateFile())
	stopped := func(err error, restore func()) {
		t.Helper()
		if err == nil {
			t.Fatal("want a failure")
		}
		restore()
		if read(t, home.stateFile()) != before {
			t.Error("state.json changed")
		}
		named(t, home)
	}

	// Stopped during the build, before the build, and after the new snapshot is in the store.
	files := 2
	found := fetched(t, home, "m")
	stopped(home.Activate(stopAfter{bg, &files}, found), func() {})
	restore := protect(t, dir, 0o500)
	stopped(home.Activate(bg, found), restore)
	// The time of the snapshot that drops out cannot be set, after the new one is in the store.
	restore = protect(t, filepath.Join(dir, first.ID), 0o000)
	stopped(home.Activate(bg, found), restore)
	if !stored(t, dir, found.Snapshot.ID) {
		t.Error("this stop must be after the new snapshot is in the store")
	}
	if err := home.Activate(bg, found); err != nil {
		t.Fatal(err)
	}
	named(t, home)
	if got := source(t, home, "m"); got.Previous != second.ID {
		t.Errorf("%+v", got)
	}

	// A removal that cannot remove the files.
	testrepo.Write(t, beech, map[string]string{"data/m/a/x": "1"})
	restoreData := protect(t, filepath.Join(beech, "data"), 0o500)
	restore = protect(t, dir, 0o500)
	err := home.RemoveSource(bg, "m", source(t, home, "m"))
	if err == nil || !strings.Contains(err.Error(), "its data is not") {
		t.Errorf("%v", err)
	}
	if err := home.Cleanup(bg); err == nil {
		t.Error("a failed cleanup must be reported")
	}
	if sources, err := home.Sources(); err != nil || len(sources) != 0 {
		t.Errorf("the source must be gone: %v %v", sources, err)
	}
	restore()
	restoreData()
	clean(t, home)
	if stored(t, dir) {
		t.Error("the next cleanup must finish the removal")
	}
}

func TestRemoveData(t *testing.T) {
	beech := testrepo.Isolate(t)
	home := open(t)
	testrepo.Write(t, beech, map[string]string{"data/m/a/x": "12", "data/m/a/y/z": "345", "data/m/b/x": "1", "data/n/a/x": "1"})
	folders, err := home.DataFolders("m")
	if err != nil || len(folders) != 2 || folders[0].Package != "a" || folders[0].Size != 5 {
		t.Errorf("%+v %v", folders, err)
	}
	for _, names := range [][2]string{{"m", ""}, {"", "a"}, {"m", ".."}, {"..", "a"}} {
		if err := home.RemoveData(bg, names[0], names[1]); err == nil {
			t.Errorf("%q must be refused", names)
		}
	}
	if err := home.RemoveData(bg, "m", "a"); err != nil {
		t.Fatal(err)
	}
	if stored(t, beech, "data", "m", "a") || !stored(t, beech, "data", "m", "b", "x") || !stored(t, beech, "data", "n", "a", "x") {
		t.Error("only the data of the one package goes")
	}
}

func TestDiffIgnoresGitSettings(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	ran := filepath.Join(t.TempDir(), "ran")
	plant := filepath.Join(t.TempDir(), "plant")
	testrepo.Write(t, filepath.Dir(plant), map[string]string{"plant": "#!/bin/sh\necho x >> '" + ran + "'\n"})
	if err := os.Chmod(plant, 0o755); err != nil {
		t.Fatal(err)
	}
	files := testrepo.Market("m")
	files[".gitattributes"] = "* diff=mark filter=mark ident working-tree-encoding=UTF-16 eol=crlf\nnotes -diff\n"
	files["a/.gitattributes"] = files[".gitattributes"]
	files["notes"] = "$Id: old $\n"
	repo := t.TempDir()
	testrepo.Git(t, repo, "", "init", "--quiet")
	// The commits of the test must hold the bytes as they are.
	testrepo.Write(t, repo, map[string]string{".git/info/attributes": "* !filter !ident !working-tree-encoding !eol !diff\n"})
	testrepo.Write(t, repo, files)
	testrepo.Commit(t, repo)
	old := add(t, home, repo)
	testrepo.Write(t, repo, map[string]string{"notes": "$Id: new $\n"})
	commit(t, repo, "Second.")
	found := fetched(t, home, "m")

	settings := "[diff]\n\texternal = " + plant + "\n\tnoprefix = false\n\tsrcPrefix = planted/\n[diff \"mark\"]\n\ttextconv = " +
		plant + "\n\tcommand = " + plant + "\n\tbinary = true\n[color]\n\tui = always\n[core]\n\tautocrlf = true\n"
	personal := "* -diff\n"
	testrepo.Write(t, os.Getenv("HOME"), map[string]string{
		".gitconfig": settings, ".config/git/config": settings, ".config/git/attributes": personal,
	})
	t.Setenv("GIT_EXTERNAL_DIFF", plant)
	t.Setenv("GIT_DIFF_OPTS", "--unified=0")
	// A home folder inside a repository must not bring its settings.
	testrepo.Git(t, home.dir, "", "init", "--quiet")
	testrepo.Write(t, home.dir, map[string]string{".git/info/attributes": personal})
	inside := fetched(t, home, "m")

	for name, candidate := range map[string]*Candidate{"plain": found, "inside a repository": inside} {
		diff, err := candidate.Diff(bg, old)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, want := range []string{
			"diff --git a/notes b/notes\n", "-$Id: old $\n+$Id: new $\n", "--- a/a/skills/s/SKILL.md\n", "-Text.\n+Second.\n",
		} {
			if !strings.Contains(string(diff), want) {
				t.Errorf("%s: no %q:\n%s", name, want, diff)
			}
		}
		for _, absent := range []string{"Binary files", "\x1b", "planted", home.dir} {
			if strings.Contains(string(diff), absent) {
				t.Errorf("%s: %q:\n%s", name, absent, diff)
			}
		}
		// The same candidate can be shown again.
		if again, err := candidate.Diff(bg, old); err != nil || string(again) != string(diff) {
			t.Errorf("%s again: %v:\n%s", name, err, again)
		}
	}
	if stored(t, ran) {
		t.Errorf("something ran: %s", read(t, ran))
	}
}

// A sandboxed agent can write the temporary folder, so an update must not be fetched there.
func TestFetchFolder(t *testing.T) {
	beech := testrepo.Isolate(t)
	home, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	first, err := home.fetchFolder()
	if err != nil || filepath.Dir(first) != temp {
		t.Errorf("before the first change: %q %v", first, err)
	}
	if _, err := os.Stat(beech); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a fetch made the home folder: %v", err)
	}

	testrepo.Write(t, beech, map[string]string{"state.json": `{"version":1,"marketplaces":{}}`})
	t.Cleanup(func() { now = time.Now })
	fetched, err := home.fetchFolder()
	if err != nil || filepath.Dir(fetched) != filepath.Join(beech, "fetch") {
		t.Fatalf("%q %v", fetched, err)
	}
	for _, test := range []struct {
		after time.Duration
		stays bool
	}{{keepFetch - time.Minute, true}, {keepFetch + time.Minute, false}} {
		now = func() time.Time { return time.Now().Add(test.after) }
		if err := home.Cleanup(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(fetched); (err == nil) != test.stays {
			t.Errorf("after %s: %v", test.after, err)
		}
	}
}

// A Claude-shaped folder has links, and the cleanup removes them and leaves what they lead to.
func TestClaudeFoldersWithLinks(t *testing.T) {
	beech := testrepo.Isolate(t)
	home := open(t)
	project := filepath.Join(t.TempDir(), "project")
	target := testrepo.Dir(t)
	testrepo.Write(t, target, map[string]string{"kept": "x"})
	testrepo.Write(t, beech, map[string]string{"claude/one/beech.json": `{"directory":"` + project + `","rules":[]}`})
	links := filepath.Join(beech, "claude", "one", "plugins", "cache", "garden", "seeds")
	if err := os.MkdirAll(links, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(links, "1.0.0")); err != nil {
		t.Fatal(err)
	}
	clean(t, home)
	later(t, 8*day)
	clean(t, home)
	if stored(t, beech, "claude", "one") {
		t.Error("the folder of a project that is gone must go")
	}
	if got := testrepo.Read(t, filepath.Join(target, "kept")); got != "x" {
		t.Errorf("the target stays: %q", got)
	}
}
