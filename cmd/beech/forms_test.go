package main

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

func looseRepo(t *testing.T) string {
	t.Helper()
	return testrepo.New(t, map[string]string{"skills/water/SKILL.md": "---\ndescription: waters\n---\nText.\n"})
}

func TestAddOfASourceWithoutAMarketplaceFile(t *testing.T) {
	beech := testrepo.Isolate(t)
	repo := looseRepo(t)

	// The question proposes the repository name, and Enter takes it.
	talk := startTalk(t, "source", "add", repo)
	if !talk.await(fmt.Sprintf("press Enter for %q: ", filepath.Base(repo))) {
		t.Fatal(talk.shown.String())
	}
	talk.send("shed\n")
	talk.await("Type yes")
	talk.send("yes\n")
	output, err := talk.end()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "Marketplace shed", "The source has no marketplace file.", "skill shed:water: waters",
		"Added the marketplace shed.")

	other := looseRepo(t)
	output = yes(t, "source", "add", other, "--name", "bench")
	contains(t, output, "Added the marketplace bench.")
	lacks(t, output, "Give it a name")

	talk = startTalk(t, "source", "add", looseRepo(t))
	talk.await("press Enter for ")
	talk.send(endOfInput)
	if output, err = talk.end(); err == nil {
		t.Errorf("the end of the input is no name: %s", output)
	}
	contains(t, output, "not approved")

	before := testrepo.Read(t, filepath.Join(beech, "state.json"))
	output, err = inTerminal(t, "yes\n", "source", "add", testrepo.New(t, testrepo.Market("m")), "--name", "mine")
	if err == nil || testrepo.Read(t, filepath.Join(beech, "state.json")) != before {
		t.Errorf("--name for a marketplace: %v %s", err, output)
	}
	contains(t, output, "--name is only for a source without a marketplace file")
}

func TestPreviewOfAnEntryOfAnotherRepository(t *testing.T) {
	testrepo.Isolate(t)
	other := looseRepo(t)
	commit := testrepo.Git(t, other, "", "rev-parse", "HEAD")
	repo := testrepo.New(t, map[string]string{".claude-plugin/marketplace.json": fmt.Sprintf(
		`{"name":"m","plugins":[{"name":"beds","source":{"source":"url","url":%q}}]}`, other)})
	output := yes(t, "source", "add", repo)
	contains(t, output, "Package beds@m, version "+commit[:12], "from: "+other+", commit "+commit, "skill beds:water")

	testrepo.Write(t, other, map[string]string{"skills/water/SKILL.md": "---\ndescription: waters\n---\nMore.\n"})
	testrepo.Commit(t, other)
	output = yes(t, "source", "update", "m")
	contains(t, output, "Packages of other repositories:", "+More.", "(package beds, from "+other+")",
		"was: from: "+other+", commit "+commit)
}
