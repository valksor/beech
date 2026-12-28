package follow

import (
	"maps"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/pkgformat"
)

// A check applies a commit without what waits for an approval, and never one that adds more of it.
func TestNewSupportStopsOnlyANewHook(t *testing.T) {
	_, repo, home := followed(t)
	hooks := func(event string) files {
		return files{"tools/hooks/hooks.json": hooksOf(event, "", `"command":"true"`)}
	}
	commit(t, repo, files{
		".claude-plugin/marketplace.json": marketplace("garden", "tools"),
		"tools/hooks/hooks.json":          hooksOf("Stop", "", `"command":"true"`),
	})
	check(t, home)
	if got := sourceOf(t, home); got.Waiting != nil {
		t.Fatalf("%+v", got.Waiting)
	}
	before := maps.Clone(pkgformat.Since)
	t.Cleanup(func() { pkgformat.Since = before })
	level := pkgformat.Support()
	pkgformat.Since = map[string]int{"event Stop": level + 1, "event SessionEnd": level + 1}

	commit(t, repo, files{"later.txt": "later\n"})
	makeDue(t, home)
	check(t, home)
	applied := sourceOf(t, home)
	if applied.Waiting != nil {
		t.Fatalf("a hook that waits stops no other commit: %+v", applied.Waiting)
	}
	snapshot, err := home.Load("garden")
	if err != nil {
		t.Fatal(err)
	}
	if got := snapshot.Waits(); snapshot.Support != level || len(got) != 1 {
		t.Errorf("a check gives no approval: level %d, waits %q", snapshot.Support, got)
	}

	commit(t, repo, hooks("SessionEnd"))
	makeDue(t, home)
	check(t, home)
	got := sourceOf(t, home)
	if got.Active != applied.Active || got.Waiting == nil ||
		!strings.Contains(strings.Join(got.Waiting.Reasons, "\n"), "tools has a new hook SessionEnd:") {
		t.Errorf("%+v", got.Waiting)
	}
}

func TestPackageThatAnOlderBeechRefused(t *testing.T) {
	old, next := parsed(t, nil), parsed(t, nil)
	if got := supportReasons(old, next); len(got) != 0 {
		t.Errorf("%q", got)
	}
	old.Marketplace.Packages[0].Unavailable, old.Marketplace.Packages[0].NoCopy = "no copy", true
	if got := supportReasons(old, next); len(got) != 1 || !strings.Contains(got[0], "this Beech can use tools") {
		t.Errorf("%q", got)
	}
}
