package store

import (
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/testrepo"
)

// learned is a newer Beech, which can run one more thing with the same parser.
func learned(t *testing.T, what string) {
	t.Helper()
	before := maps.Clone(pkgformat.Since)
	t.Cleanup(func() { pkgformat.Since = before })
	pkgformat.Since = maps.Clone(before)
	pkgformat.Since[what] = pkgformat.Support() + 1
}

func hookRepo(t *testing.T) string {
	t.Helper()
	files := testrepo.Market("m")
	files[".claude-plugin/marketplace.json"] = `{"name": "m", "plugins": [{"name": "a", "source": "./a"}]}`
	files["a/hooks/hooks.json"] = `{"hooks":{` +
		`"Stop":[{"hooks":[{"type":"command","command":"old"}]}],"PreToolUse":[{"hooks":[{"type":"command","command":"new"}]}]}}`
	return testrepo.New(t, files)
}

// on are the events of the hooks that can run.
func on(snapshot Snapshot) (result []string) {
	for _, pkg := range snapshot.Marketplace.Packages {
		for _, handler := range pkgformat.Handlers(pkg) {
			if handler.Unsupported == "" {
				result = append(result, handler.Event)
			}
		}
	}
	slices.Sort(result)
	return result
}

func TestNewSupportNeedsAnApproval(t *testing.T) {
	testrepo.Isolate(t)
	home, repo := open(t), hookRepo(t)
	first := add(t, home, repo)
	both := []string{"PreToolUse", "Stop"}
	if got := on(first); !slices.Equal(got, both) || fetched(t, home, "m").SameChoice() != true {
		t.Fatalf("before the newer Beech: %q", got)
	}

	learned(t, "event PreToolUse")
	old := loaded(t, home)
	if got := on(old); !slices.Equal(got, []string{"Stop"}) || len(old.Waits()) != 1 {
		t.Errorf("without an approval: %q, waits %q", got, old.Waits())
	}
	found := fetched(t, home, "m")
	if found.Snapshot.ID != first.ID || found.SameChoice() {
		t.Error("the same commit needs an approval")
	}
	if err := home.Activate(bg, found); err != nil {
		t.Fatal(err)
	}
	now := loaded(t, home)
	if got := on(now); !slices.Equal(got, both) || len(now.Waits()) != 0 {
		t.Errorf("after the approval: %q, waits %q", got, now.Waits())
	}
	if !fetched(t, home, "m").SameChoice() {
		t.Error("nothing is left to approve")
	}
}

func TestRollbackKeepsTheApprovalOfTheSnapshot(t *testing.T) {
	testrepo.Isolate(t)
	home, repo := open(t), hookRepo(t)
	add(t, home, repo)
	learned(t, "type command")
	testrepo.Write(t, repo, map[string]string{"later.txt": "later\n"})
	testrepo.Commit(t, repo)
	update(t, home, "m")
	if got := on(loaded(t, home)); len(got) != 2 {
		t.Fatalf("%q", got)
	}
	for _, want := range []int{0, 2} {
		if err := home.Rollback(bg, "m", source(t, home, "m")); err != nil {
			t.Fatal(err)
		}
		if got := on(loaded(t, home)); len(got) != want {
			t.Errorf("%q, and not %d", got, want)
		}
	}
}

func TestCheckKeepsTheApproval(t *testing.T) {
	testrepo.Isolate(t)
	home, repo := open(t), hookRepo(t)
	learned(t, "event Stop")
	add(t, home, repo)
	learned(t, "event PreToolUse")
	testrepo.Write(t, repo, map[string]string{"later.txt": "later\n"})
	testrepo.Commit(t, repo)
	prepare := func() *Candidate {
		t.Helper()
		found, err := home.PrepareCheck(bg, "m", source(t, home, "m"))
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
	if err := home.Activate(bg, prepare()); err != nil {
		t.Fatal(err)
	}
	if got := on(loaded(t, home)); !slices.Equal(got, []string{"Stop"}) {
		t.Errorf("%q", got)
	}

	// A person approves the active commit while a check has a newer one.
	testrepo.Write(t, repo, map[string]string{"later.txt": "latest\n"})
	testrepo.Commit(t, repo)
	late := prepare()
	active := loaded(t, home)
	seen := source(t, home, "m")
	approved, err := home.PreparePinned(bg, Pinned{
		Name: "m", Address: seen.Address, Ref: seen.Ref, Digest: active.Digest,
		Chosen: seen.Chosen, Commits: active.Commits,
	}, &seen)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(home.Activate(bg, approved), approved.Close()); err != nil {
		t.Fatal(err)
	}
	if err := home.Activate(bg, late); !errors.Is(err, errChanged) {
		t.Errorf("%v", err)
	}
	if got := loaded(t, home); got.ID != active.ID || len(on(got)) != 2 {
		t.Errorf("the approval is lost: %q", on(got))
	}
}

// A new parse keeps the level, and a snapshot without one has the first.
func TestNewParseKeepsTheApproval(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	learned(t, "event PreToolUse")
	add(t, home, hookRepo(t))
	rewrite(t, loaded(t, home), func(m map[string]any) { m["format"] = snapshotFormat + 1 })
	if got := on(loaded(t, home)); len(got) != 2 {
		t.Errorf("%q", got)
	}
}

// The formats before the support level: what they could run stays on, and nothing else.
func TestOldFormatsHaveNoSupport(t *testing.T) {
	for _, format := range []int{0, 4} {
		testrepo.Isolate(t)
		home := open(t)
		add(t, home, hookRepo(t))
		rewrite(t, loaded(t, home), func(m map[string]any) { m["format"] = format })
		if got := on(loaded(t, home)); len(got) != 2 {
			t.Errorf("format %d: %q", format, got)
		}
		learned(t, "event PreToolUse")
		if got := on(loaded(t, home)); !slices.Equal(got, []string{"Stop"}) {
			t.Errorf("format %d with a newer Beech: %q", format, got)
		}
		delete(pkgformat.Since, "event PreToolUse")
	}
}

// A package that an older Beech refused has no copy, so only a new approval brings it. One whose repository could not
// be read keeps that reason, because an approval changes nothing.
func TestPackageWithoutACopyWaits(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	other, _, _ := otherRepo(t)
	gone := t.TempDir() + "/gone"
	add(t, home, marketOf(t, remoteEntry("beds", byURL(other)), remoteEntry("lost", byURL(gone))))
	stored := loaded(t, home)
	why := packageOf(t, stored, "lost").Unavailable
	if len(stored.Waits()) != 0 || why == "" {
		t.Fatalf("%q, %q", stored.Waits(), why)
	}
	rewrite(t, stored, func(m map[string]any) { m["format"] = 4 })
	again := loaded(t, home)
	if got := packageOf(t, again, "lost").Unavailable; len(again.Waits()) != 0 || got != why {
		t.Errorf("%q: %q, and not %q", again.Waits(), got, why)
	}
	rewrite(t, stored, func(m map[string]any) {
		packages := m["marketplace"].(map[string]any)["packages"].([]any)
		for i, pkg := range packages {
			if pkg.(map[string]any)["name"] == "beds" {
				packages[i] = map[string]any{"name": "beds", "unavailable": "refused"}
			}
		}
	})
	again = loaded(t, home)
	if got := again.Waits(); !slices.Equal(got, []string{"can use the package beds"}) ||
		!strings.Contains(packageOf(t, again, "beds").Unavailable, "beech source update m") {
		t.Errorf("%q", got)
	}
}

// An older Beech refused "strict": false and kept no copy. The same commit brings the package after an approval.
func TestEntryThatAnOlderBeechRefused(t *testing.T) {
	testrepo.Isolate(t)
	home := open(t)
	files := testrepo.Market("m")
	files[".claude-plugin/marketplace.json"] = `{"name":"m","plugins":[{"name":"a","source":"./a","strict":false}]}`
	add(t, home, testrepo.New(t, files))
	first := loaded(t, home)
	rewrite(t, first, func(m map[string]any) {
		m["format"] = 5
		delete(m, "support")
		m["marketplace"].(map[string]any)["packages"] = []any{map[string]any{"name": "a", "unavailable": "strict"}}
	})
	if err := removeAll(filepath.Join(first.Dir, "cache")); err != nil {
		t.Fatal(err)
	}
	if got := loaded(t, home); packageOf(t, got, "a").Unavailable == "" || len(got.Waits()) != 1 {
		t.Errorf("before the approval: %q", got.Waits())
	}
	found := fetched(t, home, "m")
	if found.Snapshot.ID != first.ID || found.SameChoice() {
		t.Error("the same commit needs an approval")
	}
	if err := home.Activate(bg, found); err != nil {
		t.Fatal(err)
	}
	if got := loaded(t, home); packageOf(t, got, "a").Unavailable != "" || len(got.Waits()) != 0 {
		t.Errorf("after the approval: %q", got.Waits())
	}
}
