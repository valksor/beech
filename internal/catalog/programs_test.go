package catalog

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

func TestPackageGates(t *testing.T) {
	beech, dir := garden(t, nil)
	other := testrepo.Dir(t)
	rules := []config.Rule{{Name: "garden", Directory: dir, Packages: []string{"seeds@garden"}}}
	roles := map[string]config.Role{
		"reader": {All: true},
		"writer": {Packages: []string{"seeds@garden"}, Write: true},
		"one":    {Items: []string{"tools@garden/command/frost"}, Write: true},
		"empty":  {Write: true},
	}
	configure(t, beech, rules, roles)
	// The answer for a name that is not available, with the name taken out.
	absent := func(view View) string {
		_, err := view.Package("absent")
		if err == nil {
			t.Fatal("an absent package")
		}
		return strings.ReplaceAll(err.Error(), "absent", "NAME")
	}
	check := func(where, role, name string, want bool) {
		t.Helper()
		view := resolve(where, role)
		found, err := view.Package(name)
		if want {
			if err != nil || filepath.Base(filepath.Dir(found.Root)) != strings.Split(name, "@")[0] {
				t.Errorf("%s %s: %v %+v", role, name, err, found)
			}
			return
		}
		if err == nil {
			t.Errorf("%s %s must be refused", role, name)
		} else if role != "reader" && role != "nobody" && strings.ReplaceAll(err.Error(), name, "NAME") != absent(view) {
			t.Errorf("%s %s: a refused package can be told from a missing one: %v", role, name, err)
		}
	}
	check(dir, scope.DefaultRole, "seeds", true) // no default entry has write
	check(dir, scope.DefaultRole, "tools@garden", true)
	check(dir, "writer", "seeds@garden", true)
	check(dir, "writer", "tools", false)   // hidden
	check(dir, "one", "tools", true)       // one item, also one for a person only
	check(dir, "one", "seeds", false)      // hidden
	check(dir, "empty", "seeds", false)    // no item
	check(dir, "reader", "seeds", false)   // no write
	check(dir, "nobody", "seeds", false)   // unknown role
	check(other, "writer", "seeds", false) // another directory

	for role, want := range map[string]string{"reader": "the role may not run programs", "nobody": "the role may not run programs"} {
		if _, err := resolve(dir, role).Package("seeds"); err == nil || err.Error() != want {
			t.Errorf("%s: %v", role, err)
		}
	}
	if view := Resolve(Caller{Dir: dir, Role: scope.DefaultRole, RoleErr: errors.New("two roles")}); view.Write {
		t.Error("a caller with a role error may not run programs")
	}

	// A package that is off is like a missing one.
	configure(t, beech, append(rules, config.Rule{Name: "off", Global: true, Off: []string{"tools@garden"}}), roles)
	check(dir, scope.DefaultRole, "tools", false)
	check(dir, scope.DefaultRole, "seeds", false) // its dependency is off

	roles[scope.DefaultRole] = config.Role{All: true}
	configure(t, beech, rules, roles)
	if _, err := resolve(dir, scope.DefaultRole).Package("seeds"); err == nil {
		t.Error("a default role without write may not run programs")
	}
}

// Dependencies of dependencies, from other marketplaces too, are on PATH, and their snapshots are in use.
func TestPackageRequires(t *testing.T) {
	beech := testrepo.Isolate(t)
	for _, files := range []map[string]string{
		{
			".claude-plugin/marketplace.json": `{"name":"one","plugins":[{"name":"a","source":"./a"},{"name":"c","source":"./c"}]}`,
			"a/.claude-plugin/plugin.json":    `{"name":"a","dependencies":["b@two"]}`,
			"a/skills/s/SKILL.md":             "A.\n",
			"c/skills/s/SKILL.md":             "C.\n",
		},
		{
			".claude-plugin/marketplace.json": `{"name":"two","plugins":[{"name":"b","source":"./b"},{"name":"a","source":"./a"}]}`,
			"b/.claude-plugin/plugin.json":    `{"name":"b","dependencies":["c@one"]}`,
			"b/x":                             "",
			"a/skills/s/SKILL.md":             "Other a.\n",
		},
	} {
		install(t, testrepo.New(t, files))
	}
	rules := []config.Rule{{Name: "r", Global: true, Packages: []string{"a@one"}}}
	configure(t, beech, rules, nil)
	view := resolve(testrepo.Dir(t), scope.DefaultRole)
	found, err := view.Package("a")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, root := range found.Requires {
		names = append(names, filepath.Base(filepath.Dir(filepath.Dir(root)))+"/"+filepath.Base(filepath.Dir(root)))
	}
	if !slices.Equal(names, []string{"two/b", "one/c"}) || len(found.Snapshots) != 2 {
		t.Errorf("%v %v", names, found.Snapshots)
	}

	// A hidden package of the same name does not make the short name fit two packages. An allowed one does.
	rules[0].Packages = append(rules[0].Packages, "a@two")
	configure(t, beech, rules, map[string]config.Role{"first": {Packages: []string{"a@one"}, Write: true}})
	dir := testrepo.Dir(t)
	if _, err := resolve(dir, "first").Package("a"); err != nil {
		t.Error(err)
	}
	view = resolve(dir, scope.DefaultRole)
	if _, err := view.Package("a"); err == nil || !strings.Contains(err.Error(), "a@one, a@two. Give the full name") {
		t.Errorf("two packages: %v", err)
	}
	for _, name := range []string{"a@one", "a@two"} {
		if _, err := view.Package(name); err != nil {
			t.Error(err)
		}
	}
}

// The check of a server also works for a package that is off, and a relative folder on PATH would be in the project.
func TestAMissingDependencyHasNoFolder(t *testing.T) {
	testrepo.Isolate(t)
	install(t, testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"m","plugins":[{"name":"a","source":"./a"},{"name":"b","source":"./b"}]}`,
		"a/.claude-plugin/plugin.json":    `{"name":"a","dependencies":["gone","b"]}`,
		"a/.mcp.json":                     `{"mcpServers":{"s":{"command":"x"}}}`,
		"b/x":                             "",
	}))
	view := resolve(testrepo.Dir(t), scope.DefaultRole)
	if len(view.Servers) != 1 {
		t.Fatalf("%+v", view.Servers)
	}
	found := view.ServerPackage(view.Servers[0])
	if len(found.Requires) != 1 || !filepath.IsAbs(found.Requires[0]) || len(found.Snapshots) != 1 {
		t.Errorf("%q %q", found.Requires, found.Snapshots)
	}
}

func TestRunLine(t *testing.T) {
	beech := testrepo.Isolate(t)
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"m","plugins":[{"name":"a","source":"./a"},{"name":"b","source":"./b"}]}`,
		"a/skills/s/SKILL.md":             "A.\n",
		"a/scripts/x.sh":                  "#!/bin/sh\n",
		"b/skills/s/SKILL.md":             "B.\n",
		"b/scripts/x.sh":                  "#!/bin/sh\n",
	})
	testrepo.Git(t, repo, "", "add", "--all")
	testrepo.Git(t, repo, "", "update-index", "--chmod=+x", "a/scripts/x.sh")
	testrepo.Git(t, repo, "", "commit", "--quiet", "--message", "executable")
	install(t, repo)
	dir := testrepo.Dir(t)
	configure(t, beech, []config.Rule{{Name: "r", Global: true, Packages: []string{"a@m", "b@m"}}},
		map[string]config.Role{"reader": {All: true}, "writer": {All: true, Write: true}})
	for _, test := range []struct {
		role, item string
		want       bool
	}{
		{"writer", "a:s", true},
		{"writer", "b:s", false}, // no executable file
		{"reader", "a:s", false}, // no write
	} {
		view := resolve(dir, test.role)
		item, err := view.Find(test.item, "")
		if err != nil {
			t.Fatal(err)
		}
		text, err := view.Text(item, "")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(text, RunHeader) != test.want {
			t.Errorf("%s %s: %s", test.role, test.item, text)
		}
	}
}

// The line about programs names the tool only when the caller has it, and the home folder only when it was set.
func TestRunLineNamesToolAndHome(t *testing.T) {
	for name, home := range map[string]string{"set": "my beech", "not set": ""} {
		t.Run(name, func(t *testing.T) {
			testrepo.Isolate(t)
			beech := filepath.Join(os.Getenv("HOME"), ".beech")
			t.Setenv(store.HomeEnv, "")
			if err := os.Unsetenv(store.HomeEnv); err != nil {
				t.Fatal(err)
			}
			if home != "" {
				beech = filepath.Join(os.Getenv("HOME"), home)
				t.Setenv(store.HomeEnv, beech)
			}
			install(t, testrepo.Example(t))
			dir := testrepo.Dir(t)
			configure(t, beech, []config.Rule{{Name: "r", Global: true, Packages: []string{"seeds@garden"}}},
				map[string]config.Role{"reader": {All: true}})

			text := func(role string, tool bool) string {
				t.Helper()
				view := Resolve(Caller{Dir: dir, Role: role, RunTool: tool})
				item, err := view.Find("seeds:harvest", "")
				if err != nil {
					t.Fatal(err)
				}
				text, err := view.Text(item, "")
				if err != nil {
					t.Fatal(err)
				}
				return text
			}
			for _, tool := range []bool{true, false} {
				got := text(scope.DefaultRole, tool)
				_, line, found := strings.Cut(got, RunHeader)
				line, _, _ = strings.Cut(line, "\n")
				if !found || !strings.HasSuffix(line, "-- <command>") {
					t.Fatalf("tool %v: %s", tool, got)
				}
				if strings.Contains(got, "use the Beech tool run. "+RunHeader) != tool {
					t.Errorf("tool %v: %s", tool, got)
				}
				prefix := "BEECH_HOME='" + beech + "' "
				if strings.HasPrefix(line, prefix) != (home != "") || strings.Contains(line, "BEECH_HOME") != (home != "") {
					t.Errorf("home %q: %s", home, line)
				}
			}
			if got := text("reader", true); strings.Contains(got, "Beech tool run") || strings.Contains(got, RunHeader) {
				t.Errorf("without write: %s", got)
			}
		})
	}
}
