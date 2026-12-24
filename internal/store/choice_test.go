package store

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/testrepo"
)

// loggedFetches puts a Git in front of the real one that writes each fetched address to a file. before is shell text
// that runs for a fetch, with the address in $address.
func loggedFetches(t *testing.T, before string) (fetched func() []string) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	script := fmt.Sprintf(`#!/bin/sh
fetching= address= next=
for a in "$@"; do
  [ -n "$next" ] && address=$a && next=
  [ "$a" = fetch ] && fetching=1
  [ "$a" = -- ] && next=1
done
if [ -n "$fetching" ]; then
  echo "$address" >> %q
  %s
fi
exec %q "$@"
`, log, before, real)
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() []string {
		lines := strings.Fields(testrepo.Read(t, log))
		if err := os.Remove(log); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		slices.Sort(lines)
		return lines
	}
}

func beds(t *testing.T, text string) string {
	t.Helper()
	return testrepo.New(t, map[string]string{"skills/s/SKILL.md": bed(text)})
}

// many is a marketplace with "a" of its own, the given entries and then entries of repositories that are not there.
func many(t *testing.T, absent int, entries ...string) string {
	t.Helper()
	for i := range absent {
		entries = append(entries, remoteEntry(fmt.Sprintf("absent%d", i), byURL(fmt.Sprintf("/nonexistent/r%d", i))))
	}
	if len(entries) == 0 {
		return testrepo.New(t, testrepo.Market("m"))
	}
	return marketOf(t, entries...)
}

func chosenAdd(t *testing.T, home Store, repo string, chosen []string) Snapshot {
	t.Helper()
	found, err := home.PrepareNamed(bg, repo, "", chosen, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := found.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := home.Activate(bg, found); err != nil {
		t.Fatal(err)
	}
	return loaded(t, home)
}

// loaded is the active snapshot, which unlike that of a candidate stays.
func loaded(t *testing.T, home Store) Snapshot {
	t.Helper()
	snapshot, err := home.Load("m")
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func choose(t *testing.T, home Store, add, remove []string) Snapshot {
	t.Helper()
	found, err := home.PrepareChoice(bg, "m", add, remove)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := found.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := home.Activate(bg, found); err != nil {
		t.Fatal(err)
	}
	return loaded(t, home)
}

func TestTooManyRepositoriesWithoutAChoice(t *testing.T) {
	testrepo.Isolate(t)
	repo := many(t, 12)
	fetches := loggedFetches(t, "")
	home := open(t)
	snapshot := add(t, home, repo)

	if got := fetches(); !slices.Equal(got, []string{repo}) {
		t.Errorf("only the marketplace is read: %q", got)
	}
	if len(snapshot.NotChosen()) != 12 || packageOf(t, snapshot, "a").Unavailable != "" {
		t.Errorf("%+v", snapshot.Marketplace.Packages)
	}
	want := `not chosen: run "beech source choose m --add absent0"`
	if got := packageOf(t, snapshot, "absent0").Unavailable; got != want {
		t.Errorf("%q", got)
	}
	// The choice of nothing stays, also over a read of the file.
	if got := source(t, home, "m"); got.Chosen == nil || len(got.Chosen) != 0 {
		t.Errorf("%#v", got.Chosen)
	}
	if state := testrepo.Read(t, filepath.Join(home.Dir(), "state.json")); !strings.Contains(state, `"chosen": []`) {
		t.Errorf("%s", state)
	}
}

// Up to 10 other repositories are all read, and no choice is recorded.
func TestTenRepositoriesAreAllRead(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	snapshot := add(t, home, many(t, 10))
	if len(snapshot.NotChosen()) != 0 || source(t, home, "m").Chosen != nil {
		t.Errorf("%+v", snapshot.Marketplace.Packages)
	}
	if got := packageOf(t, snapshot, "absent9").Unavailable; !strings.Contains(got, "is not a folder") {
		t.Errorf("%q", got)
	}
}

func TestChoiceOfPackages(t *testing.T) {
	testrepo.Isolate(t)
	first, second, third := beds(t, "one"), beds(t, "two"), beds(t, "three")
	repo := many(t, 12, remoteEntry("first", byURL(first)), remoteEntry("second", byURL(second)),
		remoteEntry("third", byURL(third)))
	fetches := loggedFetches(t, "")
	home := open(t)
	snapshot := chosenAdd(t, home, repo, []string{"second", "first"})

	if got, want := fetches(), sortedOf(repo, first, second); !slices.Equal(got, want) {
		t.Errorf("%q, not %q", got, want)
	}
	if copied(t, snapshot, "second", "skills/s/SKILL.md") != bed("two") || !packageOf(t, snapshot, "third").NotChosen {
		t.Errorf("%+v", snapshot.Marketplace.Packages)
	}
	if got := source(t, home, "m").Chosen; !slices.Equal(got, []string{"first", "second"}) {
		t.Errorf("%q", got)
	}

	// An update and a check keep the choice, and a check does not contact what is not chosen.
	commit(t, repo, "new text")
	update(t, home, "m")
	snapshot = loaded(t, home)
	if !packageOf(t, snapshot, "third").NotChosen || copied(t, snapshot, "first", "skills/s/SKILL.md") != bed("one") {
		t.Errorf("%+v", snapshot.Marketplace.Packages)
	}
	fetches()
	commit(t, repo, "newer text")
	found, err := home.PrepareCheck(bg, "m", source(t, home, "m"))
	if err != nil {
		t.Fatal(err)
	}
	if err := found.Close(); err != nil {
		t.Fatal(err)
	}
	if got, want := fetches(), sortedOf(repo, first, second); !slices.Equal(got, want) {
		t.Errorf("a check read %q, not %q", got, want)
	}

	before := source(t, home, "m")
	added := choose(t, home, []string{"third"}, []string{"first"})
	if copied(t, added, "third", "skills/s/SKILL.md") != bed("three") || !packageOf(t, added, "first").NotChosen {
		t.Errorf("%+v", added.Marketplace.Packages)
	}
	after := source(t, home, "m")
	if !slices.Equal(after.Chosen, []string{"second", "third"}) || after.Previous != before.Active {
		t.Errorf("%+v", after)
	}

	// A rollback keeps the choice, and the next update reads it again.
	rollback(t, home, "m")
	if got := source(t, home, "m"); !slices.Equal(got.Chosen, after.Chosen) || got.Active != before.Active {
		t.Errorf("%+v", got)
	}
	back, err := home.Load("m")
	if err != nil || copied(t, back, "first", "skills/s/SKILL.md") != bed("one") {
		t.Errorf("%v %+v", err, back.Marketplace.Packages)
	}
	update(t, home, "m")
	again := loaded(t, home)
	if again.ID == back.ID || !packageOf(t, again, "first").NotChosen ||
		copied(t, again, "third", "skills/s/SKILL.md") != bed("three") {
		t.Errorf("%+v", again.Marketplace.Packages)
	}
}

func sortedOf(values ...string) []string {
	slices.Sort(values)
	return values
}

// A package whose repository gives nothing changes no commit, and the choice must still be kept.
func TestChoiceThatChangesNoCommit(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	repo := many(t, 12)
	old := chosenAdd(t, home, repo, nil)
	next := choose(t, home, []string{"absent1"}, nil)
	if next.ID == old.ID || next.NotChosen()[0] != "absent0" || len(next.NotChosen()) != 11 {
		t.Errorf("%s %s %q", old.ID, next.ID, next.NotChosen())
	}
	if got := source(t, home, "m"); !slices.Equal(got.Chosen, []string{"absent1"}) || got.Previous != old.ID {
		t.Errorf("%+v", got)
	}
}

func TestSameChoice(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	repo := many(t, 0, remoteEntry("first", byURL(beds(t, "one"))))
	add(t, home, repo)
	for _, c := range []struct{ add, remove []string }{{add: []string{"first"}}, {add: []string{"a"}}} {
		found, err := home.PrepareChoice(bg, "m", c.add, c.remove)
		if err != nil {
			t.Fatal(err)
		}
		if !found.SameChoice() || found.Chosen() != nil {
			t.Errorf("%+v: %q", c, found.Chosen())
		}
		if err := found.Close(); err != nil {
			t.Error(err)
		}
	}
	found, err := home.PrepareChoice(bg, "m", nil, []string{"first"})
	if err != nil {
		t.Fatal(err)
	}
	if found.SameChoice() || found.Chosen() == nil || len(found.Chosen()) != 0 {
		t.Errorf("%#v", found.Chosen())
	}
	if err := found.Close(); err != nil {
		t.Error(err)
	}
}

func TestChoiceRefusesNames(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	add(t, home, many(t, 0, remoteEntry("garden-beds", byURL(beds(t, "one")))))
	for _, c := range []struct {
		add, remove []string
		want        string
	}{
		{add: []string{"garden-bed"}, want: `no package "garden-bed". Close names: garden-beds`},
		{add: []string{"zzzzzz"}, want: `no package "zzzzzz"`},
		{remove: []string{"gardn-beds"}, want: "Close names: garden-beds"},
		{remove: []string{"a"}, want: "the marketplace's own repository"},
		{add: []string{"a"}, remove: []string{"a"}, want: "at the same time"},
	} {
		_, err := home.PrepareChoice(bg, "m", c.add, c.remove)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

// A source that was read in full keeps that, when its marketplace grows past the limit.
func TestAMarketplaceThatGrowsPastTheLimit(t *testing.T) {
	testrepo.Isolate(t)
	first := beds(t, "one")
	repo := many(t, 0, remoteEntry("first", byURL(first)))
	home := open(t)
	add(t, home, repo)

	grown := []string{remoteEntry("first", byURL(first))}
	for i := range 12 {
		grown = append(grown, remoteEntry(fmt.Sprintf("new%d", i), byURL(fmt.Sprintf("/nonexistent/n%d", i))))
	}
	testrepo.Write(t, repo, map[string]string{".claude-plugin/marketplace.json": `{"name": "m", "plugins": [` +
		`{"name": "a", "source": "./a"}, ` + strings.Join(grown, ", ") + `]}`})
	testrepo.Commit(t, repo)
	update(t, home, "m")
	snapshot := loaded(t, home)
	if copied(t, snapshot, "first", "skills/s/SKILL.md") != bed("one") || len(snapshot.NotChosen()) != 12 ||
		source(t, home, "m").Chosen != nil {
		t.Errorf("%+v %+v", snapshot.Marketplace.Packages, source(t, home, "m"))
	}
}

func TestParallelFetches(t *testing.T) {
	testrepo.Isolate(t)
	marks := t.TempDir()
	// Each of the two waits until the other one runs too, so they fail when one is read after the other.
	loggedFetches(t, fmt.Sprintf(`case "$address" in *pair*)
    touch %[1]q/$$
    i=0
    while [ "$(ls %[1]q | wc -l)" -lt 2 ]; do i=$((i+1)); [ $i -gt 500 ] && exit 1; sleep 0.01; done
  ;; esac`, marks))
	parent := t.TempDir()
	var entries []string
	for _, name := range []string{"pair1", "pair2"} {
		dir := filepath.Join(parent, name)
		testrepo.Write(t, dir, map[string]string{"skills/s/SKILL.md": bed(name)})
		testrepo.Commit(t, dir)
		entries = append(entries, remoteEntry(name, byURL(dir)))
	}
	var shown []string
	home := open(t)
	ctx := WithProgress(bg, func(done, total int) { shown = append(shown, fmt.Sprintf("%d/%d", done, total)) })
	found, err := home.Prepare(ctx, marketOf(t, entries...), "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := found.Close(); err != nil {
			t.Error(err)
		}
	}()
	for _, name := range []string{"pair1", "pair2"} {
		if got := copied(t, found.Snapshot, name, "skills/s/SKILL.md"); got != bed(name) {
			t.Errorf("%s: %q", name, got)
		}
	}
	if !slices.Equal(shown, []string{"0/2", "1/2", "2/2"}) {
		t.Errorf("%q", shown)
	}
}

func TestSlowRepository(t *testing.T) {
	testrepo.Isolate(t)
	limit := fetchLimit
	fetchLimit = time.Second
	t.Cleanup(func() { fetchLimit = limit })
	loggedFetches(t, `case "$address" in *slow*) exec sleep 30 ;; esac`)
	slow := filepath.Join(t.TempDir(), "slow")
	testrepo.Write(t, slow, map[string]string{"skills/s/SKILL.md": bed("x")})
	testrepo.Commit(t, slow)
	repo := marketOf(t, remoteEntry("slow", byURL(slow)), remoteEntry("fine", byURL(beds(t, "one"))))
	snapshot := add(t, open(t), repo)
	if got := packageOf(t, snapshot, "slow").Unavailable; !strings.Contains(got, "did not answer in 1s") {
		t.Errorf("%q", got)
	}
	if got := copied(t, snapshot, "fine", "skills/s/SKILL.md"); got != bed("one") {
		t.Errorf("%q", got)
	}
}

func TestBrokenChoiceInState(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	add(t, home, many(t, 0))
	file := filepath.Join(home.Dir(), "state.json")
	state := testrepo.Read(t, file)
	if strings.Contains(state, "chosen") {
		t.Errorf("a source without a choice has no list: %s", state)
	}
	bad := strings.Replace(state, `"active"`, `"chosen": ["../x"], "active"`, 1)
	if err := os.WriteFile(file, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := home.Sources(); err == nil || !strings.Contains(err.Error(), "not a package name") {
		t.Errorf("%v", err)
	}
}

func TestSnapshotOfAnEarlierFormatKeepsTheChoice(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	add(t, home, many(t, 12))
	stored, err := home.Load("m")
	if err != nil {
		t.Fatal(err)
	}
	rewrite(t, stored, func(m map[string]any) { m["format"] = 2 })
	again, err := home.Load("m")
	if err != nil || len(again.NotChosen()) != 12 ||
		packageOf(t, again, "absent3").Unavailable != packageOf(t, stored, "absent3").Unavailable {
		t.Errorf("%v %+v", err, again.Marketplace.Packages)
	}
}
