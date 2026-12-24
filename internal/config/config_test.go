package config

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

const good = `{"version":1,"rules":[
  {"name":"garden","directory":"/work/garden","packages":["seeds@garden"],"items":["tools@garden/skill/pruning"],"off":["seeds@garden/command/harvest"]},
  {"name":"everywhere","global":true,"packages":["tools@garden"]}],
 "roles":{"limited":{"packages":["tools@garden"],"items":[],"write":false},"full":{"all":true,"write":true}}}`

func open(t *testing.T) (store.Store, string) {
	t.Helper()
	beech := testrepo.Isolate(t)
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	return home, beech
}

func TestMissingFile(t *testing.T) {
	_, beech := open(t)
	got, err := Load(beech)
	if err != nil || !reflect.DeepEqual(got, Config{Version: 1}) {
		t.Errorf("%+v %v", got, err)
	}
	if _, err := os.Lstat(beech); !os.IsNotExist(err) {
		t.Errorf("reading must make nothing: %v", err)
	}
}

func TestBrokenFile(t *testing.T) {
	home, beech := open(t)
	file, valid := filepath.Join(beech, "config.json"), filepath.Join(beech, "config.valid.json")
	broken := map[string]struct{ content, key string }{
		"empty":             {"", "not a JSON object"},
		"not an object":     {"null", "not a JSON object"},
		"text after":        {good + "x", "config.json"},
		"an unknown key":    {`{"version":1,"rule":[]}`, "rule"},
		"an unknown key in": {`{"version":1,"rules":[{"name":"a","global":true,"package":[]}]}`, "package"},
		"a wrong type":      {`{"version":1,"rules":[{"name":"a","global":"yes"}]}`, "global"},
		"a duplicate key":   {`{"version":1,"roles":{},"roles":{}}`, "roles"},
		"no version":        {`{}`, "version"},
		"another version":   {`{"version":2}`, "version"},
		"two names":         {`{"version":1,"rules":[{"name":"a","global":true},{"name":"a","global":true}]}`, "rules[1].name"},
		"no name":           {`{"version":1,"rules":[{"global":true}]}`, "rules[0].name"},
		"both":              {`{"version":1,"rules":[{"name":"a","global":true,"directory":"/w"}]}`, "rules[0]"},
		"neither":           {`{"version":1,"rules":[{"name":"a","global":false}]}`, "rules[0]"},
		"a relative path":   {`{"version":1,"rules":[{"name":"a","directory":"w"}]}`, "rules[0].directory"},
		"an item as a package": {`{"version":1,"rules":[{"name":"a","global":true,"packages":["a@b/skill/c"]}]}`,
			"rules[0].packages"},
		"a package as an item": {`{"version":1,"rules":[{"name":"a","global":true,"items":["a@b"]}]}`, "rules[0].items"},
		"a bad reference":      {`{"version":1,"rules":[{"name":"a","global":true,"off":["a"]}]}`, "rules[0].off"},
		"a bad kind":           {`{"version":1,"roles":{"r":{"items":["a@b/hook/c"]}}}`, "roles.r.items"},
		"a bad role name":      {`{"version":1,"roles":{"a b":{}}}`, "roles.a b"},
		"all and lists":        {`{"version":1,"roles":{"r":{"all":true,"items":["a@b/skill/c"]}}}`, "roles.r"},
		"an unknown client": {`{"version":1,"profiles":[{"client":"other","directory":"/p"}]}`,
			"profiles[0].client"},
		"a relative profile": {`{"version":1,"profiles":[{"client":"codex","directory":"p"}]}`, "profiles[0].directory"},
		"a profile twice": {`{"version":1,"profiles":[{"client":"codex","directory":"/p"},` +
			`{"client":"codex","directory":"/p","run_tool":true}]}`, "profiles[1]"},
		"a role of a host": {`{"version":1,"profiles":[{"client":"codex","directory":"/p","role":"r",` +
			`"mcp_from_host":true}]}`, "profiles[0]"},
		"a tool of a host": {`{"version":1,"profiles":[{"client":"codex","directory":"/p","run_tool":true,` +
			`"mcp_from_host":true}]}`, "profiles[0]"},
		"a bad profile role": {`{"version":1,"profiles":[{"client":"codex","directory":"/p","role":"a b"}]}`,
			"profiles[0].role"},
		"an unknown form of tools": {`{"version":1,"profiles":[{"client":"codex","directory":"/p","tools":"search"}]}`,
			"profiles[0].tools"},
		"tools of a host": {`{"version":1,"profiles":[{"client":"codex","directory":"/p","tools":"direct",` +
			`"mcp_from_host":true}]}`, "profiles[0]"},
		"an unknown profile key": {`{"version":1,"profiles":[{"client":"codex","directory":"/p","hook":true}]}`,
			"hook"},
		"a bad name of an own server": {`{"version":1,"own_servers":{"a.b":{"command":"x"}}}`, "own_servers.a.b"},
		"own servers in another case": {`{"version":1,"own_servers":{"A":{"command":"x"},"a":{"command":"x"}}}`,
			"own_servers."},
		"a declaration as a text": {`{"version":1,"own_servers":{"a":"x"}}`, "own_servers.a"},
		"a refused value name": {`{"version":1,"rules":[{"name":"a","global":true,"env":{"PATH":"/x"}}]}`,
			"rules[0].env"},
		"a value that is no text":   {`{"version":1,"rules":[{"name":"a","global":true,"env":{"A":1}}]}`, "env"},
		"a source of an own server": {`{"version":1,"servers":{"server/a":{"source":"x"}}}`, "server/a"},
	}
	check := func(how, wantCopy string, want Config) {
		t.Helper()
		for name, test := range broken {
			testrepo.Write(t, beech, map[string]string{"config.json": test.content})
			got, err := Load(beech)
			if err == nil || !strings.Contains(err.Error(), "config.json") || !strings.Contains(err.Error(), test.key) ||
				!strings.Contains(err.Error(), wantCopy) {
				t.Errorf("%s, %s: %v", how, name, err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s, %s: %+v", how, name, got)
			}
			// A writer refuses and changes nothing.
			if _, _, err := Read(beech); err == nil {
				t.Errorf("%s, %s: Read accepts it", how, name)
			}
			if err := Write(context.Background(), home, []byte(test.content), Config{Version: 1}); err == nil {
				t.Errorf("%s, %s: Write accepts it", how, name)
			}
			if testrepo.Read(t, file) != test.content {
				t.Errorf("%s, %s: the file changed", how, name)
			}
		}
	}

	check("without a copy", "no valid copy", Config{})

	testrepo.Write(t, beech, map[string]string{"config.json": good})
	want, err := Load(beech)
	if err != nil {
		t.Fatal(err)
	}
	if testrepo.Read(t, valid) != good {
		t.Fatal("the copy differs")
	}
	check("with a copy", "last valid copy", want)
	if testrepo.Read(t, valid) != good {
		t.Error("a broken file replaced the copy")
	}
}

func TestWrite(t *testing.T) {
	home, beech := open(t)
	ctx := context.Background()
	settings, before, err := Read(beech)
	if err != nil || before != nil {
		t.Fatal(before, err)
	}
	settings.Rules = []Rule{{Name: "a", Global: true}}
	if err := Write(ctx, home, before, settings); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"config.json", "config.valid.json"} {
		info, err := os.Stat(filepath.Join(beech, name))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", name, info, err)
		}
	}
	read, after, err := Read(beech)
	if err != nil || !reflect.DeepEqual(read, settings) {
		t.Errorf("%+v %v", read, err)
	}
	// An answer on an old form changes nothing.
	if err := Write(ctx, home, before, Config{Version: 1}); err == nil || !strings.Contains(err.Error(), "changed while") {
		t.Errorf("%v", err)
	}
	if err := Write(ctx, home, after, Config{Version: 1, Rules: []Rule{{Name: "a"}}}); err == nil {
		t.Error("an invalid change must be refused")
	}
	if testrepo.Read(t, filepath.Join(beech, "config.json")) != string(after) {
		t.Error("the file changed")
	}

	// An empty list that the file has stays in it.
	testrepo.Write(t, beech, map[string]string{"config.json": good})
	settings, before, err = Read(beech)
	if err != nil {
		t.Fatal(err)
	}
	if err := Write(ctx, home, before, settings); err != nil {
		t.Fatal(err)
	}
	if got := testrepo.Read(t, filepath.Join(beech, "config.json")); !strings.Contains(got, `"items": []`) {
		t.Errorf("the empty list is gone:\n%s", got)
	}
}

// A sandbox can make the home folder read-only.
func TestReadOnlyHome(t *testing.T) {
	_, beech := open(t)
	testrepo.Write(t, beech, map[string]string{"config.json": good})
	if err := os.Chmod(beech, 0o500); err != nil {
		t.Fatal(err)
	}
	got, err := Load(beech)
	if err != nil || len(got.Rules) != 2 {
		t.Errorf("%+v %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(beech, "config.valid.json")); !os.IsNotExist(err) {
		t.Errorf("the test needs a folder that cannot be written: %v", err)
	}
}

func TestParseRef(t *testing.T) {
	for text, want := range map[string]Ref{
		"tools@garden":                    {Package: "tools", Marketplace: "garden"},
		"tools@garden/command/beds:plan":  {"tools", "garden", "command", "beds:plan"},
		"tools@garden/command/beds:":      {},
		"tools@garden/command":            {},
		"tools@garden/":                   {},
		"tools":                           {},
		"@garden":                         {},
		"tools@garden@x":                  {},
		"tools@garden/command/a/b":        {},
		"tools@garden/command/../secrets": {},
	} {
		got, err := ParseRef(text)
		if (err == nil) != (want != Ref{}) || (err == nil && got != want) {
			t.Errorf("%q: %+v %v", text, got, err)
		}
	}
}

func TestRuntimes(t *testing.T) {
	good := Runtime{Path: "/opt/bin/node", Version: "22.1.0", Minimum: "20"}
	for name, runtimes := range map[string]map[string]Runtime{
		"a name with a slash":  {"a/b": good},
		"a name of dots":       {"..": good},
		"two letter cases":     {"node": good, "Node": good},
		"a relative path":      {"node": {Path: "node", Version: "1.0"}},
		"no version":           {"node": {Path: "/n"}},
		"a version with words": {"node": {Path: "/n", Version: "v1.0"}},
		"a wrong minimum":      {"node": {Path: "/n", Version: "1.0", Minimum: ">=1"}},
	} {
		if err := (Config{Version: 1, Runtimes: runtimes}).Validate(); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	if err := (Config{Version: 1, Runtimes: map[string]Runtime{"node": good}}).Validate(); err != nil {
		t.Error(err)
	}
	for _, test := range []struct {
		version, minimum string
		below            bool
	}{
		{"22.1.0", "", false}, {"22.1.0", "20", false}, {"20.0.0", "20", false}, {"19.9.9", "20", true},
		{"9.0", "10", true}, {"3.9.1", "3.10", true}, {"3.10.0", "3.9", false}, {"3", "3.0.1", true},
		{"007.1", "7.1", false}, {"99999999999999999999.0", "100000000000000000000", true},
	} {
		if got := (Runtime{Minimum: test.minimum}).Below(test.version); got != test.below {
			t.Errorf("%s below %s: %v", test.version, test.minimum, got)
		}
	}
}

// The same folder for two clients, and two folders for one client, are different profiles.
func TestProfilesThatDiffer(t *testing.T) {
	_, beech := open(t)
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"profiles":[` +
		`{"client":"claude-code","directory":"/p","role":"r","run_tool":true,"tools":"direct"},` +
		`{"client":"codex","directory":"/p","mcp_from_host":true},{"client":"codex","directory":"/q"}]}`})
	got, err := Load(beech)
	if err != nil || len(got.Profiles) != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	seen := map[string]bool{}
	for _, profile := range got.Profiles {
		seen[profile.ID()] = true
	}
	if len(seen) != 3 {
		t.Errorf("%v", seen)
	}
}

// "file" is the only store that a person can set, and a change of a rule keeps it.
func TestSecretStore(t *testing.T) {
	home, dir := open(t)
	for _, value := range []string{"", "file"} {
		if err := (Config{Version: 1, SecretStore: value}).Validate(); err != nil {
			t.Errorf("%q: %v", value, err)
		}
	}
	for _, value := range []string{"keychain", "File", "plain"} {
		if err := (Config{Version: 1, SecretStore: value}).Validate(); err == nil {
			t.Errorf("%q must be refused", value)
		}
	}
	if err := Write(context.Background(), home, nil, Config{Version: 1, SecretStore: "file"}); err != nil {
		t.Fatal(err)
	}
	read, before, err := Read(dir)
	if err != nil || read.SecretStore != "file" {
		t.Fatalf("%v %+v", err, read)
	}
	next := read.Without(func(Ref) bool { return true })
	if err := Write(context.Background(), home, before, next); err != nil {
		t.Fatal(err)
	}
	if read, _, err = Read(dir); err != nil || read.SecretStore != "file" {
		t.Errorf("%v %+v", err, read)
	}
}
