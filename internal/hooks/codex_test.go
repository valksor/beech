package hooks

import (
	"bufio"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/testrepo"
)

const patch = "*** Begin Patch\n*** Add File: one.txt\n+one\n*** Update File: two.txt\n@@\n-a\n+b\n" +
	"*** Delete File: three.txt\n*** Update File: four.txt\n*** Move to: five.txt\n*** End Patch"

func applies(text string) map[string]any {
	return map[string]any{"tool_name": "apply_patch", "tool_input": map[string]any{"command": text}, "tool_use_id": "p-1"}
}

// inputs keeps each input of a hook, one in a line.
const inputs = `printf '%s\n' "$input" >>"$HOME/inputs"`

func (w *world) inputs() []map[string]any {
	w.t.Helper()
	var result []map[string]any
	for _, text := range strings.Fields(strings.ReplaceAll(testrepo.Read(w.t, filepath.Join(w.home, "inputs")), " ", "\\u0020")) {
		var found map[string]any
		if err := json.Unmarshal([]byte(text), &found); err != nil {
			w.t.Fatalf("%q: %v", text, err)
		}
		result = append(result, found)
	}
	if err := os.Remove(filepath.Join(w.home, "inputs")); err != nil && !os.IsNotExist(err) {
		w.t.Fatal(err)
	}
	return result
}

func codexWorld(t *testing.T) *world {
	t.Helper()
	native := hooked(t, map[string][]group{"PreToolUse": {on("", "native")}})
	native[".codex-plugin/plugin.json"] = `{"name": "native"}`
	return newWorld(t, map[string]plugin{
		"mapped": hooked(t, map[string][]group{
			"PreToolUse": {on("Edit|Write", "mapped")}, "PostToolUse": {on("", "after")}, "Stop": {on("", "stop")},
			"PermissionRequest": {on("", "permit")}, "PreCompact": {on("", "compact")},
		}),
		"named":  hooked(t, map[string][]group{"PreToolUse": {on("apply_patch", "named")}}),
		"native": native,
	})
}

func TestPatchOfCodex(t *testing.T) {
	w := codexWorld(t)
	send := func(text string, does map[string]string) reply {
		for _, name := range []string{"mapped", "named", "native"} {
			w.does(name, does[name])
		}
		return w.ask(options{client: Codex}, w.event("PreToolUse", applies(text)))
	}

	got := send(patch, map[string]string{"mapped": inputs})
	if got.raw != "" || w.count("mapped") != 5 || w.count("named") != 1 || w.count("native") != 1 {
		t.Errorf("runs %d %d %d: %q", w.count("mapped"), w.count("named"), w.count("native"), got.raw)
	}
	seen := map[string]map[string]any{}
	for _, input := range w.inputs() {
		given := input["tool_input"].(map[string]any)
		path := filepath.Base(given["file_path"].(string))
		if given["file_path"] != filepath.Join(w.dir, path) || input["tool_use_id"] != "p-1" {
			t.Errorf("%v", input)
		}
		given["tool_name"] = input["tool_name"]
		delete(given, "file_path")
		seen[path] = given
	}
	want := map[string]map[string]any{
		"one.txt":   {"tool_name": "Write", "content": "one\n"},
		"two.txt":   {"tool_name": "Edit", "old_string": "a\n", "new_string": "b\n"},
		"three.txt": {"tool_name": "Edit", "old_string": "", "new_string": ""},
		"four.txt":  {"tool_name": "Edit", "old_string": "", "new_string": ""},
		"five.txt":  {"tool_name": "Edit", "old_string": "", "new_string": ""},
	}
	if !reflect.DeepEqual(seen, want) {
		t.Errorf("%v", seen)
	}
	for _, name := range []string{"named", "native"} {
		if w.got(name)["tool_name"] != "apply_patch" {
			t.Errorf("%s got %v", name, w.got(name))
		}
	}

	got = send(patch, map[string]string{
		"mapped": `case "$input" in *three.txt*) ` + says(deny, "keep it") + `;; esac`,
	})
	if got.decided() != deny || got.why() != "keep it" {
		t.Errorf("one denied file: %q", got.raw)
	}
	got = send(patch, map[string]string{"mapped": `case "$input" in *one.txt*) ` + changes("x") + `;; esac`})
	if got.decided() != "" || !strings.Contains(got.SystemMessage, "one file of a patch") {
		t.Errorf("a change of one file: %q", got.raw)
	}
	got = send(patch, map[string]string{"native": changes("*** Begin Patch\n*** Add File: x\n+x\n*** End Patch")})
	if got.decided() != allow || !strings.Contains(got.Specific.UpdatedInput["command"].(string), "Add File: x") ||
		w.count("named") != 2 {
		t.Errorf("a change of the patch: %q", got.raw)
	}
	got = send(patch, map[string]string{"native": `printf '%s' '{"hookSpecificOutput":{"hookEventName":"PreToolUse",` +
		`"updatedInput":{"other":1}}}'`})
	if got.decided() != "" || !strings.Contains(got.SystemMessage, `has no "command"`) {
		t.Errorf("a changed input without a command: %q", got.raw)
	}

	got = send("*** Begin Patch\nrm\n*** End Patch", nil)
	if got.decided() != "" || !strings.Contains(got.SystemMessage, "the patch cannot be read") ||
		w.count("mapped") != 0 || w.count("named") != 1 {
		t.Errorf("a patch that cannot be read: %q", got.raw)
	}
	rule := w.rule("mapped", "named", "native")
	rule.Required = []config.Required{required(key("mapped")+"/hook/mapped.sh",
		config.HookEvent{Event: "PreToolUse", Matcher: "Edit|Write"})}
	w.rules(rule)
	got = send("*** Begin Patch\nrm\n*** End Patch", nil)
	if got.decided() != deny || !strings.Contains(got.why(), "the patch cannot be read") {
		t.Errorf("a patch that cannot be read, for a required hook: %q", got.raw)
	}
}

func TestAnswersForCodex(t *testing.T) {
	w := codexWorld(t)
	codex := func(event string, members ...map[string]any) reply {
		return w.ask(options{client: Codex}, w.event(event, members...))
	}
	response := map[string]any{"tool_response": "two\nbeds"}
	w.does("after", "")
	codex("PostToolUse", bash("ls"), response)
	want := map[string]any{"stdout": "two\nbeds", "stderr": "", "interrupted": false, "isImage": false}
	if got := w.got("after")["tool_response"]; !reflect.DeepEqual(got, want) {
		t.Errorf("the output of Bash: %v", got)
	}

	w.does("after", `printf '%s' '{"suppressOutput":true,"hookSpecificOutput":{"hookEventName":"PostToolUse",`+
		`"updatedToolOutput":"cut","additionalContext":"more"}}'`)
	got := codex("PostToolUse", bash("ls"), response)
	if got.Decision != "block" || got.Reason != "cut" || got.Specific.Context != "more" ||
		strings.Contains(got.raw, "suppressOutput") || strings.Contains(got.raw, "updatedToolOutput") {
		t.Errorf("a new output: %q", got.raw)
	}

	permission := func(members string) string {
		return `printf '%s' '{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{` + members + `}}}'`
	}
	for do, want := range map[string]string{
		permission(`"behavior":"allow"`):                                allow,
		permission(`"behavior":"allow","updatedInput":{"command":"x"}`): "",
		permission(`"behavior":"allow","updatedPermissions":[]`):        "",
		permission(`"behavior":"allow","interrupt":true`):               "",
		permission(`"behavior":"deny","interrupt":true`):                deny,
		`printf '%s' '{"continue":false,"stopReason":"halt"}'`:          deny,
	} {
		w.does("permit", do)
		got := codex("PermissionRequest", bash("ls"))
		if got.decided() != want || got.Continue != nil || strings.Contains(got.raw, "interrupt") {
			t.Errorf("%s: %q", do, got.raw)
		}
	}

	w.does("mapped", `printf '%s' '{"continue":false,"stopReason":"halt"}'`)
	got = codex("PreToolUse", applies(patch))
	if got.decided() != deny || got.why() != "halt" || got.Continue != nil {
		t.Errorf("continue false before a tool: %q", got.raw)
	}
	w.does("mapped", says(allow, "fine"))
	if got = codex("PreToolUse", applies(patch)); got.raw != "" {
		t.Errorf("an allow without a change: %q", got.raw)
	}
	w.does("mapped", says(ask, "sure?"))
	if got = codex("PreToolUse", applies(patch)); got.decided() != deny || got.why() != askText {
		t.Errorf("an ask: %q", got.raw)
	}

	stop := map[string]any{"stop_hook_active": false}
	w.does("stop", `printf '%s' '{"hookSpecificOutput":{"hookEventName":"Stop","additionalContext":"water"}}'`)
	if got = codex("Stop", stop); got.Decision != "block" || got.Reason != "water" || got.Specific.Context != "" {
		t.Errorf("context of Stop: %q", got.raw)
	}
	w.does("compact", "echo no >&2; exit 2")
	got = codex("PreCompact", map[string]any{"trigger": "auto"})
	if got.Continue == nil || *got.Continue || got.StopReason != "no" || got.Decision != "" {
		t.Errorf("a blocked compaction: %q", got.raw)
	}
}

// TestRecordedEvents sends the events that the clients sent in real sessions.
func TestRecordedEvents(t *testing.T) {
	names := []string{
		"SessionStart", "SessionEnd", "UserPromptSubmit", "UserPromptExpansion", "PreToolUse", "PostToolUse",
		"PostToolUseFailure", "PermissionRequest", "Stop", "SubagentStart", "SubagentStop", "Notification",
	}
	events := map[string][]group{}
	for _, name := range names {
		events[name] = []group{on("", "all")}
	}
	w := newWorld(t, map[string]plugin{"a": hooked(t, events)})
	for client, file := range map[string]string{
		ClaudeCode: "claude-code-2.1.357.jsonl", Codex: "codex-0.180.0.jsonl",
	} {
		recorded, err := os.Open(filepath.Join("..", "..", "testdata", "clients", file))
		if err != nil {
			t.Fatal(err)
		}
		lines := bufio.NewScanner(recorded)
		lines.Buffer(nil, 1<<22)
		seen := 0
		for lines.Scan() {
			var line struct {
				Kind  string         `json:"kind"`
				Value jsontext.Value `json:"value"`
			}
			if err := json.Unmarshal(lines.Bytes(), &line); err != nil {
				t.Fatal(err)
			}
			if line.Kind != "hook" {
				continue
			}
			var value struct {
				Event map[string]any `json:"event"`
			}
			if err := json.Unmarshal(line.Value, &value); err != nil {
				t.Fatal(err)
			}
			event := value.Event
			seen++
			event["cwd"] = w.dir
			w.does("all", "")
			if got := w.ask(options{client: client}, event); got.raw != "" {
				t.Errorf("%s: %q", client, got.raw)
			}
			name, _ := event["hook_event_name"].(string)
			tool, _ := event["tool_name"].(string)
			switch {
			case client == Codex && tool == "apply_patch":
				if w.count("all") < 1 || w.got("all")["tool_name"] != "Write" && w.got("all")["tool_name"] != "Edit" {
					t.Errorf("%s: a patch: %v", name, w.got("all"))
				}
				continue
			case client == Codex && tool == "Bash" && name == "PostToolUse":
				event["tool_response"] = map[string]any{
					"stdout": event["tool_response"], "stderr": "", "interrupted": false, "isImage": false,
				}
			case strings.HasPrefix(tool, beechTools):
				if w.count("all") != 0 {
					t.Errorf("%s: a hook ran for %s", client, tool)
				}
				continue
			}
			if got := w.got("all"); w.count("all") != 1 || !reflect.DeepEqual(got, event) {
				t.Errorf("%s %s %s: %d runs, got %v, want %v", client, name, tool, w.count("all"), got, event)
			}
		}
		if err := lines.Err(); err != nil || seen < 10 {
			t.Errorf("%s: %d events, %v", client, seen, err)
		}
		if err := recorded.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
