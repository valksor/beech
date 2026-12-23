package catalog

import (
	"context"
	"encoding/json/v2"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

func install(t *testing.T, repo string) {
	t.Helper()
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	found, err := home.Prepare(context.Background(), repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(home.Activate(context.Background(), found), found.Close()); err != nil {
		t.Fatal(err)
	}
}

func configure(t *testing.T, beech string, rules []config.Rule, roles map[string]config.Role) {
	t.Helper()
	data, err := json.Marshal(config.Config{Version: 1, Rules: rules, Roles: roles})
	if err != nil {
		t.Fatal(err)
	}
	testrepo.Write(t, beech, map[string]string{"config.json": string(data)})
}

func resolve(dir, role string) View { return Resolve(Caller{Dir: dir, Role: role}) }

func offered(view View) []string {
	var names []string
	for _, item := range view.Items {
		if item.Offered() {
			names = append(names, item.Name)
		}
	}
	return names
}

func reasons(view View) map[string]string {
	result := map[string]string{}
	for _, item := range view.Items {
		result[item.Name] = item.Reason
	}
	return result
}

var everything = []string{"seeds:harvest", "seeds:sower", "tools:beds:plan", "tools:compost", "tools:pruning", "tools:water"}

// garden installs the example and turns on seeds, and with it tools, in the returned directory.
func garden(t *testing.T, roles map[string]config.Role) (beech, dir string) {
	t.Helper()
	beech = testrepo.Isolate(t)
	install(t, testrepo.Example(t))
	dir = testrepo.Dir(t)
	configure(t, beech, []config.Rule{{Name: "garden", Directory: dir, Packages: []string{"seeds@garden"}}}, roles)
	return beech, dir
}

func TestRoles(t *testing.T) {
	beech, dir := garden(t, nil)
	rules := []config.Rule{{Name: "garden", Directory: dir, Packages: []string{"seeds@garden"}}}
	roles := map[string]config.Role{
		"full":   {All: true},
		"empty":  {},
		"items":  {Items: []string{"tools@garden/skill/pruning", "seeds@garden/agent/sower"}},
		"tools":  {Packages: []string{"tools@garden"}},
		"writer": {Write: true},
	}
	configure(t, beech, rules, roles)
	tools := []string{"tools:beds:plan", "tools:compost", "tools:pruning", "tools:water"}
	for role, want := range map[string][]string{
		scope.DefaultRole: everything, // no default entry yet
		"full":            everything,
		"empty":           nil,
		"writer":          nil,
		"items":           {"seeds:sower", "tools:pruning"},
		"tools":           tools,
		"unknown":         nil,
		"Full":            nil,
	} {
		view := resolve(dir, role)
		if got := offered(view); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", role, got, want)
		}
		unknown := role == "unknown" || role == "Full"
		if (len(view.Problems) != 0) != unknown {
			t.Errorf("%s: problems %v", role, view.Problems)
		}
	}
	role, err := scope.Role(new(string), nil)
	view := Resolve(Caller{Dir: dir, Role: role, RoleErr: err})
	if len(offered(view)) != 0 || len(view.Problems) != 1 || view.Problems[0] != err.Error() ||
		!slices.Equal(view.Rules, []string{"garden"}) || reasons(view)["tools:water"] != "the caller gets nothing" {
		t.Errorf("an empty role: %v %v", offered(view), view.Problems)
	}

	roles[scope.DefaultRole] = config.Role{}
	configure(t, beech, rules, roles)
	if got := offered(resolve(dir, scope.DefaultRole)); len(got) != 0 {
		t.Errorf("a narrowed default: %v", got)
	}
	if got := offered(resolve(dir, "full")); !slices.Equal(got, everything) {
		t.Errorf("full beside a narrowed default: %v", got)
	}
}

func TestDirectories(t *testing.T) {
	testrepo.Isolate(t)
	install(t, testrepo.Example(t))
	beech := os.Getenv("BEECH_HOME")
	base := testrepo.Dir(t)
	work := filepath.Join(base, "work", "garden")
	testrepo.Write(t, work, map[string]string{"beds/north/file": "x"})
	testrepo.Write(t, base, map[string]string{"work/garden2/file": "x", "other/file": "x"})
	testrepo.Commit(t, work)
	tree := filepath.Join(testrepo.Dir(t), "tree")
	testrepo.Git(t, work, "", "worktree", "add", "--quiet", "--detach", tree)
	link := filepath.Join(testrepo.Dir(t), "link")
	ruleLink := filepath.Join(testrepo.Dir(t), "rule")
	if err := errors.Join(os.Symlink(work, link), os.Symlink(work, ruleLink),
		os.Symlink(filepath.Join(base, "other"), filepath.Join(work, "outside"))); err != nil {
		t.Fatal(err)
	}

	cases := map[string]struct {
		dir  string
		want bool
	}{
		"the directory":               {work, true},
		"a subfolder":                 {filepath.Join(work, "beds", "north"), true},
		"a link to the directory":     {link, true},
		"a worktree outside the tree": {tree, true},
		"a subfolder of the worktree": {filepath.Join(tree, "beds"), true},
		"another directory":           {filepath.Join(base, "other"), false},
		"the parent":                  {filepath.Join(base, "work"), false},
		"the same name prefix":        {filepath.Join(base, "work", "garden2"), false},
		"a link that leads outside":   {filepath.Join(work, "outside"), false},
	}
	if _, err := os.Stat(filepath.Join(base, "WORK", "Garden")); err == nil {
		cases["another letter case"] = struct {
			dir  string
			want bool
		}{filepath.Join(base, "WORK", "Garden", "Beds"), true}
	} else if runtime.GOOS == "darwin" {
		t.Log("this volume does not ignore letter case")
	}
	// The rule can name the directory itself or a link to it.
	for _, rule := range []string{work, ruleLink} {
		configure(t, beech, []config.Rule{{Name: "garden", Directory: rule, Packages: []string{"tools@garden"}}}, nil)
		for name, test := range cases {
			if got := len(offered(resolve(test.dir, scope.DefaultRole))) > 0; got != test.want {
				t.Errorf("%s, rule %s: offered %v", name, rule, got)
			}
		}
	}
}

func TestRules(t *testing.T) {
	beech, dir := garden(t, nil)
	other := testrepo.Dir(t)
	tools := []string{"tools:beds:plan", "tools:compost", "tools:pruning", "tools:water"}
	here := config.Rule{Name: "here", Directory: dir, Packages: []string{"seeds@garden"}}
	everywhere := config.Rule{Name: "everywhere", Global: true, Items: []string{"tools@garden/skill/pruning"}}
	off := func(refs ...string) config.Rule { return config.Rule{Name: "off", Global: true, Off: refs} }
	for name, test := range map[string]struct {
		rules []config.Rule
		dir   string
		want  []string
	}{
		"no rule":           {nil, dir, nil},
		"the global rule":   {[]config.Rule{here, everywhere}, other, []string{"tools:pruning"}},
		"global and local":  {[]config.Rule{here, everywhere}, dir, everything},
		"an item alone":     {[]config.Rule{everywhere}, dir, []string{"tools:pruning"}},
		"an item with deps": {[]config.Rule{{Name: "i", Global: true, Items: []string{"seeds@garden/agent/sower"}}}, dir, append([]string{"seeds:sower"}, tools...)},
		"an unknown item":   {[]config.Rule{{Name: "i", Global: true, Items: []string{"seeds@garden/agent/nobody"}}}, dir, nil},
		"an item off": {[]config.Rule{here, off("tools@garden/command/water", "seeds@garden/agent/sower")}, dir,
			[]string{"seeds:harvest", "tools:beds:plan", "tools:compost", "tools:pruning"}},
		"a package off": {[]config.Rule{here, off("seeds@garden")}, dir, nil},
		"off in the same rule": {[]config.Rule{{Name: "s", Global: true, Packages: []string{"tools@garden"},
			Off: []string{"tools@garden"}}}, dir, nil},
		"off before packages": {[]config.Rule{off("tools@garden/skill/pruning"), everywhere}, dir, nil},
		"off elsewhere":       {[]config.Rule{here, {Name: "o", Directory: other, Off: []string{"seeds@garden"}}}, dir, everything},
	} {
		configure(t, beech, test.rules, nil)
		if got := offered(resolve(test.dir, scope.DefaultRole)); !slices.Equal(got, test.want) {
			t.Errorf("%s: %v, want %v", name, got, test.want)
		}
	}

	configure(t, beech, []config.Rule{here, off("seeds@garden/command/harvest"), {
		Name: "later", Global: true, Packages: []string{"nothing@garden"}, Off: []string{"tools@garden/skill/absent"},
	}}, map[string]config.Role{scope.DefaultRole: {Items: []string{"x@y/skill/z"}}})
	view := resolve(dir, scope.DefaultRole)
	if got := reasons(view)["seeds:harvest"]; got != `the rule "off" turns it off` {
		t.Errorf("harvest: %q", got)
	}
	if !slices.Equal(view.Rules, []string{"here", "off", "later"}) || len(view.Problems) != 0 {
		t.Errorf("rules %v, problems %v", view.Rules, view.Problems)
	}
	want := []string{
		`the rule "later" names nothing@garden, which is not installed`,
		`the rule "later" names tools@garden/skill/absent, which is not installed`,
		`the role names x@y/skill/z, which is not installed`,
	}
	if !slices.Equal(view.Notes, want) {
		t.Errorf("notes: %q", view.Notes)
	}
}

// market makes one package per entry, with one skill, and the dependencies as given.
func market(t *testing.T, name string, packages map[string][]string) {
	t.Helper()
	files := map[string]string{}
	var plugins []string
	for _, pkg := range slices.Sorted(maps.Keys(packages)) {
		dependencies, err := json.Marshal(packages[pkg])
		if err != nil {
			t.Fatal(err)
		}
		plugins = append(plugins, `{"name":"`+pkg+`","source":"./`+pkg+`","dependencies":`+string(dependencies)+`}`)
		files[pkg+"/skills/"+pkg+"-skill/SKILL.md"] = "---\ndescription: one\n---\nText.\n"
	}
	files[".claude-plugin/marketplace.json"] = `{"name":"` + name + `","plugins":[` + strings.Join(plugins, ",") + `]}`
	install(t, testrepo.New(t, files))
}

func TestDependencies(t *testing.T) {
	beech := testrepo.Isolate(t)
	market(t, "m", map[string][]string{
		"base": nil, "good": {"base"}, "deep": {"good"},
		"lonely": {"absent"}, "above": {"lonely"},
		"one": {"two"}, "two": {"one"}, "self": {"self"}, "outer": {"one"},
	})
	dir := testrepo.Dir(t)
	all := []string{"above@m", "deep@m", "lonely@m", "one@m", "outer@m", "self@m"}
	rules := func(off ...string) []config.Rule {
		return []config.Rule{{Name: "r", Global: true, Packages: all, Off: off}}
	}
	configure(t, beech, rules(), nil)
	view := resolve(dir, scope.DefaultRole)
	want := []string{"base:base-skill", "deep:deep-skill", "good:good-skill"}
	if got := offered(view); !slices.Equal(got, want) {
		t.Errorf("offered: %v", got)
	}
	for name, reason := range map[string]string{
		"lonely:lonely-skill": "the package is off: its dependency absent@m is not installed",
		"above:above-skill":   "the package is off: its dependency lonely@m is off: its dependency absent@m is not installed",
		"one:one-skill":       "the package is off: it is part of a dependency cycle",
		"two:two-skill":       "no matching rule turns it on",
		"self:self-skill":     "the package is off: it is part of a dependency cycle",
		"outer:outer-skill":   "the package is off: its dependency one@m is off: it is part of a dependency cycle",
	} {
		if got := reasons(view)[name]; got != reason {
			t.Errorf("%s: %q", name, got)
		}
	}
	if !slices.Contains(view.Notes, "the package two@m is off: it is part of a dependency cycle") {
		t.Errorf("notes: %q", view.Notes)
	}

	// A dependency that a rule turns off takes each package above it with it.
	configure(t, beech, rules("base@m"), nil)
	view = resolve(dir, scope.DefaultRole)
	if got := offered(view); len(got) != 0 {
		t.Errorf("offered: %v", got)
	}
	if got := reasons(view)["deep:deep-skill"]; got != "the package is off: its dependency good@m is off: its dependency base@m is off" {
		t.Errorf("deep: %q", got)
	}

	// A dependency that the role hides stays hidden, and the package that needs it stays on.
	configure(t, beech, rules(), map[string]config.Role{"deep": {Packages: []string{"deep@m"}}})
	view = resolve(dir, "deep")
	if got := offered(view); !slices.Equal(got, []string{"deep:deep-skill"}) {
		t.Errorf("offered: %v", got)
	}
	if got := reasons(view)["base:base-skill"]; got != `the role "deep" does not allow it` {
		t.Errorf("base: %q", got)
	}
}

func TestPersonOnly(t *testing.T) {
	_, dir := garden(t, map[string]config.Role{"seeds": {Packages: []string{"seeds@garden"}}})
	view := resolve(dir, scope.DefaultRole)
	if got := reasons(view)["tools:frost"]; got != personOnly || slices.Contains(offered(view), "tools:frost") {
		t.Errorf("frost: %q", got)
	}
	for _, name := range []string{"tools:frost", "frost"} {
		if _, err := view.Find(name, ""); err == nil || !strings.Contains(err.Error(), personOnly) {
			t.Errorf("%s: %v", name, err)
		}
		// The role hides it, so it is not named as a person-only item.
		if _, err := resolve(dir, "seeds").Find(name, ""); err == nil || !strings.Contains(err.Error(), "is not available") {
			t.Errorf("%s for seeds: %v", name, err)
		}
	}
}

func TestTwoMarketplacesWithOneName(t *testing.T) {
	beech := testrepo.Isolate(t)
	market(t, "one", map[string][]string{"tools": nil})
	market(t, "two", map[string][]string{"tools": nil})
	dir := testrepo.Dir(t)
	rules := []config.Rule{{Name: "r", Global: true, Packages: []string{"tools@one", "tools@two"}}}
	configure(t, beech, rules, map[string]config.Role{"one": {Packages: []string{"tools@one"}}})

	view := resolve(dir, scope.DefaultRole)
	want := []string{"tools@one:tools-skill", "tools@two:tools-skill"}
	if got := offered(view); !slices.Equal(got, want) {
		t.Errorf("offered: %v", got)
	}
	for _, name := range []string{"tools:tools-skill", "tools-skill"} {
		_, err := view.Find(name, "")
		if err == nil || !strings.Contains(err.Error(), want[0]) || !strings.Contains(err.Error(), want[1]) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got, err := view.Find(want[1], ""); err != nil || got.Marketplace != "two" {
		t.Errorf("the full name: %+v %v", got, err)
	}
	// A hidden package does not change the name of the one that the caller sees.
	view = resolve(dir, "one")
	if got := offered(view); !slices.Equal(got, []string{"tools:tools-skill"}) {
		t.Errorf("one: %v", got)
	}
	for _, name := range []string{"tools:tools-skill", "tools-skill", "tools@one:tools-skill"} {
		if got, err := view.Find(name, ""); err != nil || got.Marketplace != "one" {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
}

func TestBrokenFiles(t *testing.T) {
	beech, dir := garden(t, nil)
	testrepo.Write(t, beech, map[string]string{"config.json": "{"})
	view := resolve(dir, scope.DefaultRole)
	if len(offered(view)) != 0 || len(view.Problems) != 1 || !strings.Contains(view.Problems[0], "no valid copy") {
		t.Errorf("without a copy: %v %v", offered(view), view.Problems)
	}
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"rules":[{"name":"g","global":true,"packages":["tools@garden"]}]}`})
	if view := resolve(dir, scope.DefaultRole); len(view.Problems) != 0 {
		t.Fatal(view.Problems)
	}
	testrepo.Write(t, beech, map[string]string{"state.json": "{"})
	view = resolve(dir, scope.DefaultRole)
	if len(view.Items) != 0 || len(view.Problems) != 1 || !strings.Contains(view.Problems[0], "state.json") {
		t.Errorf("state.json: %v", view.Problems)
	}
}
