package catalog

import (
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/testrepo"
)

func TestVersionRanges(t *testing.T) {
	for _, c := range []struct{ constraint, fits, not string }{
		{"1.2.3", "1.2.3 v1.2.3 1.2.3+b", "1.2.4 1.2.3-rc.1"},
		{"=1.2", "1.2.0 1.2.9", "1.3.0 1.1.9"},
		{"v2", "2 2.9.9", "3.0.0 1.9.9"},
		{"^1.2", "1.2 1.9.0", "1.1.9 2.0.0 2.0.0-rc.1"},
		{"^0.2.3", "0.2.3 0.2.9", "0.3.0 0.2.2"},
		{"^0.0.3", "0.0.3", "0.0.4 0.0.2"},
		{"^0.0", "0.0.9", "0.1.0"},
		{"^0", "0.9.9", "1.0.0"},
		{"~1.2.3", "1.2.3 1.2.9", "1.3.0 1.2.2"},
		{"~1.2", "1.2.0", "1.3.0"},
		{"~1", "1.9.0", "2.0.0"},
		{">1.2", "1.3.0", "1.2.9"},
		{">1.2.3", "1.2.4", "1.2.3"},
		{">= 1.0 <2", "1.0 1.9.9", "0.9.9 2.0.0"},
		{"<=1.2", "1.2.9", "1.3.0"},
		{"<=1.2.3", "1.2.3", "1.2.4"},
		{"<2", "1.9.9", "2.0.0"},
		{"1.x || >=3.0.0", "1.5.0 3.0.0", "2.0.0"},
		{"*", "0.0.1 99.0.0", "1.0.0-rc.1"},
		{">=1.2.3-rc.2", "1.2.3-rc.2 1.2.3-rc.10 1.2.3 1.3.0", "1.2.3-rc.1 1.2.3-alpha 1.3.0-rc.1"},
	} {
		for text, want := range map[string]bool{c.fits: true, c.not: false} {
			for _, installed := range strings.Fields(text) {
				got := unfit(pkgformat.Package{Version: installed}, c.constraint)
				if (got == "") != want {
					t.Errorf("%s in %q: %q", installed, c.constraint, got)
				}
			}
		}
	}
	for _, unread := range []string{"1.0 - 2.0", "latest", "^1.2 ||", "1,2", ">*", "~>1.0", "x.2", "1.2-rc"} {
		if _, ok := readRange(unread); ok {
			t.Errorf("%q was read", unread)
		}
	}
	// A commit that looks like a number is no version.
	for _, pkg := range []pkgformat.Package{
		{Version: "123456789012", VersionFromCommit: true}, {Version: "abc123"}, {Version: "x"},
	} {
		if got := unfit(pkg, ">=1"); !strings.Contains(got, "no version that can be compared") {
			t.Errorf("%+v: %q", pkg, got)
		}
	}
}

func TestDependencyVersionTurnsAPackageOff(t *testing.T) {
	beech := testrepo.Isolate(t)
	entry := func(name, more string) string {
		return `{"name": "` + name + `", "source": "./` + name + `"` + more + `}`
	}
	needs := func(constraint string) string {
		return `, "dependencies": [{"name": "base", "version": "` + constraint + `"}]`
	}
	files := map[string]string{".claude-plugin/marketplace.json": `{"name": "m", "plugins": [` +
		entry("base", `, "version": "1.4.0"`) + "," + entry("fits", needs("^1.2")) + "," +
		entry("old", needs("^2")) + "," + entry("unread", needs("newest")) + `]}`}
	for _, name := range []string{"base", "fits", "old", "unread"} {
		files[name+"/skills/"+name+"/SKILL.md"] = "---\ndescription: one\n---\nText.\n"
	}
	install(t, testrepo.New(t, files))
	dir := testrepo.Dir(t)
	configure(t, beech, []config.Rule{{Name: "r", Directory: dir, Packages: []string{"fits@m", "old@m", "unread@m"}}}, nil)

	view := resolve(dir, scope.DefaultRole)
	if got := offered(view); !slices.Equal(got, []string{"base:base", "fits:fits", "unread:unread"}) {
		t.Errorf("%q", got)
	}
	want := `its dependency base@m has the version 1.4.0, and it asks for "^2"`
	if got := reasons(view)["old:old"]; got != "the package is off: "+want {
		t.Errorf("%q", got)
	}
	notes := strings.Join(view.Notes, "\n")
	for _, part := range []string{
		"the package old@m is off: " + want,
		`unread@m asks for the version "newest" of base@m: Beech cannot read this range`,
	} {
		if !strings.Contains(notes, part) {
			t.Errorf("no note %q in %q", part, notes)
		}
	}
	if strings.Contains(notes, `"^1.2"`) {
		t.Errorf("a range that fits needs no note: %q", notes)
	}
}
