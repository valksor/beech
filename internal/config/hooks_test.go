package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestHookReferences(t *testing.T) {
	for text, valid := range map[string]bool{
		"a@m/hook/check.sh": true, "a@m/hook/PreToolUse:check.sh": true, "a@m/hook/command-0a1b2c3d": true,
		"a@m/hook/": false, "a@m/hook/:check.sh": false, "a@m/hook/PreToolUse:": false, "a@m/hook/../x": false,
		"hook/check.sh": false,
	} {
		if ref, err := ParseRef(text); (err == nil && ref.Kind == KindHook) != valid {
			t.Errorf("%q: %+v %v", text, ref, err)
		}
	}
	hook := Ref{Package: "a", Marketplace: "m", Kind: KindHook, Name: "Stop:x"}
	for text, takes := range map[string]bool{
		"a@m": true, "a@m/hook/x": true, "a@m/hook/Stop:x": true, "a@m/hook/PreToolUse:x": false,
		"a@m/hook/y": false, "b@m": false, "a@m/skill/x": false,
	} {
		ref, err := ParseRef(text)
		if err != nil {
			t.Fatal(err)
		}
		if got := ref.Takes(hook); got != takes {
			t.Errorf("%q takes %v", text, got)
		}
	}
}

func TestRulesWithHooks(t *testing.T) {
	events := `"events":[{"event":"PreToolUse","matcher":"Bash"}]`
	for name, test := range map[string]struct{ document, want string }{
		"required": {`{"rules":[{"name":"n","global":true,"items":["a@m/hook/x"],"off":["a@m/hook/y"],` +
			`"required":[{"hook":"a@m/hook/x","programs":["git"],"answer":"explicit",` + events + `}]}]}`, ""},
		"a role": {`{"roles":{"r":{"items":["a@m/hook/x"]}}}`, "Roles do not filter hooks"},
		"required and off in one rule": {`{"rules":[{"name":"n","global":true,"off":["a@m/hook/x"],` +
			`"required":[{"hook":"a@m/hook/Stop:x",` + events + `}]}]}`, "turns it off in the same rule"},
		"required and its package off": {`{"rules":[{"name":"n","global":true,"off":["a@m"],` +
			`"required":[{"hook":"a@m/hook/x",` + events + `}]}]}`, "turns it off in the same rule"},
		"no hook": {`{"rules":[{"name":"n","global":true,"required":[{"hook":"a@m",` + events + `}]}]}`,
			"is not a hook"},
		"no events": {`{"rules":[{"name":"n","global":true,"required":[{"hook":"a@m/hook/x"}]}]}`, "has no event"},
		"an event that cannot stop": {`{"rules":[{"name":"n","global":true,"required":[{"hook":"a@m/hook/x",` +
			`"events":[{"event":"PostToolUse"}]}]}]}`, "cannot stop anything"},
		"an answer": {`{"rules":[{"name":"n","global":true,"required":[{"hook":"a@m/hook/x","answer":"yes",` +
			events + `}]}]}`, `is not "explicit"`},
		"a program": {`{"rules":[{"name":"n","global":true,"required":[{"hook":"a@m/hook/x","programs":["/bin/sh"],` +
			events + `}]}]}`, "is not the name of a program"},
	} {
		_, err := parse("config.json", []byte(strings.Replace(test.document, "{", `{"version":1,`, 1)))
		if (err == nil) != (test.want == "") || err != nil && !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRequiredHooksOfRemovedPackages(t *testing.T) {
	settings := Config{Rules: []Rule{{Name: "n", Required: []Required{{Hook: "a@m/hook/x"}, {Hook: "b@m/hook/x"}}}}}
	gone := func(ref Ref) bool { return ref.Package == "a" }
	if got := settings.Mentions(gone); len(got) != 1 {
		t.Errorf("%v", got)
	}
	if got := settings.Without(gone).Rules[0].RequiredHooks(); !slices.Equal(got, []string{"b@m/hook/x"}) ||
		len(settings.Rules[0].Required) != 2 {
		t.Errorf("%v", got)
	}
}

func TestMissingFileLeavesTheValidCopy(t *testing.T) {
	dir := t.TempDir()
	write := func() {
		if err := os.WriteFile(filepath.Join(dir, configFile),
			[]byte(`{"version":1,"rules":[{"name":"n","global":true}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := Load(dir); err != nil || len(got.Rules) != 0 {
		t.Errorf("no file and no copy: %v %v", got, err)
	}
	write()
	if _, err := Load(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, configFile)); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir)
	if err == nil || !strings.Contains(err.Error(), "is missing") || len(got.Rules) != 1 {
		t.Errorf("a file that has gone: %v %v", got, err)
	}
	if _, _, err := Read(dir); err == nil {
		t.Error("a change could start from nothing, and drop the rules")
	}
}
