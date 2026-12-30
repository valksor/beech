package store

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/testrepo"
)

func TestFollowRefusesLegacyApproval(t *testing.T) {
	testrepo.Isolate(t)
	home, repo := open(t), testrepo.New(t, testrepo.Market("m"))
	add(t, home, repo)
	current, err := home.state()
	if err != nil {
		t.Fatal(err)
	}
	old := current.Marketplaces["m"]
	old.ActiveApproval = snapshotApproval{}
	current.Marketplaces["m"] = old
	if err := WriteJSON(home.stateFile(), current); err != nil {
		t.Fatal(err)
	}
	if _, err := home.Load("m"); err != nil {
		t.Fatalf("legacy snapshot should still be readable: %v", err)
	}
	if _, err := home.PrepareCheck(bg, "m", old); !errors.Is(err, ErrSnapshotApprovalMissing) {
		t.Fatalf("background check accepted a legacy approval: %v", err)
	}
}

func follow(t *testing.T, home Store, name string, on bool) {
	t.Helper()
	if err := home.SetFollow(bg, name, source(t, home, name), on); err != nil {
		t.Fatal(err)
	}
}

func taken(t *testing.T, home Store) (string, Source) {
	t.Helper()
	name, claimed, err := home.ClaimCheck(bg)
	if err != nil {
		t.Fatal(err)
	}
	return name, claimed
}

func TestACheckIsDueAfterOneHour(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	add(t, home, testrepo.New(t, testrepo.Market("m")))
	if name, _ := taken(t, home); name != "" {
		t.Errorf("a source that is not followed: %q", name)
	}
	follow(t, home, "m", true)
	later(t, 0)
	name, claimed := taken(t, home)
	if name != "m" || claimed.LastCheck.IsZero() || !source(t, home, "m").LastCheck.Equal(claimed.LastCheck) {
		t.Fatalf("%q %+v", name, claimed)
	}
	at := func(after time.Duration) string {
		t.Helper()
		now = func() time.Time { return claimed.LastCheck.Add(after) }
		name, _ := taken(t, home)
		return name
	}
	if got := at(time.Hour - time.Second); got != "" {
		t.Errorf("before one hour: %q", got)
	}
	if got := at(time.Hour); got != "m" {
		t.Errorf("after one hour: %q", got)
	}
}

// A check writes last_check while a person reads a question.
func TestAnAnswerWorksAfterACheckStarted(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	add(t, home, repo)
	commit(t, repo, "Second.")
	follow(t, home, "m", true)
	found := fetched(t, home, "m")
	if name, claimed := taken(t, home); name != "m" || claimed.choice() != found.Before.choice() {
		t.Fatalf("a check changes only its time: %q %+v", name, claimed)
	}
	// An activation, a rollback, a change of following and a removal, each with a check after the question.
	at := time.Now()
	meanwhile := func(answer func(seen Source) error) {
		t.Helper()
		seen := source(t, home, "m")
		at = at.Add(time.Hour)
		setLastCheck(t, home, "m", at)
		if err := answer(seen); err != nil {
			t.Error(err)
		}
		if got, ok := open(t).Source("m"); ok == nil && !got.LastCheck.Equal(at) {
			t.Errorf("the answer lost the check: %+v", got)
		}
	}
	meanwhile(func(Source) error { return home.Activate(bg, found) })
	meanwhile(func(seen Source) error { return home.Rollback(bg, "m", seen) })
	meanwhile(func(seen Source) error { return home.SetFollow(bg, "m", seen, false) })
	meanwhile(func(seen Source) error { return home.RemoveSource(bg, "m", seen) })
}

func setLastCheck(t *testing.T, home Store, name string, at time.Time) {
	t.Helper()
	current, err := home.state()
	if err != nil {
		t.Fatal(err)
	}
	changed := current.Marketplaces[name]
	changed.LastCheck = at
	current.Marketplaces[name] = changed
	if err := WriteJSON(home.stateFile(), current); err != nil {
		t.Fatal(err)
	}
}

func TestAppliedKeepsTheLastChanges(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	ids := []string{testrepo.Git(t, repo, "", "rev-parse", "HEAD")}
	add(t, home, repo)
	next := func(text string) {
		commit(t, repo, text)
		ids = append(ids, testrepo.Git(t, repo, "", "rev-parse", "HEAD"))
	}
	next("Second.")
	update(t, home, "m")
	next("Third.")
	follow(t, home, "m", true)
	found, err := home.PrepareCheck(bg, "m", source(t, home, "m"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := found.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := home.Activate(bg, found); err != nil {
		t.Fatal(err)
	}
	rollback(t, home, "m")

	kinds := func() string {
		var result []string
		for _, change := range source(t, home, "m").Applied {
			if change.Time.IsZero() {
				t.Errorf("no time: %+v", change)
			}
			result = append(result, change.Kind)
		}
		return strings.Join(result, " ")
	}
	if got := kinds(); got != "add update follow rollback" {
		t.Fatal(got)
	}
	for i, change := range source(t, home, "m").Applied {
		// The rollback went back to the second commit.
		if want := ids[min(i, 4-i)]; change.Commit != want {
			t.Errorf("change %d: %s, want %s", i, change.Commit, want)
		}
	}
	for range keptChanges - 3 {
		rollback(t, home, "m")
	}
	got := source(t, home, "m").Applied
	if len(got) != keptChanges || got[0].Kind != "update" || got[keptChanges-1].Kind != "rollback" {
		t.Errorf("%d: %s", len(got), kinds())
	}
}

func TestRollbackPausesAFollowedSource(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	add(t, home, repo)
	commit(t, repo, "Second.")
	update(t, home, "m")
	rollback(t, home, "m")
	if got := source(t, home, "m"); got.Paused {
		t.Errorf("not followed: %+v", got)
	}
	follow(t, home, "m", true)
	failed := errorText("garden gate is shut")
	if err := home.RecordCheck(bg, "m", source(t, home, "m"), &Waiting{"abc", []string{"why"}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := home.RecordCheck(bg, "m", source(t, home, "m"), nil, failed); err != nil {
		t.Fatal(err)
	}
	// A failure keeps what waits.
	if got := source(t, home, "m"); got.Waiting == nil || got.LastError != string(failed) {
		t.Fatalf("%+v", got)
	}
	rollback(t, home, "m")
	if got := source(t, home, "m"); !got.Paused || !got.Follow || got.Waiting != nil {
		t.Errorf("after a rollback: %+v", got)
	}
	follow(t, home, "m", true)
	if got := source(t, home, "m"); got.Paused || !got.Follow {
		t.Errorf("resumed: %+v", got)
	}
	// An update clears what waits and the error, and does not end a pause.
	rollback(t, home, "m")
	if err := home.RecordCheck(bg, "m", source(t, home, "m"), &Waiting{"abc", nil}, nil); err != nil {
		t.Fatal(err)
	}
	commit(t, repo, "Third.")
	update(t, home, "m")
	if got := source(t, home, "m"); !got.Paused || !got.Follow || got.Waiting != nil || got.LastError != "" {
		t.Errorf("after an update: %+v", got)
	}
	follow(t, home, "m", false)
	if got := source(t, home, "m"); got.Paused || got.Follow {
		t.Errorf("unfollowed: %+v", got)
	}
}

type errorText string

func (e errorText) Error() string { return string(e) }
