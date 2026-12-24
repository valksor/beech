package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/follow"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

func checkNow(t *testing.T) {
	t.Helper()
	if err := follow.Check(context.Background(), opened(t), ""); err != nil {
		t.Fatal(err)
	}
}

func TestFollowRollbackAndUnfollow(t *testing.T) {
	beech := testrepo.Isolate(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	install(t, repo)
	testrepo.Write(t, repo, map[string]string{"README.md": "Garden.\n"})
	testrepo.Commit(t, repo)
	yes(t, "source", "update", "m")

	for _, command := range []string{"follow", "unfollow", "rollback"} {
		output, err := plain(t, "yes\n", "source", command, "m")
		if err == nil || !strings.Contains(output, "interactive terminal") {
			t.Errorf("%s: %v: %s", command, err, output)
		}
	}
	contains(t, yes(t, "source", "unfollow", "m"), "is not followed")
	output := no(t, beech, "source", "follow", "m")
	contains(t, output, "Each person who can push to the source can change code that runs with your permissions, "+
		"without your approval.")
	lacks(t, output, "rolled back")
	if got := sourceOf(t, "m"); got.Follow {
		t.Fatalf("%+v", got)
	}
	yes(t, "source", "follow", "m")
	contains(t, yes(t, "source", "follow", "m"), "is followed already")
	if got := sourceOf(t, "m"); !got.Follow || got.Paused {
		t.Fatalf("%+v", got)
	}
	output, err := plain(t, "", "source", "list")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, output, "  followed")
	lacks(t, output, "paused")

	contains(t, yes(t, "source", "rollback", "m"), "A yes also pauses that")
	if got := sourceOf(t, "m"); !got.Follow || !got.Paused {
		t.Fatalf("after a rollback: %+v", got)
	}
	output = no(t, beech, "source", "follow", "m")
	contains(t, output, "A yes resumes it, and the next check can apply the commit that you rolled back from.")
	yes(t, "source", "follow", "m")
	if got := sourceOf(t, "m"); !got.Follow || got.Paused {
		t.Fatalf("resumed: %+v", got)
	}
	no(t, beech, "source", "unfollow", "m")
	if got := sourceOf(t, "m"); !got.Follow {
		t.Fatalf("after a no: %+v", got)
	}
	yes(t, "source", "unfollow", "m")
	if got := sourceOf(t, "m"); got.Follow || got.Paused {
		t.Fatalf("unfollowed: %+v", got)
	}
}

func TestSourcesThatNeedAPersonAreNamed(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	install(t, repo)
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"rules":[{"name":"beds","global":true,` +
		`"items":["a@m/skill/s"]}]}`})
	dir := testrepo.Dir(t)
	// shown is what each command that a person reads says about the sources.
	shown := func() []string {
		t.Helper()
		var result []string
		for _, args := range [][]string{{"source", "list"}, {"source", "show", "m"}, {"show", dir},
			{"show", dir, "--json"}, {"source", "list", "--json"}, {"source", "show", "m", "--json"}} {
			output, err := plain(t, "", args...)
			if err != nil {
				t.Fatalf("%v: %v: %s", args, err, output)
			}
			result = append(result, output)
		}
		return result
	}
	for _, output := range shown() {
		lacks(t, output, "waits for approval", "is paused", "failed", `"waiting"`)
	}

	yes(t, "source", "follow", "m")
	testrepo.Git(t, repo, "", "mv", "a/skills/s", "a/skills/other")
	testrepo.Commit(t, repo)
	checkNow(t)
	const reason = `names a@m/skill/s, which the new snapshot does not have or offer`
	outputs := shown()
	for _, output := range outputs[:4] {
		contains(t, output, "the marketplace m waits for approval of commit ", "beech source update m")
	}
	contains(t, outputs[0], reason)
	for _, output := range outputs[4:] {
		contains(t, output, `"waiting"`, `"reasons"`)
	}

	output := no(t, beech, "source", "update", "m")
	contains(t, output, "A check did not apply commit "+sourceOf(t, "m").Waiting.Commit, reason)
	if strings.LastIndex(output, "A check did not apply") < strings.Index(output, "Summary of the change") {
		t.Errorf("the reasons must be near the question:\n%s", output)
	}
	yes(t, "source", "update", "m")
	got := sourceOf(t, "m")
	if got.Waiting != nil || !got.Follow || got.Applied[len(got.Applied)-1].Kind != "update" {
		t.Errorf("%+v", got)
	}

	// A rollback pauses, and an update of a paused source keeps the pause.
	yes(t, "source", "rollback", "m")
	outputs = shown()
	for _, output := range outputs[:4] {
		contains(t, output, "the marketplace m is paused after a rollback", "beech source follow m")
	}
	yes(t, "source", "update", "m")
	if got := sourceOf(t, "m"); !got.Paused {
		t.Errorf("%+v", got)
	}

	// A failed check.
	yes(t, "source", "follow", "m")
	seen := sourceOf(t, "m")
	if err := opened(t).RecordCheck(context.Background(), "m", seen, nil, context.DeadlineExceeded); err != nil {
		t.Fatal(err)
	}
	for _, output := range shown()[:4] {
		contains(t, output, "the last check of the marketplace m failed: context deadline exceeded")
	}

	// A new name cannot be shown as an update, and the reasons of the check still are.
	makeDue(t, beech)
	testrepo.Write(t, repo, map[string]string{
		".claude-plugin/marketplace.json": testrepo.Market("other")[".claude-plugin/marketplace.json"],
	})
	testrepo.Commit(t, repo)
	checkNow(t)
	output, err := inTerminal(t, "yes\n", "source", "update", "m")
	if err == nil {
		t.Fatalf("another name must be refused: %s", output)
	}
	contains(t, output, "A check did not apply commit ", `named "other" now`, `names the marketplace "other"`)
	if state := testrepo.Read(t, filepath.Join(beech, "state.json")); !strings.Contains(state, `"waiting"`) {
		t.Errorf("%s", state)
	}
}

// makeDue forgets when the sources were checked.
func makeDue(t *testing.T, beech string) {
	t.Helper()
	sources, err := opened(t).Sources()
	if err != nil {
		t.Fatal(err)
	}
	for name, source := range sources {
		source.LastCheck = time.Time{}
		sources[name] = source
	}
	state := map[string]any{"version": 1, "marketplaces": sources}
	if err := store.WriteJSON(filepath.Join(beech, "state.json"), state); err != nil {
		t.Fatal(err)
	}
}
