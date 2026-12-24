package main

import (
	"context"
	"encoding/json/v2"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/launch"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/testrepo"
)

func TestOnlyProgramsOfTheNamedPackageGetRuleValues(t *testing.T) {
	beech, repo, dir := shed(t)
	beds, pots := packageOf(t, dir, "beds"), packageOf(t, dir, "pots")
	testrepo.Write(t, dir, map[string]string{"scripts/show.sh": seedScript("project ")})
	configure(t, beech, func(c *config.Config) {
		c.Rules = []config.Rule{
			{Name: "all", Global: true, Packages: []string{"pots@shed"}},
			{Name: "r", Global: true, Packages: []string{"beds@shed"}, Env: map[string]string{"SEED_KEY": "of-the-rule"}},
		}
	})
	view := catalog.Resolve(catalog.Caller{Dir: dir, Role: scope.DefaultRole})

	got := func(pkg, client, want string, words ...string) {
		t.Helper()
		run := command(t, append([]string{"run", pkg, "--"}, words...)...)
		run.Dir = dir
		if client != "" {
			run.Env = append(run.Env, "SEED_KEY="+client)
		}
		output, err := run.CombinedOutput()
		if err != nil || string(output) != want+"\n" {
			t.Errorf("%s %q: %v %q, want %q", pkg, words, err, output, want)
		}
	}
	show := filepath.Join(beds.Root, "scripts", "show.sh")
	got("beds", "", "of-the-rule", "seedkey")
	got("beds", "of-the-client", "of-the-rule", "sh", show)
	got("beds", "", "of-the-rule", "kitkey") // a program of a dependency, started through the package
	got("kit", "", "none", "kitkey")         // a dependency that no rule names
	got("pots", "", "none", "sh", filepath.Join(pots.Root, "scripts", "show.sh"))
	got("beds", "", "project none", "sh", "scripts/show.sh")

	// A rule value replaces the one of the client, only for a program of the package.
	configure(t, beech, func(c *config.Config) { c.Rules[1].Env["TERM"] = "rule-term" })
	for program, want := range map[string]string{"seedkey": "TERM=rule-term", "env": "TERM=client-term"} {
		prepared, err := launch.Prepare(context.Background(),
			catalog.Resolve(catalog.Caller{Dir: dir, Role: scope.DefaultRole}), "beds", []string{program},
			[]string{"TERM=client-term", "PATH=/usr/bin:/bin"})
		if err != nil || !slices.Contains(prepared.Env, want) {
			t.Errorf("%s: %v, no %s", program, err, want)
		}
	}

	result, err := launch.Run(context.Background(), context.Background(), view, []string{"PATH=/usr/bin:/bin"},
		launch.Call{Package: "beds", Command: []string{"seedkey"}, Timeout: 20 * time.Second})
	if err != nil || result.Stdout != "of-the-rule\n" {
		t.Errorf("the run tool: %v %+v", err, result)
	}

	keep(t, secrets.Binding{Source: repo, Package: "beds", Variable: "SEED_KEY"}, stored)
	got("beds", "of-the-client", stored, "seedkey")

	// A rule that names one item of a package reaches its programs too.
	configure(t, beech, func(c *config.Config) {
		c.Rules = append(c.Rules, config.Rule{
			Name: "item", Global: true, Items: []string{"pots@shed/skill/s"}, Env: map[string]string{"SEED_KEY": "of-an-item"},
		})
	})
	got("pots", "", "of-an-item", "sh", filepath.Join(pots.Root, "scripts", "show.sh"))
}

func TestTheDeeperRuleWins(t *testing.T) {
	beech, _, dir := shed(t)
	inner := filepath.Join(dir, "a", "b")
	testrepo.Write(t, inner, map[string]string{"x": ""})
	rule := func(name, directory, value string) config.Rule {
		return config.Rule{
			Name: name, Directory: directory, Global: directory == "", Packages: []string{"beds@shed"},
			Env: map[string]string{"SEED_KEY": value},
		}
	}
	// The order in the file is against the depth.
	configure(t, beech, func(c *config.Config) {
		c.Rules = []config.Rule{
			rule("deep", inner, "deep"), rule("first", dir, "first"), rule("later", dir, "later"),
			rule("global", "", "global"), rule("last-global", "", "last-global"),
		}
	})
	for at, want := range map[string]string{
		inner: "deep", filepath.Join(dir, "a"): "later", dir: "later", testrepo.Dir(t): "last-global",
	} {
		stdout, stderr, err := beechIn(t, at, "run", "beds", "--", "seedkey")
		if err != nil || stdout != want+"\n" {
			t.Errorf("in %s: %v %q %q, want %q", at, err, stdout, stderr, want)
		}
	}

	var view shown
	output, err := plain(t, "", "show", "--json", inner)
	if err != nil || json.Unmarshal([]byte(output), &view) != nil {
		t.Fatalf("%v: %s", err, output)
	}
	want := shownValue{Name: "SEED_KEY", Value: "deep", Rule: "deep", Package: "beds@shed"}
	if len(view.Values) == 0 || view.Values[0] != want {
		t.Errorf("%+v", view.Values)
	}
}

func TestRuleValuesFillADeclaration(t *testing.T) {
	beech, _ := bare(t)
	folder := testrepo.Dir(t)
	declared := standIn(t, folder, "garden", "")
	declared = strings.Replace(declared, `"`+folder+`","garden"]`,
		`"`+folder+`","garden","${ZONE:-6}","${KEPT}","${RULED}"]`, 1)
	declared = strings.Replace(declared, `"GORACE":`, `"DECLARED":"of-the-declaration","GORACE":`, 1)
	yes(t, "server", "add", "garden", "--json", declared)
	t.Setenv("TERM", "of-the-client")
	rule := config.Rule{Name: "r", Global: true, Items: []string{"server/garden"}}
	set := func(env map[string]string) {
		t.Helper()
		rule.Env = env
		configure(t, beech, func(c *config.Config) { c.Rules = []config.Rule{rule} })
	}
	start := func() facts {
		t.Helper()
		if output, err := plain(t, "", "server", "check", "garden"); err != nil {
			t.Fatalf("%v: %s", err, output)
		}
		return factsOf(t, folder, "garden")
	}

	set(map[string]string{"KEPT": "of-the-rule", "RULED": "of-the-rule"})
	seen := start()
	if want := []string{"6", "of-the-rule", "of-the-rule"}; !slices.Equal(seen.Args, want) || seen.Env["TERM"] != "of-the-client" {
		t.Errorf("%q, TERM=%q", seen.Args, seen.Env["TERM"])
	}

	keep(t, secrets.Binding{Server: "garden", Variable: "KEPT"}, stored)
	set(map[string]string{
		"ZONE": "7", "KEPT": "of-the-rule", "RULED": "of-the-rule", "DECLARED": "of-the-rule",
		"TERM": "of-the-rule", "NEW": "of-the-rule",
	})
	seen = start()
	if want := []string{"7", stored, "of-the-rule"}; !slices.Equal(seen.Args, want) {
		t.Errorf("%q", seen.Args)
	}
	for name, want := range map[string]string{
		"DECLARED": "of-the-declaration", "KEPT": stored, "TERM": "of-the-rule", "NEW": "of-the-rule", "ZONE": "7",
	} {
		if seen.Env[name] != want {
			t.Errorf("%s=%q, want %q", name, seen.Env[name], want)
		}
	}
}

func TestRuleValuesOfAServerAreNotMissing(t *testing.T) {
	beech, _, _ := orchard(t)
	missing := func(want ...string) {
		t.Helper()
		if got := missingNames(listedSecrets(t)); !slices.Equal(got, want) {
			t.Errorf("%q, want %q", got, want)
		}
	}
	missing("weather:WEATHER_TOKEN")
	if _, err := plain(t, "", "server", "check", "weather"); err == nil {
		t.Error("checked without the token")
	}
	configure(t, beech, func(c *config.Config) {
		c.Rules = append(c.Rules, config.Rule{
			Name: "token", Global: true, Items: []string{"beds@shed/server/almanac"},
			Env: map[string]string{"WEATHER_TOKEN": "of-another-server"},
		})
	})
	missing("weather:WEATHER_TOKEN")
	configure(t, beech, func(c *config.Config) {
		c.Rules[1].Items = []string{"beds@shed/server/weather"}
		c.Rules[1].Env["WEATHER_TOKEN"] = "plain-zone"
	})
	missing()
	output, err := plain(t, "", "server", "check", "weather")
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	list := listOfServers(t)
	i := slices.IndexFunc(list.Servers, func(s listedServer) bool { return s.Name == "weather" })
	if i < 0 || len(list.Servers[i].Missing) != 0 || list.Servers[i].Tools != 3 {
		t.Errorf("%+v", list)
	}
}

func TestRuleValuesReachAHeadersHelperAndAnOrigin(t *testing.T) {
	beech, dir := bare(t)
	site := newGardenSite(t)
	yes(t, "server", "add", "shed", "--json", `{"url":"${SITE}/mcp",`+
		`"headersHelper":"test \"$GREETING\" = hello-from-the-rule && printf '{\"Authorization\":\"from-the-helper\"}'"}`)
	configure(t, beech, func(c *config.Config) {
		c.Rules = []config.Rule{{
			Name: "r", Global: true, Items: []string{"server/shed"},
			Env: map[string]string{"SITE": site.url, "GREETING": "hello-from-the-rule"},
		}}
	})
	a := connectAgent(t, dir)
	// The helper fails without the value of the rule, and what it prints is not shown.
	a.gets("load", "name", "shed__report", "Knows [redacted]")
}

func TestRuleValueCommands(t *testing.T) {
	beech, _ := bare(t)
	addStandIn(t, beech, "garden")
	set := []string{"rule", "set", "r", "--global", "--item", "server/garden"}
	for _, env := range [][]string{
		{"PATH=x"}, {"LD_PRELOAD=x"}, {"CLAUDE_PLUGIN_ROOT=x"}, {"HOME=x"}, {"=x"}, {"ZONE"}, {"A=1", "A=2"},
	} {
		args := slices.Clone(set)
		for _, pair := range env {
			args = append(args, "--env", pair)
		}
		before := testrepo.Read(t, filepath.Join(beech, "config.json"))
		output, err := startTalk(t, args...).end()
		if err == nil || strings.Contains(output, "Type yes") {
			t.Errorf("%q: %v: %s", env, err, output)
		}
		if testrepo.Read(t, filepath.Join(beech, "config.json")) != before {
			t.Errorf("%q changed config.json", env)
		}
	}
	output := yes(t, append(set, "--env", "ZONE=7", "--env", "AREA=a=b c")...)
	contains(t, output, "ZONE", "AREA")
	if got := settings(t, beech).Rules[0].Env; !maps.Equal(got, map[string]string{"ZONE": "7", "AREA": "a=b c"}) {
		t.Errorf("%v", got)
	}

	listed, err := plain(t, "", "rule", "list")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, listed, "  env: AREA=a=b c, ZONE=7")
	asJSON, err := plain(t, "", "rule", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, asJSON, `"ZONE": "7"`)

	dir := testrepo.Dir(t)
	text, err := plain(t, "", "show", dir)
	if err != nil {
		t.Fatal(err)
	}
	contains(t, text, "values from rules:", "  AREA=a=b c for the server garden, from the rule r",
		"  ZONE=7 for the server garden, from the rule r")
	var view shown
	got, err := plain(t, "", "show", "--json", dir)
	if err != nil || json.Unmarshal([]byte(got), &view) != nil {
		t.Fatalf("%v: %s", err, got)
	}
	want := []shownValue{
		{Name: "AREA", Value: "a=b c", Rule: "r", Server: "garden"}, {Name: "ZONE", Value: "7", Rule: "r", Server: "garden"},
	}
	if !slices.Equal(view.Values, want) || len(view.Servers) != 1 || view.Servers[0].Package != "" {
		t.Errorf("%+v %+v", view.Values, view.Servers)
	}

	help, _ := plain(t, "", "help")
	contains(t, help, "a secret does not belong in --env", "beech secret set")

	// A rule without --env has none.
	yes(t, set...)
	if got := settings(t, beech).Rules[0].Env; len(got) != 0 {
		t.Errorf("%v", got)
	}
}
