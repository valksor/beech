package catalog

import (
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/testrepo"
)

const (
	stdioServer = `{"mcpServers":{"almanac":{"command":"almanac"}}}`
	// The second name has a space, and the third server uses SSE.
	bedServers = `{"mcpServers":{"almanac":{"command":"almanac"},"odd one":{"command":"odd"},` +
		`"old":{"type":"sse","url":"https://old.example.invalid/sse"},"wrong":{"command":""}}}`
)

// plot installs beds with servers, its dependency kit, and pots, which has only a server and a program.
func plot(t *testing.T) (beech, dir string) {
	t.Helper()
	beech = testrepo.Isolate(t)
	install(t, testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"shed","plugins":[{"name":"beds","source":"./beds"},` +
			`{"name":"kit","source":"./kit"},{"name":"pots","source":"./pots"}]}`,
		"beds/.claude-plugin/plugin.json": `{"name":"beds","dependencies":["kit"]}`,
		"beds/.mcp.json":                  bedServers,
		"beds/skills/s/SKILL.md":          "Beds.\n",
		"kit/skills/s/SKILL.md":           "Kit.\n",
		"pots/.mcp.json":                  stdioServer,
		"pots/bin/water":                  "#!/bin/sh\n",
	}))
	return beech, testrepo.Dir(t)
}

// serverReasons are the reasons by public name.
func serverReasons(view View) map[string]string {
	result := map[string]string{}
	for _, s := range view.Servers {
		result[s.Name] = s.Reason
	}
	return result
}

func TestServersByRulesAndRoles(t *testing.T) {
	beech, dir := plot(t)
	const beds, one = "beds@shed", "beds@shed/server/almanac"
	for name, test := range map[string]struct {
		rules []config.Rule
		roles map[string]config.Role
		role  string
		// offered are public names, and reasons a part of the reason of another one.
		offered []string
		reasons map[string]string
	}{
		"no rule": {reasons: map[string]string{"almanac": "no matching rule", "pots_almanac": "no matching rule"}},
		"by its package": {
			rules:   []config.Rule{{Name: "r", Global: true, Packages: []string{beds}}},
			offered: []string{"almanac", "old"},
			reasons: map[string]string{"odd_one": "broken", "wrong": "broken", "pots_almanac": "no matching rule"},
		},
		"by its reference": {
			rules:   []config.Rule{{Name: "r", Global: true, Items: []string{one}}},
			offered: []string{"almanac"},
			reasons: map[string]string{"old": "no matching rule"},
		},
		"turned off": {
			rules:   []config.Rule{{Name: "r", Global: true, Packages: []string{beds}, Off: []string{one}}},
			offered: []string{"old"},
			reasons: map[string]string{"almanac": `the rule "r" turns it off`},
		},
		"its package off": {
			rules:   []config.Rule{{Name: "r", Global: true, Items: []string{one}, Off: []string{beds}}},
			reasons: map[string]string{"almanac": "turns its package off"},
		},
		"a dependency off": {
			rules:   []config.Rule{{Name: "r", Global: true, Items: []string{one}, Off: []string{"kit@shed"}}},
			reasons: map[string]string{"almanac": "its dependency kit@shed is off"},
		},
		"hidden by the role": {
			rules:   []config.Rule{{Name: "r", Global: true, Packages: []string{beds, "pots@shed"}}},
			roles:   map[string]config.Role{"pots": {Items: []string{"pots@shed/server/almanac"}}},
			role:    "pots",
			offered: []string{"pots_almanac"},
			reasons: map[string]string{"almanac": `the role "pots" does not allow it`},
		},
		"the role of a package": {
			rules:   []config.Rule{{Name: "r", Global: true, Packages: []string{beds, "pots@shed"}}},
			roles:   map[string]config.Role{"beds": {Packages: []string{beds}}},
			role:    "beds",
			offered: []string{"almanac", "old"},
			reasons: map[string]string{"pots_almanac": "does not allow it"},
		},
	} {
		configure(t, beech, test.rules, test.roles)
		role := test.role
		if role == "" {
			role = scope.DefaultRole
		}
		view := resolve(dir, role)
		got := serverReasons(view)
		var offered []string
		for _, s := range view.Servers {
			if s.Offered() {
				offered = append(offered, s.Name)
			}
		}
		if !slices.Equal(offered, test.offered) {
			t.Errorf("%s: offered %v, and not %v: %v", name, offered, test.offered, got)
		}
		for server, part := range test.reasons {
			if !strings.Contains(got[server], part) {
				t.Errorf("%s: %s: %q has no %q", name, server, got[server], part)
			}
		}
		// A package that is off has a note of its own.
		if len(view.Notes) != 0 && name != "a dependency off" {
			t.Errorf("%s: %v", name, view.Notes)
		}
	}
}

func TestServerNotesAndLookup(t *testing.T) {
	beech, dir := plot(t)
	configure(t, beech, []config.Rule{{Name: "r", Global: true, Items: []string{
		"beds@shed/server/almanac", "beds@shed/server/gone",
	}}}, nil)
	view := resolve(dir, scope.DefaultRole)
	if len(view.Notes) != 1 || !strings.Contains(view.Notes[0], "beds@shed/server/gone, which is not installed") {
		t.Errorf("%v", view.Notes)
	}
	for _, name := range []string{"almanac", "beds:almanac", "beds@shed:almanac"} {
		if s, err := view.Server(name, false); err != nil || s.Ref() != "beds@shed/server/almanac" {
			t.Errorf("%s: %v %+v", name, err, s)
		}
	}
	// A server that is not offered is like one that does not exist.
	_, hidden := view.Server("pots_almanac", false)
	_, absent := view.Server("absent", false)
	if hidden == nil || absent == nil ||
		strings.ReplaceAll(hidden.Error(), "pots_almanac", "absent") != absent.Error() {
		t.Errorf("%v / %v", hidden, absent)
	}
	if s, err := view.Server("pots:almanac", true); err != nil || s.Name != "pots_almanac" {
		t.Errorf("%v %+v", err, s)
	}
	if _, err := view.Server("absent", true); err == nil || !strings.Contains(err.Error(), "beech server list") {
		t.Errorf("%v", err)
	}
}

func TestPackageWithOnlyServers(t *testing.T) {
	beech, dir := plot(t)
	rules := []config.Rule{{Name: "r", Global: true, Packages: []string{"pots@shed"}}}
	roles := map[string]config.Role{scope.DefaultRole: {All: true, Write: true}, "other": {Write: true}}
	configure(t, beech, rules, roles)
	found, err := resolve(dir, scope.DefaultRole).Package("pots")
	if err != nil || found.Name != "pots" || found.Source == "" || found.Root == "" || len(found.Snapshots) != 1 {
		t.Errorf("%v %+v", err, found)
	}
	if _, err := resolve(dir, "other").Package("pots"); err == nil {
		t.Error("a role without the server gets the package")
	}
	configure(t, beech, nil, roles)
	if _, err := resolve(dir, scope.DefaultRole).Package("pots"); err == nil {
		t.Error("no rule turns the package on")
	}
}
