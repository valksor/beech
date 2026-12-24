package config

import (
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
