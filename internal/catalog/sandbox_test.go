package catalog

import (
	"encoding/json/v2"
	"maps"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

func TestConfine(t *testing.T) {
	beech := testrepo.Isolate(t)
	market(t, "m", map[string][]string{"base": nil, "good": {"base"}, "lone": nil})
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	source, err := home.Source("m")
	if err != nil {
		t.Fatal(err)
	}
	dir := testrepo.Dir(t)
	grants := map[string]config.Grant{
		"good@m": {Source: source.Address, Git: true}, "base@m": {Source: "https://example.invalid", Git: true},
	}
	write := func(sandbox []string) {
		data, err := json.Marshal(config.Config{Version: 1, SecretStore: "file", Grants: grants, Rules: []config.Rule{
			{Name: "a", Directory: dir, Packages: []string{"good@m"}, Sandbox: sandbox},
			{Name: "b", Global: true, Packages: []string{"lone@m"}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		testrepo.Write(t, beech, map[string]string{"config.json": string(data)})
	}
	// confined are the packages in the sandbox, each with whether it has the grant.
	confined := func() map[string]bool {
		view, got := resolve(dir, scope.DefaultRole), map[string]bool{}
		for _, key := range []string{"base@m", "good@m", "lone@m"} {
			pkg, _, ok := view.Installed(key)
			if !ok {
				t.Fatalf("%s is not there: %v", key, view.Problems)
			}
			if pkg.Confined {
				got[key] = pkg.Grant.Git
			}
		}
		return got
	}
	tests := []struct {
		sandbox []string
		want    map[string]bool
	}{
		{nil, map[string]bool{}},
		// "*" is what the rule turns on, with what that needs. A grant of another source does not count.
		{[]string{config.EachPackage}, map[string]bool{"base@m": false, "good@m": true}},
		{[]string{"good@m"}, map[string]bool{"good@m": true}},
		{[]string{"lone@m"}, map[string]bool{"lone@m": false}},
	}
	for _, test := range tests {
		write(test.sandbox)
		if got := confined(); !maps.Equal(got, test.want) {
			t.Errorf("%v: %v, want %v", test.sandbox, got, test.want)
		}
	}
	view := resolve(dir, scope.DefaultRole)
	if _, _, ok := view.Installed("none@m"); ok {
		t.Error("a package that is not installed")
	}

	// Without a readable config.json or a copy of it, nothing is known to be free of the sandbox.
	blind := testrepo.Isolate(t)
	market(t, "m", map[string][]string{"lone": nil})
	testrepo.Write(t, blind, map[string]string{"config.json": "{"})
	view = resolve(dir, scope.DefaultRole)
	if pkg, _, ok := view.Installed("lone@m"); !ok || !pkg.Confined || pkg.Unconfinable == "" {
		t.Errorf("%v %+v", ok, pkg)
	}
	if own := view.Confine(Package{}); own.Confined {
		t.Error("a server that a person added is in no package")
	}
	if len(view.Problems) == 0 {
		t.Error("the broken file is not reported")
	}
}
