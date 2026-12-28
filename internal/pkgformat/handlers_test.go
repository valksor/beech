package pkgformat

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"regexp"
	"testing"
)

func TestHandlerNames(t *testing.T) {
	handler := func(command string, args ...string) Handler {
		value := map[string]any{"type": "command", "command": command}
		if args != nil {
			value["args"] = args
		}
		data, err := json.Marshal(map[string]any{"matcher": "Bash", "hooks": []any{value}}, json.Deterministic(true))
		if err != nil {
			t.Fatal(err)
		}
		found := Handlers(Package{Components: []Component{{Kind: "hook", Name: "PreToolUse Bash", Declaration: data}}})
		if len(found) != 1 || found[0].Unsupported != "" || found[0].Matcher != "Bash" {
			t.Fatalf("%q: %+v", command, found)
		}
		return found[0]
	}
	for name, test := range map[string]struct {
		got  Handler
		want string
	}{
		"a quoted path":             {handler(`"${CLAUDE_PLUGIN_ROOT}/scripts/check.sh" --now`), "check.sh"},
		"a quoted variable":         {handler(`"$CLAUDE_PLUGIN_ROOT"/scripts/check.sh`), "check.sh"},
		"a path without quotes":     {handler(`$PLUGIN_ROOT/scripts/check.sh;echo`), "check.sh"},
		"a path with a space":       {handler(`sh "${PLUGIN_ROOT}/a b/check.sh"`), "check.sh"},
		"an interpreter in front":   {handler(`python3 ${CLAUDE_PLUGIN_ROOT}/check.py --json`), "check.py"},
		"args":                      {handler("sh", "${CLAUDE_PLUGIN_ROOT}/scripts/check.sh"), "check.sh"},
		"the first file that is in": {handler(`${CLAUDE_PLUGIN_ROOT}/a.sh ${CLAUDE_PLUGIN_ROOT}/b.sh`), "a.sh"},
		"a folder comes first":      {handler(`${CLAUDE_PLUGIN_ROOT}/lib/ ${CLAUDE_PLUGIN_ROOT}/b.sh`), "b.sh"},
	} {
		if test.got.Name != "PreToolUse:"+test.want || test.got.File != test.want {
			t.Errorf("%s: %q", name, test.got.Name)
		}
	}
	hashed := regexp.MustCompile(`^PreToolUse:command-[0-9a-f]{8}$`)
	first, second := handler("echo one"), handler("echo two")
	if !hashed.MatchString(first.Name) || !hashed.MatchString(second.Name) || first.Name == second.Name ||
		handler("echo one").Name != first.Name {
		t.Errorf("without a file: %q %q", first.Name, second.Name)
	}
	if got := handler("./check.sh"); !hashed.MatchString(got.Name) {
		t.Errorf("a path of the project is no file of the package: %q", got.Name)
	}
	portable := Handlers(Package{Layout: LayoutAgentPlugins, Components: []Component{{
		Kind: "portable-hook", Name: "Stop", Declaration: jsontext.Value(`{"command":"./bin/check"}`),
	}}})
	if len(portable) != 1 || portable[0].Name != "Stop:check" || !portable[0].Portable || portable[0].Args == nil {
		t.Errorf("a portable hook: %+v", portable)
	}
}

func TestHandlerTypes(t *testing.T) {
	group := jsontext.Value(`{"hooks":[{"type":"command","command":"${CLAUDE_PLUGIN_ROOT}/x.sh","async":true},` +
		`{"type":"command","command":"${CLAUDE_PLUGIN_ROOT}/x.sh","asyncRewake":true,"onFailure":"block"},` +
		`{"type":"http","url":"https://example.invalid"},{"type":"prompt","prompt":"x"},{"type":"agent"},` +
		`{"type":"mcp_tool"},{"type":"command","command":"x","shell":"powershell"},` +
		`{"type":"command","command":"x ${user_config.token}"},{"type":"command"},{"type":"command","command":7},` +
		`{"type":"http","url":"ftp://example.invalid"},{"type":"http","url":"https://"},{"type":"http","url":7},` +
		`{"type":"http","url":"https://example.invalid","async":true},` +
		`{"type":"mcp_tool","server":"plugin:tools:db","tool":"scan","input":{"a":1}},` +
		`{"type":"mcp_tool","server":"db","tool":"scan"},{"type":"mcp_tool","server":"plugin:other:db","tool":"scan"},` +
		`{"type":"mcp_tool","server":"plugin:tools:db"},{"type":"mcp_tool","server":"plugin:tools:db","tool":"scan","input":[]}]}`)
	found := Handlers(Package{Name: "tools", Components: []Component{
		{Kind: "hook", Name: "Stop", Declaration: group},
		{Kind: "hook", Name: "Never", Declaration: jsontext.Value(`{"hooks":[{"type":"command","command":"x"}]}`)},
		{Kind: "hook", Name: "Stop", Declaration: jsontext.Value(`"text"`)},
	}, Approval: Approval{Support: Support()}})
	if len(found) != 21 {
		t.Fatalf("%d handlers", len(found))
	}
	if !found[0].Async || !found[1].Async || !found[1].Block || !found[0].Fits("x.sh") || !found[0].Fits("Stop:x.sh") {
		t.Errorf("%+v", found[:2])
	}
	if found[2].Name != "Stop:example.invalid" || found[2].Sends() != "POST https://example.invalid" {
		t.Errorf("%+v", found[2])
	}
	if got := found[14]; got.Name != "Stop:scan" || got.Server != "db" ||
		got.Sends() != "the tool scan of its MCP server db" || string(got.Input) != `{"a":1}` {
		t.Errorf("%+v", got)
	}
	for _, event := range []string{"SessionStart", "Setup"} {
		web := Component{Kind: "hook", Name: event, Declaration: jsontext.Value(
			`{"hooks":[{"type":"http","url":"https://example.invalid"}]}`)}
		if got := Handlers(Package{Components: []Component{web}, Approval: Approval{Support: Support()}}); got[0].Unsupported == "" {
			t.Errorf("%s has no hook of this type", event)
		}
	}
	for i, handler := range found {
		if (handler.Unsupported == "") != (i < 3 || i == 14) {
			t.Errorf("%d: %q", i, handler.Unsupported)
		}
	}
}
