package follow

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

const rootSkill = "skills/s/SKILL.md"

// pointed makes the marketplace name one package of another repository. more are keys of its source object.
func pointed(t *testing.T, repo, address, more string) {
	t.Helper()
	commit(t, repo, files{".claude-plugin/marketplace.json": fmt.Sprintf(`{"name": "garden", "plugins": [
		{"name": "a", "source": "./a"}, {"name": "beds", "source": {"source": "url", "url": %q%s}}]}`, address, more)})
}

func TestCheckOfEntryRepositories(t *testing.T) {
	_, repo, home := followed(t)
	other := testrepo.New(t, files{rootSkill: "---\ndescription: one\n---\nFirst.\n"})
	first := head(t, other)
	approve := func() {
		t.Helper()
		found, err := home.PrepareUpdate(bg, "garden")
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(home.Activate(bg, found), found.Close()); err != nil {
			t.Fatal(err)
		}
	}
	next := func() { makeDue(t, home); check(t, home) }
	// waits reports that the check applied nothing, and why.
	waits := func(before store.Source, commit, reason string) {
		t.Helper()
		got := sourceOf(t, home)
		if got.Active != before.Active || got.Waiting == nil || got.LastError != "" ||
			!strings.Contains(strings.Join(got.Waiting.Reasons, "; "), reason) || commit != "" && got.Waiting.Commit != commit {
			t.Errorf("%q: %+v %+v", reason, got, got.Waiting)
		}
	}
	applies := func(before store.Source) {
		t.Helper()
		if got := sourceOf(t, home); got.Active == before.Active || got.Waiting != nil || got.LastError != "" {
			t.Errorf("%+v %+v", got, got.Waiting)
		}
	}

	pointed(t, repo, other, "")
	before := sourceOf(t, home)
	next()
	waits(before, "", "beds comes from a new address: "+other)
	approve()

	commit(t, other, files{rootSkill: "---\ndescription: one\n---\nSecond.\n"})
	before = sourceOf(t, home)
	next()
	waits(before, head(t, other), "beds has a new commit "+head(t, other))
	approve()

	pointed(t, repo, other, fmt.Sprintf(`, "sha": %q`, first))
	before = sourceOf(t, home)
	next()
	applies(before)

	// A commit that the entry pins does not change with the repository.
	commit(t, other, files{rootSkill: "---\ndescription: one\n---\nThird.\n"})
	before = sourceOf(t, home)
	next()
	if got := sourceOf(t, home); got.Active != before.Active || got.Waiting != nil {
		t.Errorf("%+v %+v", got, got.Waiting)
	}
	pointed(t, repo, other, fmt.Sprintf(`, "sha": %q`, head(t, other)))
	next()
	applies(before)

	// A check does not contact a new address, so one that is not there is no failure.
	pointed(t, repo, filepath.Join(t.TempDir(), "absent"), "")
	before = sourceOf(t, home)
	next()
	waits(before, head(t, repo), "comes from a new address")

	pointed(t, repo, other, "")
	if err := os.Rename(other, other+"-gone"); err != nil {
		t.Fatal(err)
	}
	next()
	if got := sourceOf(t, home); got.Active != before.Active ||
		!strings.Contains(got.LastError, `repository of the package "beds" cannot be read`) {
		t.Errorf("%+v", got)
	}
}

// A chosen package waits when the marketplace drops it, and one that was not chosen does not.
func TestAChosenPackageThatIsGone(t *testing.T) {
	_, repo, home := followed(t)
	other := testrepo.New(t, files{rootSkill: "---\ndescription: one\n---\nFirst.\n"})
	market := func(entries string) {
		commit(t, repo, files{".claude-plugin/marketplace.json": `{"name": "garden", "plugins": [
			{"name": "a", "source": "./a"}` + entries + `]}`})
	}
	beds := fmt.Sprintf(`, {"name": "beds", "source": {"source": "url", "url": %q}}`, other)
	market(beds + fmt.Sprintf(`, {"name": "shed", "source": {"source": "url", "url": %q}}`, other+"-none"))
	found, err := home.PrepareChoice(bg, "garden", nil, []string{"shed"})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(home.Activate(bg, found), found.Close()); err != nil {
		t.Fatal(err)
	}
	before := sourceOf(t, home)

	// A new entry and a dropped one that nobody chose need no person.
	market(beds + fmt.Sprintf(`, {"name": "new", "source": {"source": "url", "url": %q}}`, other+"-new"))
	makeDue(t, home)
	check(t, home)
	after := sourceOf(t, home)
	if after.Active == before.Active || after.Waiting != nil || after.LastError != "" {
		t.Fatalf("%+v %+v", after, after.Waiting)
	}

	market("")
	makeDue(t, home)
	check(t, home)
	got := sourceOf(t, home)
	if got.Active != after.Active || got.Waiting == nil ||
		!strings.Contains(strings.Join(got.Waiting.Reasons, "; "), "the chosen package beds is no longer in the") {
		t.Errorf("%+v %+v", got, got.Waiting)
	}
}
