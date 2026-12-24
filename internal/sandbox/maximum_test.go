package sandbox

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/testrepo"
)

func TestAbove(t *testing.T) {
	testrepo.Isolate(t)
	home, err := filepath.EvalSymlinks(os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	project, other := testrepo.Dir(t), testrepo.Dir(t)
	testrepo.Write(t, home, map[string]string{"notes/inner/a": "a", "secret/key": "k"})
	testrepo.Write(t, project, map[string]string{"data/a": "a"})
	link := func(to, at string) {
		if err := os.Symlink(to, at); err != nil {
			t.Fatal(err)
		}
	}
	link(filepath.Join(home, "secret"), filepath.Join(home, "notes", "out"))
	link(filepath.Join(home, "secret", "later"), filepath.Join(home, "notes", "dangling"))
	link(filepath.Join(home, "notes"), filepath.Join(home, "short"))
	link(filepath.Join(home, "secret"), filepath.Join(project, "cache"))
	link(other, filepath.Join(home, "elsewhere"))

	read := func(paths ...string) config.Grant { return config.Grant{Read: paths} }
	write := func(paths ...string) config.Grant { return config.Grant{Write: paths} }
	network := func(all bool, origins ...string) config.Grant {
		return config.Grant{Network: config.Network{All: all, Origins: origins}}
	}
	programs := func(names ...string) config.Grant { return config.Grant{Programs: names} }
	notes := read("~/notes")
	for name, test := range map[string]struct {
		grant, most config.Grant
		// above is as the flags, and empty for a grant within the maximum.
		above string
	}{
		"git":                            {grant: config.Grant{Git: true}, above: "--git"},
		"git within":                     {grant: config.Grant{Git: true}, most: config.Grant{Git: true}},
		"decide":                         {grant: config.Grant{Decide: true}, above: "--decide"},
		"decide within":                  {grant: config.Grant{Decide: true}, most: config.Grant{Decide: true}},
		"here-documents":                 {grant: config.Grant{HereDocuments: true}, above: "--here-documents"},
		"here-documents within":          {grant: config.Grant{HereDocuments: true}, most: config.Grant{HereDocuments: true}},
		"read":                           {grant: notes, above: "--read ~/notes"},
		"read within":                    {grant: notes, most: notes},
		"read below":                     {grant: read("~/notes/inner", "~/notes/absent/b"), most: notes},
		"read above":                     {grant: notes, most: read("~/notes/inner"), above: "--read ~/notes"},
		"read by its full path":          {grant: read(home + "/notes"), most: notes},
		"read within write":              {grant: notes, most: write("~/notes")},
		"read of a sibling name":         {grant: read("~/notes-more"), most: notes, above: "--read ~/notes-more"},
		"a link that leaves":             {grant: read("~/notes/out/key"), most: notes, above: "--read ~/notes/out/key"},
		"a link to what is not there":    {grant: read("~/notes/dangling"), most: notes, above: "--read ~/notes/dangling"},
		"a link into the maximum":        {grant: read("~/short/inner"), most: notes},
		"a maximum through a link":       {grant: notes, most: read("~/short")},
		"dots behind what is missing":    {grant: read("~/notes/absent/../../secret"), most: notes, above: "--read ~/notes/absent/../../secret"},
		"write":                          {grant: write("~/notes"), above: "--write ~/notes"},
		"write within":                   {grant: write("~/notes/inner"), most: write("~/notes")},
		"write within read only":         {grant: write("~/notes"), most: notes, above: "--write ~/notes"},
		"the project":                    {grant: read("./data"), most: read("./")},
		"the project by another form":    {grant: read("./data"), most: read(project)},
		"a link that leaves the project": {grant: read("./cache"), most: read("./"), above: "--read ./cache"},
		// An agent can make such a link, so it does not widen the maximum.
		"a maximum behind a link of the project": {grant: read("~/secret"), most: read("./cache"),
			above: "--read ~/secret"},
		"a maximum behind a link of the person": {grant: read(other), most: read("~/elsewhere")},
		"programs":                              {grant: programs("git"), above: "--program git"},
		"programs within":                       {grant: programs("git"), most: programs("gh", "git")},
		"one program above":                     {grant: programs("git", "gh"), most: programs("gh"), above: "--program git"},
		"all the network":                       {grant: network(true), above: "--network all"},
		"all within all":                        {grant: network(true), most: network(true)},
		"all above a list": {grant: network(true), most: network(false, "https://example.invalid"),
			above: "--network all"},
		"a list within all": {grant: network(false, "https://example.invalid"), most: network(true)},
		"an origin":         {grant: network(false, "https://example.invalid"), above: "--network https://example.invalid"},
		"the same origin": {grant: network(false, "https://Example.invalid."),
			most: network(false, "https://example.invalid:443")},
		"another port": {grant: network(false, "https://example.invalid:8443"),
			most:  network(false, "https://example.invalid"),
			above: "--network https://example.invalid:8443"},
		"one origin above": {grant: network(false, "https://a.invalid", "https://b.invalid"),
			most: network(false, "https://a.invalid"), above: "--network https://b.invalid"},
		"all of it at once": {grant: config.Grant{Git: true, Decide: true, Read: []string{"~/notes"}},
			most: config.Grant{Read: []string{"~/notes"}}, above: "--git --decide"},
	} {
		got := Above(catalog.Package{Grant: test.grant, Maximum: &test.most}, project).Flags()
		if got != test.above {
			t.Errorf("%s: %q, want %q", name, got, test.above)
		}
		// Without a maximum, nothing is above it.
		if got := Above(catalog.Package{Grant: test.grant}, project).Flags(); got != "" {
			t.Errorf("%s without a maximum: %q", name, got)
		}
	}
}
