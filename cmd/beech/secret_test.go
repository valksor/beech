package main

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/launch"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/testrepo"
)

const (
	weatherOrigin = "https://weather.example.invalid"
	// stored is a value that no output may show.
	stored = "compost-heap-value"
)

func seedScript(prefix string) string { return "printf '%s\\n' \"" + prefix + "${SEED_KEY-none}\"\n" }

// shedRepo is a marketplace "shed": beds with servers, its dependency kit, and pots, which needs neither.
func shedRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	testrepo.Write(t, dir, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"shed","plugins":[{"name":"beds","source":"./beds"},` +
			`{"name":"kit","source":"./kit"},{"name":"pots","source":"./pots"}]}`,
		"beds/.claude-plugin/plugin.json": `{"name":"beds","dependencies":["kit"]}`,
		"beds/.mcp.json": `{"mcpServers":{
			"weather":{"type":"http","url":"` + weatherOrigin + `/mcp","headers":{"Authorization":"Bearer ${WEATHER_TOKEN}"}},
			"almanac":{"command":"almanac","args":["--zone","${ALMANAC_ZONE:-6}"]},
			"cellar":{"command":"cellar","args":["${HOME}"]}}}`,
		"beds/skills/s/SKILL.md": "Beds.\n",
		"beds/bin/seedkey":       "#!/bin/sh\n" + seedScript(""),
		"beds/scripts/show.sh":   seedScript(""),
		"kit/skills/s/SKILL.md":  "Kit.\n",
		"kit/bin/kitkey":         "#!/bin/sh\n" + seedScript(""),
		"pots/skills/s/SKILL.md": "Pots.\n",
		"pots/scripts/show.sh":   seedScript(""),
	})
	for _, program := range []string{"beds/bin/seedkey", "kit/bin/kitkey"} {
		if err := os.Chmod(filepath.Join(dir, program), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	testrepo.Commit(t, dir)
	return dir
}

// shedConfig turns on beds and pots everywhere. The plain store keeps the tests away from the keychain.
const shedConfig = `{"version":1,"secret_store":"file","rules":[` +
	`{"name":"r","global":true,"packages":["beds@shed","pots@shed"]}]}`

// shed installs the marketplace and returns a project directory.
func shed(t *testing.T) (beech, repo, dir string) {
	t.Helper()
	beech = testrepo.Isolate(t)
	noRole(t)
	repo = shedRepo(t)
	install(t, repo)
	testrepo.Write(t, beech, map[string]string{"config.json": shedConfig})
	return beech, repo, testrepo.Dir(t)
}

func keep(t *testing.T, binding secrets.Binding, value string) {
	t.Helper()
	if err := secrets.Open(opened(t), "file").Set(context.Background(), binding, value, ""); err != nil {
		t.Fatal(err)
	}
}

func kept(t *testing.T) []secrets.Entry {
	t.Helper()
	entries, err := secrets.Open(opened(t), "file").Entries()
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

// holdings are the values as "<package>:<server>:<variable>=<value>".
func holdings(t *testing.T) []string {
	t.Helper()
	var result []string
	for _, entry := range kept(t) {
		result = append(result, entry.Package+":"+entry.Server+":"+entry.Variable+"="+*entry.Value)
	}
	slices.Sort(result)
	return result
}

func packageOf(t *testing.T, dir, name string) catalog.Package {
	t.Helper()
	found, err := catalog.Resolve(catalog.Caller{Dir: dir, Role: scope.DefaultRole}).Package(name)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestOnlyProgramsOfThePackageGetItsValues(t *testing.T) {
	_, repo, dir := shed(t)
	keep(t, secrets.Binding{Source: repo, Package: "beds", Variable: "SEED_KEY"}, stored)
	// The value of a server is not for scripts.
	keep(t, secrets.Binding{Source: repo, Package: "pots", Server: "s", Variable: "SEED_KEY"}, "of-a-server")
	beds, pots := packageOf(t, dir, "beds"), packageOf(t, dir, "pots")
	testrepo.Write(t, dir, map[string]string{
		"scripts/show.sh": seedScript("project "),
		"own.sh":          "#!/bin/sh\n" + seedScript("own "),
		"tools/sh":        "#!/bin/sh\necho planted\n",
	})
	for _, name := range []string{"own.sh", "tools/sh"} {
		if err := os.Chmod(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(beds.Root, "scripts", "show.sh"), filepath.Join(dir, "link.sh")); err != nil {
		t.Fatal(err)
	}
	view := catalog.Resolve(catalog.Caller{Dir: dir, Role: scope.DefaultRole})

	const awk = `BEGIN { print ("SEED_KEY" in ENVIRON) ? ENVIRON["SEED_KEY"] : "none" }`
	for _, test := range []struct {
		pkg     string
		command []string
		want    string
		tool    bool // the run tool starts it too
	}{
		{"beds", []string{"seedkey"}, stored, true},
		{"beds", []string{filepath.Join(beds.Root, "bin", "seedkey")}, stored, true},
		{"beds", []string{"sh", filepath.Join(beds.Root, "scripts", "show.sh")}, stored, true},
		{"beds", []string{"sh", "link.sh"}, stored, false},
		// A program of a dependency, started through the package, gets the values of the package.
		{"beds", []string{"kitkey"}, stored, true},
		{"beds", []string{"awk", awk}, "none", false},
		{"beds", []string{"sh", "-c", `echo "${SEED_KEY-none}"`}, "none", false},
		{"beds", []string{"sh", "scripts/show.sh"}, "project none", false},
		{"beds", []string{"./scripts/../own.sh"}, "own none", false},
		{"beds", []string{"sh", filepath.Join(pots.Root, "scripts", "show.sh")}, "none", false},
		{"pots", []string{"sh", filepath.Join(pots.Root, "scripts", "show.sh")}, "none", true},
		{"kit", []string{"kitkey"}, "none", true},
	} {
		stdout, stderr, err := beechIn(t, dir, append([]string{"run", test.pkg, "--"}, test.command...)...)
		if err != nil || stdout != test.want+"\n" || stderr != "" {
			t.Errorf("%s %q: %v %q %q, want %q", test.pkg, test.command, err, stdout, stderr, test.want)
		}
		if !test.tool {
			continue
		}
		got, err := launch.Run(context.Background(), context.Background(), view, os.Environ(),
			launch.Call{Package: test.pkg, Command: test.command, Timeout: 20 * time.Second})
		if err != nil || got.Stdout != test.want+"\n" {
			t.Errorf("the run tool, %s %q: %v %+v, want %q", test.pkg, test.command, err, got, test.want)
		}
	}
	// "env" shows the whole environment, which has no stored value.
	stdout, stderr, err := beechIn(t, dir, "run", "beds", "--", "env")
	if err != nil || strings.Contains(stdout, "SEED_KEY") || strings.Contains(stdout, stored) {
		t.Errorf("env: %v %q", err, stderr)
	}

	// An "sh" of the project gets no value. Without stored values, the PATH of the client stays.
	for pkg, test := range map[string]struct{ root, want string }{
		"beds": {beds.Root, stored}, "pots": {pots.Root, "planted"},
	} {
		run := command(t, "run", pkg, "--", "sh", filepath.Join(test.root, "scripts", "show.sh"))
		run.Dir = dir
		run.Env = append(run.Env, "PATH="+filepath.Join(dir, "tools")+":/usr/bin:/bin")
		output, err := run.CombinedOutput()
		if err != nil || string(output) != test.want+"\n" {
			t.Errorf("%s with an sh of the project: %v %q", pkg, err, output)
		}
	}
}

func TestAStoredValueReplacesOneOfTheClient(t *testing.T) {
	_, repo, dir := shed(t)
	keep(t, secrets.Binding{Source: repo, Package: "beds", Variable: "SEED_KEY"}, stored)
	keep(t, secrets.Binding{Source: repo, Package: "beds", Variable: "TERM"}, "stored-term")
	testrepo.Write(t, dir, map[string]string{"x": ""})
	root := packageOf(t, dir, "beds").Root
	got, err := launch.Run(context.Background(), context.Background(),
		catalog.Resolve(catalog.Caller{Dir: dir, Role: scope.DefaultRole}),
		[]string{"TERM=client-term", "SEED_KEY=client", "PATH=/usr/bin:/bin"},
		launch.Call{Package: "beds", Command: []string{filepath.Join(root, "bin", "seedkey")}, Timeout: 20 * time.Second})
	if err != nil || got.Stdout != stored+"\n" {
		t.Errorf("%v %+v", err, got)
	}
	command, err := launch.Prepare(context.Background(),
		catalog.Resolve(catalog.Caller{Dir: dir, Role: scope.DefaultRole}), "beds", []string{"seedkey"},
		[]string{"TERM=client-term", "PATH=/usr/bin:/bin"})
	if err != nil || slices.Contains(command.Env, "TERM=client-term") || !slices.Contains(command.Env, "TERM=stored-term") {
		t.Errorf("%v", err)
	}
}

// The marketplace of the same name from another address is another package.
func TestAnotherSourceGetsNoValue(t *testing.T) {
	_, repo, dir := shed(t)
	keep(t, secrets.Binding{Source: repo, Package: "beds", Variable: "SEED_KEY"}, stored)
	run := func(want string) {
		t.Helper()
		stdout, stderr, err := beechIn(t, dir, "run", "beds", "--", "seedkey")
		if err != nil || stdout != want+"\n" {
			t.Errorf("%v %q %q, want %q", err, stdout, stderr, want)
		}
	}
	run(stored)
	home := opened(t)
	// Not "beech source remove", which also removes the value.
	if err := home.RemoveSource(context.Background(), "shed", sourceOf(t, "shed")); err != nil {
		t.Fatal(err)
	}
	install(t, shedRepo(t))
	run("none")
}

func TestAStoreThatCannotBeRead(t *testing.T) {
	beech, repo, dir := shed(t)
	sealed := `{"version":1,"values":[{"source":"` + repo + `","package":"beds","variable":"SEED_KEY",` +
		`"set":"2026-01-02T03:04:05Z","sealed":"c2VhbGVk"}]}`
	root := packageOf(t, dir, "beds").Root
	pots := packageOf(t, dir, "pots").Root
	for name, test := range map[string]struct {
		content, reason string
		others          bool // a package without values still runs
	}{
		"encrypted values in the plain store": {sealed, "holds encrypted values", true},
		"a broken file":                       {`{"version":1,"values":"` + stored + `"`, "not a valid file", false},
	} {
		testrepo.Write(t, beech, map[string]string{"credentials.json": test.content})
		stdout, stderr, err := beechIn(t, dir, "run", "beds", "--", "seedkey")
		if err == nil || stdout != "" || !strings.Contains(stderr, "the stored values of beds cannot be read") ||
			!strings.Contains(stderr, test.reason) || strings.Contains(stderr, stored) {
			t.Errorf("%s: %v %q %q", name, err, stdout, stderr)
		}
		view := catalog.Resolve(catalog.Caller{Dir: dir, Role: scope.DefaultRole})
		got, err := launch.Run(context.Background(), context.Background(), view, os.Environ(),
			launch.Call{Package: "beds", Command: []string{"sh", filepath.Join(root, "scripts", "show.sh")}, Timeout: time.Minute})
		if err == nil || got != nil || !strings.Contains(err.Error(), test.reason) || strings.Contains(err.Error(), stored) {
			t.Errorf("%s, the run tool: %v %+v", name, err, got)
		}
		// A command that is not from the package does not need the store.
		stdout, stderr, err = beechIn(t, dir, "run", "beds", "--", "echo", "ran")
		if err != nil || stdout != "ran\n" {
			t.Errorf("%s: %v %q %q", name, err, stdout, stderr)
		}
		stdout, stderr, err = beechIn(t, dir, "run", "pots", "--", "sh", filepath.Join(pots, "scripts", "show.sh"))
		if (err == nil) != test.others || (test.others && stdout != "none\n") {
			t.Errorf("%s, a package without values: %v %q %q", name, err, stdout, stderr)
		}

		p := startMCP(t, dir)
		p.send("tools/call", map[string]any{"name": "search", "arguments": map[string]any{}})
		answer, err := p.lines.ReadString('\n')
		if err != nil || !strings.Contains(answer, "beds:s") || strings.Contains(answer, `"isError":true`) {
			t.Errorf("%s, search: %v %s", name, err, answer)
		}
		if err := p.input.Close(); err != nil {
			t.Fatal(err)
		}
		if err := p.wait(); err != nil {
			t.Error(err)
		}
	}
}

// typed runs "secret set" and types the text at the hidden question.
func typed(t *testing.T, text string, args ...string) (string, error) {
	t.Helper()
	c := startTalk(t, append([]string{"secret", "set"}, args...)...)
	if c.await("(the input is hidden): ") {
		c.send(text)
	}
	return c.end()
}

func TestSecretSet(t *testing.T) {
	beech, repo, _ := shed(t)
	file := filepath.Join(beech, "credentials.json")
	ownerOnly := func() {
		t.Helper()
		if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("%v %v", info, err)
		}
	}

	const spaced = "  " + stored + " ā  "
	output, err := typed(t, spaced+"\r", "beds:weather", "WEATHER_TOKEN", "--expires", "2999-01-02")
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "source: "+repo, "package: beds@shed", "server: weather, at "+weatherOrigin,
		"Stored the value of WEATHER_TOKEN.")
	lacks(t, output, stored, "note:")
	ownerOnly()
	entries := kept(t)
	want := secrets.Binding{
		Source: repo, Package: "beds", Server: "weather", Origin: weatherOrigin, Variable: "WEATHER_TOKEN",
	}
	if len(entries) != 1 || entries[0].Binding != want || *entries[0].Value != spaced || entries[0].Expires != "2999-01-02" {
		t.Fatalf("%+v", entries)
	}

	// Longer than a line of the normal terminal mode can be.
	long := strings.Repeat("0123456789", 500)
	for _, test := range []struct{ typed, want string }{
		{long + "\r", long},
		{"abX\x7f\r", "ab"},
		{"zz\x15ok\n", "ok"},
	} {
		if output, err = typed(t, test.typed, "beds:weather", "WEATHER_TOKEN"); err != nil {
			t.Fatalf("%v: %s", err, output)
		}
		if got := *kept(t)[0].Value; got != test.want {
			t.Errorf("%d bytes typed: %d stored", len(test.typed), len(got))
		}
		lacks(t, output, test.want[:2]+"\r")
	}

	before := testrepo.Read(t, file)
	for name, test := range map[string]struct{ typed, reason string }{
		"two lines":    {"qqq\rzzz\r", "more than one line"},
		"an arrow key": {"qqq\x1b[A\r", "a control character"},
		"Ctrl-C":       {"qqq\x03", "not approved"},
		"end of input": {endOfInput, "not approved"},
	} {
		output, err := typed(t, test.typed, "beds:weather", "WEATHER_TOKEN")
		if err == nil || !strings.Contains(output, test.reason) || testrepo.Read(t, file) != before {
			t.Errorf("%s: %v: %s", name, err, output)
		}
		lacks(t, output, "qqq", "zzz")
	}

	// An empty line asks.
	for _, answer := range []string{"no\r", "yes\r"} {
		c := startTalk(t, "secret", "set", "beds", "--scripts", "SEED_KEY")
		if !c.await("(the input is hidden): ") {
			t.Fatal(c.end())
		}
		c.send("\r")
		if !c.await("Type yes to store an empty value: ") {
			t.Fatal(c.end())
		}
		c.send(answer)
		output, err = c.end()
		contains(t, output, `each program of this package that "beech run" starts`)
		if (err == nil) != (answer == "yes\r") || len(kept(t)) != 1+map[bool]int{true: 1}[err == nil] {
			t.Errorf("%q: %v %s", answer, err, output)
		}
	}
	ownerOnly()

	// A stdio server can read a variable that it does not declare.
	output, err = typed(t, "x\r", "beds@shed:almanac", "OTHER")
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "server: almanac, started as: almanac --zone '${ALMANAC_ZONE:-6}'",
		"note: the definition does not name OTHER")
	output, err = typed(t, "8\r", "beds:almanac", "ALMANAC_ZONE")
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	lacks(t, output, "note:")
	want2 := []string{"beds::SEED_KEY=", "beds:almanac:ALMANAC_ZONE=8", "beds:almanac:OTHER=x",
		"beds:weather:WEATHER_TOKEN=ok"}
	if got := holdings(t); !slices.Equal(got, want2) {
		t.Errorf("%q", got)
	}

	before = testrepo.Read(t, file)
	for reason, args := range map[string][]string{
		`no value can be stored for "PATH"`:         {"beds", "--scripts", "PATH"},
		`no value can be stored for "HOME"`:         {"beds:cellar", "HOME"},
		`no value can be stored for "LD_PRELOAD"`:   {"beds:almanac", "LD_PRELOAD"},
		`no value can be stored for "BEECH_ROLE"`:   {"beds", "--scripts", "BEECH_ROLE"},
		"does not name \"OTHER\". It names WEATHER": {"beds:weather", "OTHER"},
		`"A-B" is not a variable name`:              {"beds:almanac", "A-B"},
		`"1A" is not a variable name`:               {"beds", "--scripts", "1A"},
		`has no MCP server "absent"`:                {"beds:absent", "A"},
		`no package "absent" is installed`:          {"absent", "--scripts", "A"},
		`is not <package>:<server>`:                 {"beds", "A"},
		`--expires "tomorrow" is not a date`:        {"beds", "--scripts", "A", "--expires", "tomorrow"},
		`--expires "" is not a date`:                {"beds", "--scripts", "A", "--expires="},
		`secret set needs 2 argument(s), not 1`:     {"beds"},
	} {
		output, err := typed(t, "v\r", args...)
		if err == nil || !strings.Contains(output, reason) || strings.Contains(output, "input is hidden") {
			t.Errorf("%q: %v: %s", args, err, output)
		}
	}
	for _, args := range [][]string{
		{"secret", "set", "beds", "--scripts", "A"}, {"secret", "remove", "beds", "--scripts", "SEED_KEY"},
	} {
		output, err := plain(t, "v\nyes\n", args...)
		if err == nil || !strings.Contains(output, "needs an interactive terminal") {
			t.Errorf("%q: %v: %s", args, err, output)
		}
	}
	if testrepo.Read(t, file) != before {
		t.Error("a refused command changed the file")
	}
}

func TestSecretSetAtTheSameTime(t *testing.T) {
	shed(t)
	first := startTalk(t, "secret", "set", "beds", "--scripts", "FIRST")
	second := startTalk(t, "secret", "set", "beds", "--scripts", "SECOND")
	for _, c := range []*talk{first, second} {
		if !c.await("(the input is hidden): ") {
			t.Fatal(c.end())
		}
	}
	first.send("1\r")
	second.send("2\r")
	for _, c := range []*talk{first, second} {
		if output, err := c.end(); err != nil {
			t.Fatalf("%v: %s", err, output)
		}
	}
	if got := holdings(t); !slices.Equal(got, []string{"beds::FIRST=1", "beds::SECOND=2"}) {
		t.Errorf("%q", got)
	}
}

func listedSecrets(t *testing.T) secretList {
	t.Helper()
	output, err := plain(t, "", "secret", "list", "--json")
	var list secretList
	if err != nil || json.Unmarshal([]byte(output), &list) != nil {
		t.Fatalf("%v: %s", err, output)
	}
	lacks(t, output, stored)
	return list
}

func missingNames(list secretList) []string {
	var result []string
	for _, value := range list.Missing {
		result = append(result, value.Server+":"+value.Variable)
	}
	return result
}

func TestMissingValuesAndTheList(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	repo := shedRepo(t)
	testrepo.Write(t, beech, map[string]string{"config.json": shedConfig})

	const command = "beech secret set 'beds@shed:weather' WEATHER_TOKEN"
	output := yes(t, "source", "add", repo)
	contains(t, output, "missing:", "WEATHER_TOKEN for beds@shed, server weather: "+command,
		"HOME for beds@shed, server cellar: Beech does not fill this name, and no value can be stored for it")
	lacks(t, output, "ALMANAC_ZONE for")

	list := listedSecrets(t)
	if list.Store != "file" || len(list.Values) != 0 || len(list.Problems) != 0 ||
		!slices.Equal(missingNames(list), []string{"cellar:HOME", "weather:WEATHER_TOKEN"}) ||
		list.Missing[0].Command != "" || list.Missing[1].Command != command {
		t.Errorf("%+v", list)
	}

	keep(t, secrets.Binding{
		Source: repo, Package: "beds", Server: "weather", Origin: weatherOrigin, Variable: "WEATHER_TOKEN",
	}, stored)
	if err := secrets.Open(opened(t), "file").Set(context.Background(),
		secrets.Binding{Source: repo, Package: "beds", Variable: "SEED_KEY"}, stored, "2000-01-02"); err != nil {
		t.Fatal(err)
	}
	list = listedSecrets(t)
	if len(list.Values) != 2 || !list.Values[0].Used || list.Values[0].Expired || !list.Values[1].Expired ||
		!list.Values[1].Used || !slices.Equal(list.Values[0].Marketplaces, []string{"shed"}) ||
		!slices.Equal(missingNames(list), []string{"cellar:HOME"}) {
		t.Errorf("%+v", list)
	}
	output, err := plain(t, "", "secret", "list")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, output, "store: the values are plain in credentials.json",
		"WEATHER_TOKEN for beds, server weather at "+weatherOrigin+", source "+repo+": set ",
		"SEED_KEY for beds, scripts, source "+repo, "expires 2000-01-02 (expired)")
	lacks(t, output, stored, "not used")

	// A new origin has no value, and the one of the old origin stays.
	name := filepath.Join(repo, "beds", ".mcp.json")
	testrepo.Write(t, repo, map[string]string{
		"beds/.mcp.json": strings.ReplaceAll(testrepo.Read(t, name), "example.invalid", "example.net.invalid"),
	})
	testrepo.Commit(t, repo)
	output = yes(t, "source", "update", "shed")
	contains(t, output, "Updated the marketplace shed", "WEATHER_TOKEN for beds@shed, server weather: "+command)
	list = listedSecrets(t)
	if len(list.Values) != 2 || list.Values[0].Used || !list.Values[1].Used ||
		!slices.Equal(missingNames(list), []string{"cellar:HOME", "weather:WEATHER_TOKEN"}) {
		t.Errorf("%+v", list)
	}
	output, err = plain(t, "", "secret", "list")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, output, "not used by the active version")

	output, err = inTerminal(t, "no\n", "secret", "remove", "beds:weather", "WEATHER_TOKEN")
	if err == nil || len(kept(t)) != 2 {
		t.Errorf("%v: %s", err, output)
	}
	contains(t, output, "stored value WEATHER_TOKEN")
	lacks(t, output, stored)
	output = yes(t, "secret", "remove", "beds@shed:weather", "WEATHER_TOKEN")
	lacks(t, output, stored)
	if got := holdings(t); !slices.Equal(got, []string{"beds::SEED_KEY=" + stored}) {
		t.Errorf("%q", got)
	}
	for _, args := range [][]string{{"beds:weather", "WEATHER_TOKEN"}, {"pots", "--scripts", "SEED_KEY"}} {
		output, err := inTerminal(t, "yes\n", slices.Concat([]string{"secret", "remove"}, args)...)
		if err == nil || !strings.Contains(output, "no value of") {
			t.Errorf("%q: %v: %s", args, err, output)
		}
	}
	yes(t, "secret", "remove", "beds", "--scripts", "SEED_KEY")
	if len(kept(t)) != 0 {
		t.Error("the value stayed")
	}
	if info, err := os.Stat(filepath.Join(beech, "credentials.json")); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("%v %v", info, err)
	}
}

func TestRemovalsDeleteTheRightValues(t *testing.T) {
	_, repo, _ := shed(t)
	// Another marketplace from another address, and one from the same address on another branch.
	barn := testrepo.New(t, testrepo.Market("barn"))
	install(t, barn)
	testrepo.Git(t, repo, "", "switch", "--quiet", "--create", "second")
	market := testrepo.Read(t, filepath.Join(repo, ".claude-plugin", "marketplace.json"))
	testrepo.Write(t, repo, map[string]string{".claude-plugin/marketplace.json": strings.Replace(market,
		`"name":"shed","plugins":[{"name":"beds","source":"./beds"},`, `"name":"twin","plugins":[`, 1)})
	testrepo.Commit(t, repo)
	testrepo.Git(t, repo, "", "switch", "--quiet", "main")

	values := func() {
		t.Helper()
		keep(t, secrets.Binding{Source: repo, Package: "beds", Variable: "A"}, stored)
		keep(t, secrets.Binding{Source: repo, Package: "beds", Server: "almanac", Variable: "B"}, stored)
		keep(t, secrets.Binding{Source: repo, Package: "pots", Variable: "C"}, stored)
		keep(t, secrets.Binding{Source: barn, Package: "a", Variable: "D"}, stored)
	}
	has := func(want ...string) {
		t.Helper()
		var got []string
		for _, entry := range kept(t) {
			got = append(got, entry.Variable)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%q, want %q", got, want)
		}
	}

	values()
	// The rule of the test turns pots on, so only beds is removed here.
	output := yes(t, "package", "remove", "beds@shed")
	contains(t, output, "stored value A for beds, scripts, source "+repo,
		"stored value B for beds, server almanac", "and to remove its data and stored values: ")
	lacks(t, output, "stored value C", "stored value D", stored)
	has("C", "D")

	// A value alone is something to remove.
	keep(t, secrets.Binding{Source: repo, Package: "beds", Variable: "A"}, stored)
	contains(t, yes(t, "package", "remove", "beds@shed"), "stored value A")
	has("C", "D")

	// twin has the same address and the package pots, so its value stays.
	values()
	second, err := opened(t).Prepare(context.Background(), repo, "second")
	if err != nil {
		t.Fatal(err)
	}
	if err := opened(t).Activate(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	output = yes(t, "source", "remove", "shed")
	contains(t, output, "stored value A", "stored value B", "its data and its stored values: ")
	lacks(t, output, "stored value C", "stored value D")
	has("C", "D")
	contains(t, yes(t, "source", "remove", "twin"), "stored value C")
	has("D")
	contains(t, yes(t, "source", "remove", "barn"), "stored value D")
	has()
}
