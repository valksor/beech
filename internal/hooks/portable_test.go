package hooks

import (
	"encoding/json/v2"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func portablePlugin(t *testing.T) plugin {
	t.Helper()
	handler := []any{map[string]any{"command": "sh", "args": []string{"${PLUGIN_ROOT}/h/port.sh", "${CLAUDE_PLUGIN_ROOT}"}}}
	events := map[string]any{}
	for _, name := range []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop"} {
		events[name] = handler
	}
	declared, err := json.Marshal(map[string]any{
		"$schema": "https://agent-plugins.org/schemas/1.1.0/hooks.schema.json", "hooks": events,
	})
	if err != nil {
		t.Fatal(err)
	}
	return plugin{
		"plugin.json": `{"$schema": "https://agent-plugins.org/schemas/1.1.0/plugin.schema.json", "name": "porta"}`,
		"hooks.json":  string(declared),
		"h/port.sh": `pwd -P >"$HOME/pwd"; printf '%s' "$1" >"$HOME/arg"
` + script("port"),
	}
}

func TestPortableHook(t *testing.T) {
	w := newWorld(t, map[string]plugin{"porta": portablePlugin(t)})
	send := func(do, event string, members ...map[string]any) reply {
		w.does("port", do)
		return w.claude(event, members...)
	}

	got := send(`printf '%s' '{"decision":"deny","reason":"frost"}'`, "PreToolUse", bash("ls"),
		map[string]any{"permission_mode": "auto"})
	if got.decided() != deny || got.why() != "frost" {
		t.Errorf("a deny: %q", got.raw)
	}
	want := map[string]any{
		"hook_event_name": "PreToolUse", "session_id": "s-1", "cwd": w.dir, "tool_use_id": "t-1", "tool_name": "Bash",
		"tool_input":   map[string]any{"command": "ls"},
		"tool_profile": map[string]any{"name": "shell", "input": map[string]any{"command": "ls"}},
	}
	if input := w.got("port"); !reflect.DeepEqual(input, want) {
		t.Errorf("the input: %v", input)
	}
	pkg := w.read("pwd")
	if !strings.Contains(pkg, "/cache/garden/porta/") || w.read("arg") != "${CLAUDE_PLUGIN_ROOT}" {
		t.Errorf("started in %q with %q", pkg, w.read("arg"))
	}

	for name, do := range map[string]string{
		"an empty object":        "printf '{}'",
		"another member":         `printf '%s' '{"decision":"allow","reason":"x"}'`,
		"exit code 2":            "exit 2",
		"text":                   "echo hello",
		"a form of Claude":       says(deny, "x"),
		"a deny without reason":  `printf '%s' '{"decision":"deny"}'`,
		"context of another one": `printf '%s' '{"additional_context":"x"}'`,
	} {
		if got := send(do, "PreToolUse", bash("ls")); got.decided() != "" || !strings.Contains(got.SystemMessage, "failed") {
			t.Errorf("%s: %q", name, got.raw)
		}
	}
	if got := send("printf ' \\n'", "PreToolUse", bash("ls")); got.raw != "" {
		t.Errorf("only white space: %q", got.raw)
	}
	if got := send(`printf '%s' '{"decision":"allow"}'`, "PreToolUse", bash("ls")); got.decided() != allow {
		t.Errorf("an allow: %q", got.raw)
	}
	stop := map[string]any{"stop_hook_active": true}
	if got := send(`printf '%s' '{"decision":"continue","reason":"water"}'`, "Stop", stop); got.decided() != deny ||
		got.why() != "water" || w.got("port")["continuation_active"] != true {
		t.Errorf("Stop: %q", got.raw)
	}
	context := `printf '%s' '{"additional_context":"beds"}'`
	if got := send(context, "UserPromptSubmit", map[string]any{"prompt": ""}); got.Specific.Context != "beds" {
		t.Errorf("context: %q", got.raw)
	}
	for source, runs := range map[string]int{"startup": 1, "clear": 1, "fork": 1, "resume": 0, "compact": 0} {
		send("", "SessionStart", map[string]any{"source": source})
		if got := w.count("port"); got != runs {
			t.Errorf("SessionStart of %q: ran %d times", source, got)
		}
	}
	w.does("port", "")
	got = w.ask(options{client: Codex}, w.event("PreToolUse", applies("*** Begin Patch\nrm\n*** End Patch")))
	if !strings.Contains(got.SystemMessage, "the patch cannot be read") || w.count("port") != 0 {
		t.Errorf("a patch that cannot be read: %q", got.raw)
	}
	event := w.event("PreToolUse", bash("ls"))
	delete(event, "session_id")
	w.does("port", "")
	if got := w.ask(options{}, event); !strings.Contains(got.SystemMessage, "no session ID") || w.count("port") != 0 {
		t.Errorf("without a session: %q", got.raw)
	}
}

func TestToolProfiles(t *testing.T) {
	text := map[string]any{"type": "text", "text": "a"}
	for name, test := range map[string]struct {
		tool            string
		input, response any
		want            string
	}{
		"shell":       {"Bash", map[string]any{"command": "ls"}, nil, `{"name":"shell","input":{"command":"ls"}}`},
		"shell, done": {"Bash", map[string]any{"command": "ls"}, map[string]any{"stdout": "x"}, ""},
		"read": {"Read", map[string]any{"file_path": "a"}, nil,
			`{"name":"file.read","input":{"path":"/work/a"}}`},
		"read, done": {"Read", map[string]any{"file_path": "/a"},
			map[string]any{"type": "text", "file": map[string]any{"content": "a"}},
			`{"name":"file.read","input":{"path":"/a"},"result":{"content":[{"type":"text","text":"a"}]}}`},
		"read of an image": {"Read", map[string]any{"file_path": "/a"}, map[string]any{"type": "image"}, ""},
		"write": {"Write", map[string]any{"file_path": "/a"}, map[string]any{"filePath": "/a"},
			`{"name":"file.modify","input":{"operations":[{"kind":"write","path":"/a"}]},"result":{}}`},
		"edit": {"MultiEdit", map[string]any{"file_path": "/a"}, nil,
			`{"name":"file.modify","input":{"operations":[{"kind":"edit","path":"/a"}]}}`},
		"mcp": {"mcp__plugin_bed_seeds__sow__now", map[string]any{"n": 1}, nil,
			`{"name":"mcp","input":{"name":"sow__now","arguments":{"n":1}}}`},
		"mcp without arguments": {"mcp__seeds__sow", nil, []any{text},
			`{"name":"mcp","input":{"name":"sow","arguments":{}},"result":{"content":[{"type":"text","text":"a"}]}}`},
		"mcp with a result": {"mcp__seeds__sow", map[string]any{}, map[string]any{"content": []any{text}},
			`{"name":"mcp","input":{"name":"sow","arguments":{}},"result":{"content":[{"type":"text","text":"a"}]}}`},
		"search": {"WebSearch", map[string]any{"query": "x"}, nil,
			`{"name":"web.search","input":{"queries":["x"]}}`},
		"search, done": {"WebSearch", map[string]any{"query": "x"}, map[string]any{"results": []any{}}, ""},
		"fetch": {"WebFetch", map[string]any{"url": "https://a.test/b", "prompt": "x"}, nil,
			`{"name":"web.fetch","input":{"url":"https://a.test/b"}}`},
		"fetch of no web address": {"WebFetch", map[string]any{"url": "file:///a"}, nil, ""},
		"another tool":            {"TodoWrite", map[string]any{"query": "x"}, nil, ""},
	} {
		event := fields{}
		for member, value := range map[string]any{"tool_input": test.input, "tool_response": test.response} {
			var err error
			if event, err = event.with(member, value); err != nil {
				t.Fatal(err)
			}
		}
		found := toolProfile(test.response != nil, "/work", test.tool, call{fields: event})
		check(t, name, found, test.want)
	}

	operations, err := readPatch("*** Begin Patch\n*** Add File: a\n+a\n*** Delete File: b\n*** Update File: c\n"+
		"*** Move to: d\n@@\n+x\n*** Update File: e\n*** Move to: f\n*** End Patch", "/w")
	if err != nil {
		t.Fatal(err)
	}
	patched := call{fields: fields{}, patch: operations}
	check(t, "a patch", toolProfile(false, "/w", "apply_patch", patched),
		`{"name":"file.modify","input":{"operations":[{"kind":"write","path":"/w/a"},{"kind":"delete","path":"/w/b"},`+
			`{"kind":"edit","path":"/w/c"},{"kind":"move","from":"/w/c","to":"/w/d"},`+
			`{"kind":"move","from":"/w/e","to":"/w/f"}]}}`)
	for response, result := range map[string]string{
		"Exit code: 0\nx": `{}`, "Exit code: 1\nno": `{"error":"Exit code: 1\nno"}`,
	} {
		done, err := patched.fields.with("tool_response", response)
		if err != nil {
			t.Fatal(err)
		}
		found := toolProfile(true, "/w", "apply_patch", call{fields: done, patch: operations[:1]})
		check(t, response, found, `{"name":"file.modify","input":{"operations":[{"kind":"write","path":`+
			`"`+filepath.Join("/w", "a")+`"}]},"result":`+result+`}`)
	}
}

func check(t *testing.T, name string, found *profile, want string) {
	t.Helper()
	var got, expected any
	if found != nil {
		data, err := json.Marshal(found)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
	}
	if want != "" {
		if err := json.Unmarshal([]byte(want), &expected); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(got, expected) {
		t.Errorf("%s: %v, want %v", name, got, expected)
	}
}
