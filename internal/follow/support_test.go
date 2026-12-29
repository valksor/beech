package follow

import (
	"maps"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/store"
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

// The event goes to the address, so a check never applies another one or one more variable.
func TestNewAddressOfAHook(t *testing.T) {
	with := func(members string) store.Snapshot {
		result := parsed(t, files{"tools/hooks/hooks.json": `{"hooks":{"Stop":[{"hooks":[{` + members + `}]}]}}`})
		result.Marketplace.Approve(pkgformat.Support())
		return result
	}
	const address = `"type":"http","url":"https://almanac.example.invalid/v1"`
	old := with(address)
	for name, test := range map[string]struct {
		next  string
		waits bool
	}{
		"the same":            {address, false},
		"another time":        {address + `,"timeout":5`, false},
		"another path":        {`"type":"http","url":"https://almanac.example.invalid/v2"`, true},
		"one more variable":   {address + `,"allowedEnvVars":["SEED_KEY"]`, true},
		"one that never runs": {`"type":"http","url":"ftp://almanac.example.invalid/v1"`, false},
	} {
		if got := supportReasons(old, with(test.next)); (len(got) == 1) != test.waits {
			t.Errorf("%s: %q", name, got)
		}
	}
	// A person saw this address only at a hook that did not run.
	if got := supportReasons(with(address+`,"async":true`), old); len(got) != 1 || !strings.Contains(got[0], "almanac.example.invalid") {
		t.Errorf("a hook that did not run: %q", got)
	}
	calls := func(tool string) store.Snapshot {
		return with(`"type":"mcp_tool","server":"plugin:tools:db","tool":"` + tool + `"`)
	}
	if got := supportReasons(calls("scan"), calls("scan")); len(got) != 0 {
		t.Errorf("the same tool: %q", got)
	}
	if got := supportReasons(calls("scan"), calls("send")); len(got) != 1 || !strings.Contains(got[0], "the tool send") {
		t.Errorf("another tool: %q", got)
	}
	if got := supportReasons(parsed(t, nil), old); len(got) != 1 || !strings.Contains(got[0], "almanac.example.invalid") {
		t.Errorf("a new hook: %q", got)
	}
}
