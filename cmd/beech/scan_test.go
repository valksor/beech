package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
	"github.com/valksor/beech/internal/transfer"
)

func TestSourceScanRefusesAddAndUpdate(t *testing.T) {
	testrepo.Isolate(t)
	files := testrepo.Market("m")
	files[testrepo.ScanMarker] = "refuse"
	repo := testrepo.New(t, files)

	out, err := inTerminal(t, "yes\n", "source", "add", repo)
	if err == nil {
		t.Fatal(out)
	}
	contains(t, out, "fixture scan refused this source")
	lacks(t, out, "Type yes")
	sources, err := opened(t).Sources()
	if err != nil || len(sources) != 0 {
		t.Fatalf("sources after refusal: %v, %v", sources, err)
	}

	testrepo.Write(t, repo, map[string]string{testrepo.ScanMarker: "warn"})
	testrepo.Commit(t, repo)
	talk := startTalk(t, "source", "add", repo)
	if !talk.await("fixture scan warning") || !talk.await("Type yes") {
		t.Fatal(talk.shown.String())
	}
	talk.send("yes\n")
	if out, err := talk.end(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	active := sourceOf(t, "m").Active

	testrepo.Write(t, repo, map[string]string{testrepo.ScanMarker: "refuse"})
	testrepo.Commit(t, repo)
	out, err = inTerminal(t, "yes\n", "source", "update", "m")
	if err == nil {
		t.Fatal(out)
	}
	contains(t, out, "fixture scan refused this source")
	lacks(t, out, "Type yes")
	if got := sourceOf(t, "m").Active; got != active {
		t.Fatalf("a refused update activated %s instead of %s", got, active)
	}
}

func TestFollowReportsTheActiveSnapshotScan(t *testing.T) {
	beech := testrepo.Isolate(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	install(t, repo)
	yes(t, "source", "follow", "m")
	before := sourceOf(t, "m").Active

	testrepo.Write(t, repo, map[string]string{testrepo.ScanMarker: "warn"})
	testrepo.Commit(t, repo)
	checkNow(t)
	active := sourceOf(t, "m").Active
	if before == active {
		t.Fatal("the snapshot with a warning did not activate")
	}
	out, err := plain(t, "", "source", "show", "m")
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	contains(t, out, "Ripwire scan warnings", "fixture scan warning")

	testrepo.Write(t, repo, map[string]string{testrepo.ScanMarker: "refuse"})
	testrepo.Commit(t, repo)
	makeDue(t, beech)
	checkNow(t)
	found := sourceOf(t, "m")
	if found.Active != active || !strings.Contains(found.LastError, "fixture scan refused this source") {
		t.Fatalf("followed source after refusal: %+v", found)
	}
}

func TestImportShowsScanWarningsBeforeApproval(t *testing.T) {
	newComputer(t)
	files := testrepo.Market("m")
	files[testrepo.ScanMarker] = "warn"
	repo := testrepo.New(t, files)
	install(t, repo)
	export, _ := exports(t)

	newComputer(t)
	talk := startTalk(t, "import", saved(t, export))
	if !talk.await("fixture scan warning") || !talk.await(lastQuestion) {
		t.Fatal(talk.shown.String())
	}
	talk.send("yes\n")
	if out, err := talk.end(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func TestRefusedImportKeepsTheActiveSnapshot(t *testing.T) {
	other := newComputer(t)
	alpha := testrepo.New(t, testrepo.Market("alpha"))
	last := testrepo.New(t, testrepo.Market("last"))
	install(t, alpha)
	install(t, last)

	here := newComputer(t)
	install(t, alpha)
	active, err := opened(t).Load("alpha")
	if err != nil {
		t.Fatal(err)
	}
	snapshotFile := filepath.Join(active.Dir, "snapshot.json")
	before := testrepo.Read(t, snapshotFile)
	state := here.files(t)

	other.use(t)
	testrepo.Write(t, alpha, map[string]string{"README.md": "A new commit.\n"})
	testrepo.Commit(t, alpha)
	yes(t, "source", "update", "alpha")
	export, _ := exports(t)
	testrepo.Write(t, last, map[string]string{testrepo.ScanMarker: "refuse"})
	testrepo.Commit(t, last)
	wanted := edited(t, export, func(file *transfer.File) {
		source := file.Sources["last"]
		source.Commits[0].Commit = testrepo.Git(t, last, "", "rev-parse", "HEAD")
		file.Sources["last"] = source
	})

	here.use(t)
	out, err := converse(t, []string{"import", wanted}, step{`Type "file"`, "file"})
	if err == nil {
		t.Fatal(out)
	}
	contains(t, out, "the marketplace last", "fixture scan refused this source")
	lacks(t, out, lastQuestion)
	if got := here.files(t); got != state {
		t.Fatalf("import changed source state:\n%s\nbefore:\n%s", got, state)
	}
	if got := testrepo.Read(t, snapshotFile); got != before {
		t.Fatalf("import changed the active snapshot metadata:\n%s\nbefore:\n%s", got, before)
	}
	if there(active.Dir, "marketplaces", "alpha", "README.md") {
		t.Fatal("import changed the active snapshot files")
	}
}
