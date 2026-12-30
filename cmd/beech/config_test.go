package main

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/testrepo"
)

func TestChangesNeedATerminal(t *testing.T) {
	beech := testrepo.Isolate(t)
	for _, args := range [][]string{
		{"rule", "set", "a", "--global"}, {"rule", "remove", "a"},
		{"role", "set", "a", "--all"}, {"role", "remove", "a"},
		{"runtime", "set", "a", "/bin/sh"}, {"runtime", "remove", "a"},
	} {
		output, err := plain(t, "yes\nyes\n", args...)
		if err == nil || !strings.Contains(output, "needs an interactive terminal") {
			t.Errorf("%v: %v: %s", args, err, output)
		}
	}
	if _, err := os.Lstat(beech); !os.IsNotExist(err) {
		t.Errorf("nothing may change: %v", err)
	}
	// Reading needs none.
	for _, args := range [][]string{{"rule", "list"}, {"role", "list"}, {"runtime", "list"}, {"show"}} {
		if output, err := plain(t, "", args...); err != nil {
			t.Errorf("%v: %v: %s", args, err, output)
		}
	}
}

func TestRules(t *testing.T) {
	beech := testrepo.Isolate(t)
	file := filepath.Join(beech, "config.json")
	set := []string{"rule", "set", "garden", "--dir", "relative", "--package", "seeds@garden",
		"--item", "tools@garden/skill/pruning", "--off", "seeds@garden/command/harvest", "--off", "x@y"}

	for name, answer := range map[string]string{"y": "y\n", "empty line": "\n", "end of input": endOfInput} {
		output, err := inTerminal(t, answer, set...)
		if err == nil || !strings.Contains(output, "not approved") {
			t.Errorf("%s: %v: %s", name, err, output)
		}
		if got := testrepo.Read(t, file); got != "" {
			t.Fatalf("%s: changed: %s", name, got)
		}
	}
	output, err := inTerminal(t, "yes\n", set...)
	if err != nil || !strings.Contains(output, "old: (none)") {
		t.Fatalf("%v: %s", err, output)
	}
	list, err := plain(t, "", "rule", "list", "--json")
	var rules []config.Rule
	if err != nil || json.Unmarshal([]byte(list), &rules) != nil || len(rules) != 1 ||
		!filepath.IsAbs(rules[0].Directory) || filepath.Base(rules[0].Directory) != "relative" ||
		len(rules[0].Off) != 2 {
		t.Errorf("%v: %s", err, list)
	}
	list, err = plain(t, "", "rule", "list")
	if err != nil || !strings.Contains(list, "packages: seeds@garden  items: tools@garden/skill/pruning  off: ") {
		t.Errorf("%v: %s", err, list)
	}

	// The same name replaces the rule, and the old form is shown.
	output, err = inTerminal(t, "yes\n", "rule", "set", "garden", "--global")
	if err != nil || !strings.Contains(output, `old: {"name":"garden","directory":`) ||
		!strings.Contains(output, `new: {"name":"garden","global":true}`) {
		t.Errorf("%v: %s", err, output)
	}
	before := testrepo.Read(t, file)
	for _, args := range [][]string{
		{"rule", "set", "a"}, {"rule", "set", "a", "--global", "--dir", "/w"}, {"rule", "set", "a b", "--global"},
		{"rule", "set", "a", "--global", "--package", "seeds"}, {"rule", "remove", "other"},
	} {
		output, err := inTerminal(t, "yes\n", args...)
		if err == nil || strings.Contains(output, "Type yes") {
			t.Errorf("%v: %v: %s", args, err, output)
		}
	}
	if testrepo.Read(t, file) != before {
		t.Error("a refused change changed the file")
	}
	if output, err := inTerminal(t, "yes\n", "rule", "remove", "garden"); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	if list, err = plain(t, "", "rule", "list"); err != nil || !strings.Contains(list, "There is no rule") {
		t.Errorf("%v: %s", err, list)
	}

	// A broken file is never merged into defaults.
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"later":{}}`})
	output, err = inTerminal(t, "yes\n", "rule", "set", "a", "--global")
	if err == nil || strings.Contains(output, "Type yes") || !strings.Contains(output, "later") {
		t.Errorf("%v: %s", err, output)
	}
	if got := testrepo.Read(t, file); got != `{"version":1,"later":{}}` {
		t.Errorf("changed: %s", got)
	}
}

func settings(t *testing.T, beech string) config.Config {
	t.Helper()
	read, _, err := config.Read(beech)
	if err != nil {
		t.Fatal(err)
	}
	return read
}

func roles(t *testing.T, beech string) map[string]config.Role {
	t.Helper()
	return settings(t, beech).Roles
}

func TestRolesAndTheDefault(t *testing.T) {
	const question = "Type yes to give it nothing"
	beech := testrepo.Isolate(t)

	// The role "default" as the first role asks nothing more.
	output, err := answering(t, []string{"yes\n"}, "role", "set", "default", "--all")
	if err != nil || strings.Contains(output, question) {
		t.Fatalf("%v: %s", err, output)
	}
	output, err = answering(t, []string{"yes\n"}, "role", "remove", "default")
	if err != nil || !strings.Contains(output, "a caller with no role gets all") {
		t.Fatalf("%v: %s", err, output)
	}

	// A no to the change asks nothing more and changes nothing.
	before := testrepo.Read(t, filepath.Join(beech, "config.json"))
	output, err = answering(t, []string{"no\n", "yes\n"}, "role", "set", "limited", "--package", "tools@garden")
	if err == nil || strings.Contains(output, question) || testrepo.Read(t, filepath.Join(beech, "config.json")) != before {
		t.Errorf("%v: %s", err, output)
	}

	output, err = answering(t, []string{"yes\n", "no\n"}, "role", "set", "limited", "--package", "tools@garden", "--write")
	if err != nil || !strings.Contains(output, question) || !strings.Contains(output, "keeps all") {
		t.Fatalf("%v: %s", err, output)
	}
	got := roles(t, beech)
	if _, ok := got["default"]; ok || !got["limited"].Write || got["limited"].Packages[0] != "tools@garden" {
		t.Errorf("%+v", got)
	}
	// Only the first role asks.
	output, err = answering(t, []string{"yes\n"}, "role", "set", "full", "--all")
	if err != nil || strings.Contains(output, question) {
		t.Errorf("%v: %s", err, output)
	}
	list, err := plain(t, "", "role", "list")
	if err != nil || !strings.Contains(list, "default  not defined") || !strings.Contains(list, "full  all") ||
		!strings.Contains(list, "limited  packages: tools@garden  write") {
		t.Errorf("%v: %s", err, list)
	}
	if output, err := inTerminal(t, "yes\n", "role", "set", "bad", "--all", "--item", "a@b/skill/c"); err == nil {
		t.Errorf("all and a list: %s", output)
	}

	for _, name := range []string{"limited", "full"} {
		if output, err := inTerminal(t, "yes\n", "role", "remove", name); err != nil {
			t.Fatalf("%v: %s", err, output)
		}
	}
	output, err = answering(t, []string{"yes\n", "yes\n"}, "role", "set", "limited")
	if err != nil || !strings.Contains(output, question) {
		t.Fatalf("%v: %s", err, output)
	}
	got = roles(t, beech)
	if def, ok := got["default"]; !ok || def.All || len(def.Packages)+len(def.Items) != 0 || def.Write {
		t.Errorf("%+v", got)
	}
	list, err = plain(t, "", "role", "list", "--json")
	var listedRoles map[string]config.Role
	if err != nil || json.Unmarshal([]byte(list), &listedRoles) != nil || len(listedRoles) != 2 {
		t.Errorf("%v: %s", err, list)
	}
}

func TestShow(t *testing.T) {
	testrepo.Isolate(t)
	repo := testrepo.Example(t)
	if output, err := inTerminal(t, "yes\n", "source", "add", repo); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	dir := testrepo.Dir(t)
	yes(t, "rule", "set", "garden", "--dir", dir, "--package", "seeds@garden", "--off", "tools@garden/skill/compost")
	if output, err := answering(t, []string{"yes\n", "no\n"}, "role", "set", "sowing",
		"--package", "seeds@garden", "--item", "tools@garden/command/water"); err != nil {
		t.Fatalf("%v: %s", err, output)
	}

	want := strings.ReplaceAll(`{
  "directory": "DIR",
  "main_directory": "",
  "role": "sowing",
  "rules": [
    "garden"
  ],
  "problems": [],
  "offered": [
    {
      "name": "seeds:harvest",
      "kind": "command",
      "package": "seeds@garden",
      "description": "List what is ready to pick"
    },
    {
      "name": "seeds:sower",
      "kind": "agent",
      "package": "seeds@garden",
      "description": "Plans a sowing calendar for one bed."
    },
    {
      "name": "tools:water",
      "kind": "command",
      "package": "tools@garden",
      "description": "Water one bed"
    }
  ],
  "not_offered": [
    {
      "name": "tools:beds:plan",
      "kind": "command",
      "package": "tools@garden",
      "description": "Plan what grows in a bed",
      "reason": "the role \"sowing\" does not allow it"
    },
    {
      "name": "tools:compost",
      "kind": "skill",
      "package": "tools@garden",
      "description": "Use when: the heap is cold or smells.",
      "reason": "the rule \"garden\" turns it off"
    },
    {
      "name": "tools:frost",
      "kind": "command",
      "package": "tools@garden",
      "description": "Turn frost warnings on or off",
      "reason": "the role \"sowing\" does not allow it"
    },
    {
      "name": "tools:pruning",
      "kind": "skill",
      "package": "tools@garden",
      "description": "Use when a plant has dead or crowded branches.",
      "reason": "the role \"sowing\" does not allow it"
    },
    {
      "name": "tools:tangled",
      "kind": "skill",
      "package": "tools@garden",
      "description": "",
      "reason": "BROKEN"
    }
  ],
  "not_run": [
    {
      "marketplace": "garden",
      "package": "seeds@garden",
      "kind": "unknown-key",
      "name": "gardenNotes",
      "file": ".claude-plugin/plugin.json",
      "digest": "96d7c756a936dbd2182b80c7f9ad53df0c2aea970dbfcfd4cf2b6e5260abacf6",
      "declaration": {
        "zone": 6
      }
    }
  ],
  "not_chosen": [],
  "servers": [
    {
      "name": "almanac",
      "package": "seeds@garden",
      "server": "almanac",
      "transport": "stdio",
      "missing": []
    }
  ],
  "programs": [],
  "hooks": [
    {
      "name": "PreToolUse:check-frost.sh",
      "package": "seeds@garden",
      "event": "PreToolUse",
      "matcher": "Bash",
      "type": "command",
      "state": "on"
    }
  ],
  "project_hooks": [],
  "fixed_paths": [],
  "can_send_data": [],
  "sandbox": [],
  "values": [],
  "profiles": [],
  "open_sessions": 0
}
`, "DIR", dir)
	output, err := plain(t, "", "show", dir, "--role", "sowing", "--json")
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	var parsed shown
	if err := json.Unmarshal([]byte(output), &parsed); err != nil || len(parsed.NotOffered) != 5 {
		t.Fatalf("%v: %s", err, output)
	}
	// The reason of the broken item holds the text of the YAML library.
	broken := parsed.NotOffered[4].Reason
	if !strings.HasPrefix(broken, "it is broken: ") {
		t.Errorf("broken: %q", broken)
	}
	quoted, err := json.Marshal(broken)
	if err != nil {
		t.Fatal(err)
	}
	// "catalog" is the list that a host gets. It has the commit of each package, so it is compared by its references.
	before, rest, _ := strings.Cut(output, "\n  \"catalog\": [")
	_, after, _ := strings.Cut(rest, "\n  ],")
	var refs []string
	for _, entry := range parsed.Catalog {
		refs = append(refs, entry.Ref)
	}
	wantRefs := []string{
		"seeds@garden/command/harvest", "seeds@garden/agent/sower", "tools@garden/command/water",
		"seeds@garden/server/almanac",
	}
	if !slices.Equal(refs, wantRefs) {
		t.Errorf("catalog: %q", refs)
	}
	if want = strings.Replace(want, `"BROKEN"`, string(quoted), 1); before+after != want {
		t.Errorf("got:\n%s\nwant:\n%s", output, want)
	}

	// The person-only command is shown with its reason, and the flag wins over the environment.
	t.Setenv("BEECH_ROLE", "other")
	output, err = plain(t, "", "show", "--role", "default", dir)
	if err != nil || !strings.Contains(output, "command tools:frost (tools@garden): only a person may run it") ||
		!strings.Contains(output, "matching rules: garden") || !strings.Contains(output, "skill tools:pruning") {
		t.Errorf("%v: %s", err, output)
	}
	output, err = plain(t, "", "show", dir)
	if err != nil || !strings.Contains(output, "role: other") || !strings.Contains(output, `problem: no role has the name "other"`) {
		t.Errorf("%v: %s", err, output)
	}
	// Another directory has no rule, so no item of it is listed.
	output, err = plain(t, "", "show", t.TempDir(), "--role", "default")
	if err != nil || !strings.Contains(output, "matching rules: none") || strings.Contains(output, "tools:") {
		t.Errorf("%v: %s", err, output)
	}
	if output, err = plain(t, "", "show", filepath.Join(dir, "absent")); err != nil ||
		!strings.Contains(output, "problem: resolve directory") {
		t.Errorf("%v: %s", err, output)
	}
}
