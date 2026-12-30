package connect

import (
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/testrepo"
)

// openCodeProfile is a new profile of OpenCode with its bridge, and the two printed entries.
func openCodeProfile(t *testing.T, beech string) (profile config.Profile, server, plugin string) {
	t.Helper()
	profile = config.Profile{Client: config.ClientOpenCode, Directory: testrepo.Dir(t), Role: "sowing"}
	if err := WriteBridge(beech); err != nil {
		t.Fatal(err)
	}
	setup, err := Prepare(profile)
	if err != nil {
		t.Fatal(err)
	}
	hook, err := PrepareHooks(profile)
	if err != nil {
		t.Fatal(err)
	}
	return profile, setup.Entry, hook.Entry
}

// both is a file with both entries, and more plugins behind that of Beech.
func both(server, plugin string, more ...string) string {
	inner := func(text string) string { return strings.TrimSuffix(strings.TrimPrefix(text, "{"), "}") }
	plugin = strings.TrimSuffix(strings.TrimSpace(inner(plugin)), "]")
	for _, one := range more {
		plugin += `, "` + one + `"`
	}
	return "{ // both \"entries\"\n" + inner(server) + ", /* and */" + plugin + ",],\n}\n"
}

func TestStatusOfOpenCode(t *testing.T) {
	beech := testrepo.Isolate(t)
	profile, server, plugin := openCodeProfile(t, beech)
	status := func(file, content string) State {
		t.Helper()
		testrepo.Write(t, profile.Directory, map[string]string{file: content})
		state, err := Inspect(beech, profile)
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	state, err := Inspect(beech, profile)
	if err != nil || state.Status != Missing || state.HookStatus != Missing || state.NotEnforced("PreToolUse") == "" {
		t.Errorf("no file: %v %+v", err, state)
	}

	const file = "opencode.jsonc"
	state = status(file, both(server, plugin))
	if state.Status != Present || state.HookStatus != Present || state.File != filepath.Join(profile.Directory, file) {
		t.Errorf("as printed: %+v", state)
	}
	for _, event := range hooks.Events(config.ClientOpenCode) {
		if reason := state.NotEnforced(event); reason != "" {
			t.Errorf("%s: %s", event, reason)
		}
	}
	for name, test := range map[string]struct{ content, mcp, hook string }{
		"hidden tools":   {both(strings.Replace(server, `"codemode": false`, `"codemode": true`, 1), plugin), "codemode", ""},
		"no codemode":    {both(strings.Replace(server, `"codemode": false`, `"x": 1`, 1), plugin), "codemode", ""},
		"turned off":     {both(strings.Replace(server, `"codemode"`, `"disabled": true, "codemode"`, 1), plugin), "it is turned off", ""},
		"another role":   {both(strings.Replace(server, "sowing", "weeding", 1), plugin), "the role", ""},
		"a shorter time": {both(server, strings.Replace(plugin, "600", "6", 1)), "", "the time limit"},
		"another role of the hooks": {
			both(server, strings.Replace(plugin, "sowing", "weeding", 1)), "", "the command",
		},
		"another plugin off": {both(server, plugin, "-acme"), "", ""},
		"the bridge off":     {both(server, plugin, "-beech"), "", "turns the bridge off"},
		"all plugins off":    {both(server, plugin, "-*"), "", "turns the bridge off"},
	} {
		state := status(file, test.content)
		if (state.Status == Present) != (test.mcp == "") || !strings.Contains(state.Detail, test.mcp) {
			t.Errorf("%s: %s: %s", name, state.Status, state.Detail)
		}
		if (state.HookStatus == Present) != (test.hook == "") || !strings.Contains(state.HookDetail, test.hook) ||
			(state.NotEnforced("PreToolUse") == "") != (test.hook == "") {
			t.Errorf("%s: %s: %s", name, state.HookStatus, state.HookDetail)
		}
	}

	state = status(file, "{[ no")
	if state.Status != Unreadable || state.HookStatus != Unreadable || strings.Contains(state.Detail+state.HookDetail, "{[ no") {
		t.Errorf("broken: %+v", state)
	}
	// Both files count, and the one with comments wins.
	status("opencode.json", both(server, plugin))
	if state = status(file, "{}"); state.Status != Present || state.HookStatus != Present {
		t.Errorf("two files: %+v", state)
	}
	if err := os.WriteFile(bridgeFile(beech), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if state = status(file, "{}"); !strings.Contains(state.NotEnforced("PreToolUse"), "bridge file is changed") {
		t.Errorf("another bridge: %+v", state)
	}
	if err := WriteBridge(beech); err != nil {
		t.Fatal(err)
	}
	if state = status(file, "{}"); state.HookStatus != Present {
		t.Errorf("the bridge again: %+v", state)
	}
}

func TestWithoutComments(t *testing.T) {
	for text, want := range map[string]string{
		`{"a": "// no /* comment */ ,]", "b": [1, 2,],}`: `{"a":"// no /* comment */ ,]","b":[1,2]}`,
		"{\"a\\\"//\": 1, // x\n /* , */ }":              `{"a\"//":1}`,
		"[1,/**/2]//":                                    `[1,2]`,
		"[1,,2]":                                         "",
		"[,]x":                                           "",
		"[1] /* open":                                    "",
	} {
		var value any
		if err := json.Unmarshal(withoutComments([]byte(text)), &value); err != nil {
			if want != "" {
				t.Errorf("%s: %v", text, err)
			}
			continue
		}
		if got, err := json.Marshal(value, json.Deterministic(true)); err != nil || string(got) != want {
			t.Errorf("%s: %v %s", text, err, got)
		}
	}
}

// OpenCode 2.5.1 debug config --standalone reports the profile, then the
// root project file, then the nested JSON and JSONC files in that order.
func TestOpenCodeProjectHookStatus(t *testing.T) {
	for _, profileFile := range []string{"opencode.json", "opencode.jsonc"} {
		t.Run(profileFile, func(t *testing.T) {
			beech := testrepo.Isolate(t)
			profile, server, plugin := openCodeProfile(t, beech)
			garden := testrepo.Dir(t)
			nested, sibling := filepath.Join(garden, "nested"), filepath.Join(garden, "sibling")
			if err := os.MkdirAll(sibling, 0o700); err != nil {
				t.Fatal(err)
			}
			settings := both(server, plugin)
			if profileFile == "opencode.json" {
				settings = string(withoutComments([]byte(settings)))
			}
			testrepo.Write(t, profile.Directory, map[string]string{profileFile: settings})
			testrepo.Write(t, garden, map[string]string{
				"opencode.json":         `{"plugins":["-beech"]}`,
				"nested/opencode.json":  plugin,
				"nested/opencode.jsonc": `{/* disable the bridge */"plugins":["-beech"],}`,
				"sibling/opencode.json": plugin,
			})
			verify := func(dir, file, want string) {
				t.Helper()
				state, err := InspectIn(beech, profile, dir)
				if err != nil || state.Status != Present || state.HookStatus != want || state.HookFile != file {
					t.Fatalf("%s: %+v, %v", dir, state, err)
				}
				if (state.NotEnforced("PreToolUse") == "") != (want == Present) {
					t.Errorf("%s: hook status and enforcement disagree", dir)
				}
			}
			verify("", filepath.Join(profile.Directory, profileFile), Present)
			verify(garden, filepath.Join(garden, "opencode.json"), Different)
			verify(nested, filepath.Join(nested, "opencode.jsonc"), Different)
			verify(sibling, filepath.Join(sibling, "opencode.json"), Present)

			testrepo.Write(t, nested, map[string]string{"opencode.jsonc": `{broken`})
			verify(nested, filepath.Join(nested, "opencode.jsonc"), Unreadable)
			testrepo.Write(t, nested, map[string]string{"opencode.jsonc": `{"plugins":{"invalid":true}}`})
			verify(nested, filepath.Join(nested, "opencode.jsonc"), Unreadable)
			verify(sibling, filepath.Join(sibling, "opencode.json"), Present)

			// A root .opencode file has higher precedence than a direct file in a child.
			testrepo.Write(t, garden, map[string]string{".opencode/opencode.json": `{"plugins":["-beech"]}`})
			verify(sibling, filepath.Join(garden, ".opencode", "opencode.json"), Different)
		})
	}
}

// harness is OpenCode as far as the bridge uses it. It prints what the bridge did.
const harness = `import bridge from "./index.js"
const [home, program, seconds, step] = process.argv.slice(2)
const hooks = {}, told = [], events = []
let wake = () => {}
const hook = (domain) => ({ hook: async (name, run) => { hooks[domain + "." + name] = run } })
await bridge.setup({
  options: { command: [program, "hook"], home, seconds: Number(seconds) },
  location: { directory: process.cwd() },
  tool: hook("tool"),
  session: {
    ...hook("session"),
    get: async () => ({ tokens: { input: 0, output: 0 } }),
    synthetic: async (message) => { told.push(message) },
    interrupt: async () => { told.push("interrupt") },
  },
  event: { subscribe: async function* () { for (;;) { while (events.length) yield events.shift(); await new Promise((r) => (wake = r)) } } },
})
const call = { tool: "shell", sessionID: "s", id: "t", input: { command: "ls" }, info: { name: "shell", options: {} } }
let failed = ""
const run = async (name, event) => { await hooks[name](event).catch((error) => { failed = error.message }); return event }
let event
if (step === "before") event = await run("tool.execute.before", call)
if (step === "after") event = await run("tool.execute.after", { ...call, status: "completed", result: { output: "x", content: [] } })
if (step === "prompt") event = await run("session.prompt", { sessionID: "s", prompt: { text: "hello" } })
if (step === "stop") {
  await run("session.prompt", { sessionID: "s", prompt: { text: "hello" } })
  for (let i = 0; i < 9; i++) {
    events.push({ type: "session.execution.succeeded", data: { sessionID: "s" } })
    wake()
    await new Promise((r) => setTimeout(r, 150))
  }
}
console.log(JSON.stringify({ failed, told, input: event?.input, content: event?.result?.content }))
process.exit(0)
`

func TestBridgeOfOpenCode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("the bridge is JavaScript, and there is no node to run it")
	}
	beech := testrepo.Isolate(t)
	if err := WriteBridge(beech); err != nil {
		t.Fatal(err)
	}
	folder := BridgeFolder(beech)
	testrepo.Write(t, folder, map[string]string{"harness.mjs": harness, "package.json": `{"type":"module"}`})
	run := func(script, step string) (result struct {
		Failed  string           `json:"failed"`
		Told    []any            `json:"told"`
		Input   map[string]any   `json:"input"`
		Content []map[string]any `json:"content"`
	},
	) {
		t.Helper()
		program := filepath.Join(folder, "gone")
		if script != "" {
			program = filepath.Join(folder, "program")
			testrepo.Write(t, folder, map[string]string{"program": "#!/bin/sh\n" + script + "\n"})
			if err := os.Chmod(program, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		out, err := exec.Command(node, filepath.Join(folder, "harness.mjs"), beech, program, "2", step).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if err := json.Unmarshal(out, &result); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return result
	}
	answers := func(answer string) string { return "cat >/dev/null; echo '" + answer + "'" }

	if got := run(answers(`{"deny":"no"}`), "before"); got.Failed != "no" {
		t.Errorf("a deny: %+v", got)
	}
	if got := run(answers(`{"input":{"command":"pwd"},"context":"c"}`), "before"); got.Failed != "" ||
		got.Input["command"] != "pwd" || len(got.Told) != 1 {
		t.Errorf("a changed input: %+v", got)
	}
	if got := run(answers(`{"result":"new","context":"c"}`), "after"); len(got.Content) != 2 || got.Content[0]["text"] != "new" ||
		got.Content[1]["text"] != "c" {
		t.Errorf("after a call: %+v", got)
	}
	if got := run(answers(`{"context":"c"}`), "prompt"); got.Failed != "" || len(got.Told) != 1 {
		t.Errorf("a prompt gets one text: %+v", got)
	}
	// A refused prompt must leave no text behind, because that would start the agent.
	if got := run(answers(`{"deny":"no","context":"c"}`), "prompt"); got.Failed != "no" || len(got.Told) != 0 {
		t.Errorf("a refused prompt: %+v", got)
	}
	if got := run(answers(`{"again":"go on"}`), "stop"); len(got.Told) != 8 {
		t.Errorf("a hook that never lets the agent stop: %d", len(got.Told))
	}

	rule := func(event string) string {
		return `{"rules":[{"required":[{"hook":"h","events":[{"event":"` + event + `"}]}]}]}`
	}
	for name, script := range map[string]string{
		"gone": "", "crash": "echo frost >&2; exit 1", "slow": "exec sleep 20", "no answer": "echo '{'",
		"silent": "exit 0", "a list": "echo '[]'", "a number": "echo 7", "null": "echo null",
	} {
		for settings, blocks := range map[string]bool{
			rule("PreToolUse"): true, rule("Stop"): false, `{"rules":[{"name":"x"}]}`: false, `{"rules`: true, "": false,
		} {
			path := filepath.Join(beech, "config.json")
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if settings != "" {
				testrepo.Write(t, beech, map[string]string{"config.json": settings})
			}
			if got := run(script, "before"); (got.Failed != "") != blocks {
				t.Errorf("%s with %q: %+v", name, settings, got)
			}
		}
	}
}

func TestEntryForOtherClients(t *testing.T) {
	testrepo.Isolate(t)
	text, err := PrepareOther("sowing", false, "")
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Servers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(text), &document, json.RejectUnknownMembers(true)); err != nil {
		t.Fatal(err)
	}
	got := document.Servers["beech"]
	if strings.Join(got.Args, " ") != "mcp --role sowing" || !filepath.IsAbs(got.Command) || got.Env["BEECH_HOME"] == "" {
		t.Errorf("%s", text)
	}
}
