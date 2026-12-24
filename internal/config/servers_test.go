package config

import (
	"encoding/json/jsontext"
	"slices"
	"testing"
)

func TestServerReferences(t *testing.T) {
	const ref = "a@m/server/almanac"
	if got, err := ParseRef(ref); err != nil || got.Kind != KindServer || got.Name != "almanac" || got.PackageRef() != "a@m" {
		t.Errorf("%v %+v", err, got)
	}
	for _, text := range []string{"a@m/server/", "a@m/server/x:y", "a@m/server/x y", "a@m/server/x/y", "a@m/servers/x"} {
		if _, err := ParseRef(text); err == nil {
			t.Errorf("%q must be refused", text)
		}
	}
	valid := Config{
		Version: 1,
		Rules:   []Rule{{Name: "r", Global: true, Items: []string{ref}, Off: []string{ref}}},
		Roles:   map[string]Role{"x": {Items: []string{ref}}},
		Servers: map[string]Server{ref: {Source: "x", ReadOnly: []string{"report"}}, "b@m/server/s": {Source: "x"}},
	}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, broken := range map[string]Config{
		"a server as a package": {Version: 1, Rules: []Rule{{Name: "r", Global: true, Packages: []string{ref}}}},
		"a package as approved": {Version: 1, Servers: map[string]Server{"a@m": {Source: "x"}}},
		"a skill as approved":   {Version: 1, Servers: map[string]Server{"a@m/skill/s": {Source: "x"}}},
		"a tool twice":          {Version: 1, Servers: map[string]Server{ref: {Source: "x", ReadOnly: []string{"a", "a"}}}},
		"an empty tool":         {Version: 1, Servers: map[string]Server{ref: {Source: "x", ReadOnly: []string{""}}}},
		"no source":             {Version: 1, Servers: map[string]Server{ref: {ReadOnly: []string{"a"}}}},
	} {
		if err := broken.Validate(); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	if got := valid.Approved(ref, "x"); !slices.Equal(got, []string{"report"}) {
		t.Errorf("%v", got)
	}
	if got := valid.Approved(ref, "y"); got != nil {
		t.Errorf("another source gets %v", got)
	}
	// A removed package takes its approvals with it, and the given configuration stays as it is.
	next := valid.Without(func(r Ref) bool { return r.PackageRef() == "a@m" })
	if _, kept := next.Servers["b@m/server/s"]; !kept || len(next.Servers) != 1 || len(next.Rules[0].Items) != 0 {
		t.Errorf("%+v", next)
	}
	if len(valid.Servers) != 2 || !slices.Equal(valid.Rules[0].Items, []string{ref}) {
		t.Errorf("%+v", valid)
	}
}

func TestOwnServers(t *testing.T) {
	ref, err := ParseRef("server/garden")
	if err != nil || !ref.Own() || ref.Kind != KindServer || ref.Name != "garden" {
		t.Errorf("%v %+v", err, ref)
	}
	for _, text := range []string{"server/", "server/a.b", "server/a/b", "server/a__b", "servers/a"} {
		if _, err := ParseRef(text); err == nil {
			t.Errorf("%q must be refused", text)
		}
	}
	valid := Config{
		Version:    1,
		OwnServers: map[string]jsontext.Value{"garden": []byte(`{ "command":"x", "args":["a"] }`), "bent": []byte(`{}`)},
		Rules: []Rule{{
			Name: "r", Global: true, Items: []string{"server/garden"}, Off: []string{"server/bent"},
			Env: map[string]string{"ZONE": "7", "EMPTY": ""},
		}},
		Roles:   map[string]Role{"x": {Items: []string{"server/garden"}}},
		Servers: map[string]Server{"server/garden": {ReadOnly: []string{"report"}}},
	}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	// The same declaration in another writing is the same text.
	if got, err := valid.Declaration("garden"); err != nil || string(got) != `{"args":["a"],"command":"x"}` {
		t.Errorf("%v %s", err, got)
	}
	if got := valid.Approved("server/garden", ""); !slices.Equal(got, []string{"report"}) {
		t.Errorf("%v", got)
	}
}
