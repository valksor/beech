package pkgformat

import (
	"strings"
	"testing"
)

func TestRenames(t *testing.T) {
	market := func(renames string) Marketplace {
		t.Helper()
		found, err := parseFiles(t, map[string]string{
			".claude-plugin/marketplace.json": `{"name":"m","plugins":[{"name":"a","source":"./a"},{"name":"b","source":"./b"}],` +
				`"renames":` + renames + `}`,
			"a/skills/s/SKILL.md": "Text.\n",
			"b/skills/s/SKILL.md": "Text.\n",
		})
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	found := market(`{"old":"mid","mid":"a","gone":null,"b":"a","x":"y","y":"x","lost":"nowhere","self":"self"}`)
	if len(found.Unsupported) != 0 {
		t.Errorf("%+v", found.Unsupported)
	}
	for old, want := range map[string]string{
		"old": "a", "mid": "a",
		// Gone, still there, in a circle, without a package, and not named at all.
		"gone": "", "b": "", "a": "", "x": "", "lost": "", "self": "", "other": "",
	} {
		if name, ok := found.Renamed(old); name != want || ok != (want != "") {
			t.Errorf("%s: %q %v", old, name, ok)
		}
	}
	for _, bad := range []string{`["a"]`, `{"old":1}`, `{"old":"../a"}`, `{"../a":"b"}`} {
		found := market(bad)
		if name, ok := found.Renamed("old"); ok || len(found.Packages) != 2 {
			t.Errorf("%s: %q", bad, name)
		}
		var named []string
		for _, component := range found.Unsupported {
			named = append(named, component.Name)
		}
		if !strings.Contains(strings.Join(named, " "), "renames") {
			t.Errorf("%s is not listed: %+v", bad, found.Unsupported)
		}
	}
}
