package config

import (
	"reflect"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

func TestGrantsAndSandboxOfRules(t *testing.T) {
	_, beech := open(t)
	read := func(members string) (Config, error) {
		testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,` + members + `}`})
		result, _, err := Read(beech)
		return result, err
	}
	grant := func(members string) string { return `"grants":{"seeds@garden":{"source":"s",` + members + `}}` }
	rule := func(sandbox string) string { return `"rules":[{"name":"g","global":true,"sandbox":` + sandbox + `}]` }

	got, err := read(grant(`"git":true,"read":["~/notes","/srv","./a"],"write":["./out"],"programs":["gh"],` +
		`"network":"all","decide":true`))
	want := Grant{Source: "s", Git: true, Read: []string{"~/notes", "/srv", "./a"}, Write: []string{"./out"},
		Programs: []string{"gh"}, Network: Network{All: true}, Decide: true}
	if err != nil || !reflect.DeepEqual(got.Grants["seeds@garden"], want) {
		t.Errorf("%v: %+v", err, got.Grants)
	}
	got, err = read(grant(`"network":["https://example.invalid"]`))
	if err != nil || got.Grants["seeds@garden"].Network.All || len(got.Grants["seeds@garden"].Network.Origins) != 1 {
		t.Errorf("%v: %+v", err, got.Grants)
	}
	for _, sandbox := range []string{`["*"]`, `["seeds@garden","tools@garden"]`, `[]`} {
		if _, err := read(rule(sandbox)); err != nil {
			t.Errorf("%s: %v", sandbox, err)
		}
	}
	for name, test := range map[string]struct{ members, key string }{
		"an item as the package": {`"grants":{"seeds@garden/skill/s":{"source":"s"}}`, "grants.seeds@garden/skill/s"},
		"no marketplace":         {`"grants":{"seeds":{"source":"s"}}`, "grants.seeds"},
		"no source":              {`"grants":{"seeds@garden":{}}`, "grants.seeds@garden.source"},
		"a relative path":        {grant(`"read":["notes"]`), "grants.seeds@garden"},
		"a control character":    {grant(`"write":["/a\nb"]`), "grants.seeds@garden"},
		"a program with a path":  {grant(`"programs":["/bin/sh"]`), "grants.seeds@garden.programs"},
		"an empty program":       {grant(`"programs":[""]`), "grants.seeds@garden.programs"},
		"another text":           {grant(`"network":"some"`), "network"},
		"no list":                {grant(`"network":true`), "network"},
		"a null network":         {grant(`"network":null`), "network"},
		"an empty origin":        {grant(`"network":[""]`), "grants.seeds@garden.network"},
		"an unknown key":         {grant(`"sockets":true`), "sockets"},
		"all and a package":      {rule(`["*","seeds@garden"]`), "sandbox"},
		"an item in the sandbox": {rule(`["seeds@garden/skill/s"]`), "sandbox"},
		"a text as the sandbox":  {rule(`"*"`), "sandbox"},
	} {
		if _, err := read(test.members); err == nil || !strings.Contains(err.Error(), test.key) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSandboxIsForgottenWithThePackage(t *testing.T) {
	config := Config{
		Version: 1, Rules: []Rule{{Name: "g", Global: true, Sandbox: []string{"seeds@garden", "tools@garden"}}},
		Grants: map[string]Grant{"seeds@garden": {Source: "s"}, "tools@garden": {Source: "s"}},
	}
	seeds := func(ref Ref) bool { return ref.PackageRef() == "seeds@garden" }
	if got := config.Mentions(seeds); len(got) != 1 {
		t.Errorf("%+v", got)
	}
	got := config.Without(seeds)
	if !reflect.DeepEqual(got.Rules[0].Sandbox, []string{"tools@garden"}) || len(got.Grants) != 1 ||
		len(config.Grants) != 2 {
		t.Errorf("%+v", got)
	}
}
