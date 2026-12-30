package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/testrepo"
)

// shownMarket has a hook for each state that "show" knows. Claude Code has the hook entry, and Codex none.
func shownMarket(t *testing.T) (beech, dir string, claude, codex config.Profile) {
	t.Helper()
	beech, home := isolate(t)
	run := func(file, members string) string {
		return fmt.Sprintf(`{"type":"command","command":"\"${CLAUDE_PLUGIN_ROOT}/%s\""%s}`, file, members)
	}
	hooks := func(groups ...string) string { return `{"hooks":{` + strings.Join(groups, ",") + `}}` }
	install(t, testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"bed","source":"./bed"},` +
			`{"name":"shed","source":"./shed"}]}`,
		"bed/hooks/hooks.json": hooks(
			`"PreToolUse":[{"matcher":"Bash","hooks":[`+run("guard.sh", `,"if":"Bash(git push *)"`)+`]},`+
				`{"matcher":"(","hooks":[{"type":"command","command":"echo frost; echo dew"}]}]`,
			`"PostToolUse":[{"hooks":[`+run("log.sh", `,"async":true`)+`,`+run("off.sh", "")+`]}]`,
			`"PostToolUseFailure":[{"hooks":[`+run("fail.sh", "")+`]}]`,
			`"SubagentStop":[{"hooks":[{"type":"prompt","prompt":"x"}]}]`,
			`"Stop":[{"hooks":[`+run("stop.sh", "")+`]}]`,
		),
		"shed/skills/diary/SKILL.md": "---\ndescription: diary\ndisable-model-invocation: true\n---\nText.\n",
		"shed/hooks/hooks.json": hooks(
			`"PreToolUse":[{"hooks":[`+run("check.sh", "")+`]}]`,
			`"UserPromptSubmit":[{"hooks":[`+run("note.sh", "")+`]}]`,
		),
	}))
	dir = testrepo.Dir(t)
	claude = config.Profile{Client: "claude-code", Directory: folder(t, filepath.Join(home, ".claude"))}
	codex = config.Profile{Client: "codex", Directory: folder(t, filepath.Join(home, ".codex"))}
	settings := config.Config{Version: 1, Profiles: []config.Profile{claude, codex}, Rules: []config.Rule{{
		Name: "beds", Directory: dir, Packages: []string{"bed@garden", "shed@garden"},
		Off: []string{"bed@garden/hook/off.sh"},
		Required: []config.Required{
			{Hook: "bed@garden/hook/stop.sh", Events: []config.HookEvent{{Event: "Stop"}}},
			{Hook: "bed@garden/hook/gone.sh", Events: []config.HookEvent{{Event: "PreToolUse", Matcher: "Write"}}},
			// The installed hook lost this event.
			{Hook: "bed@garden/hook/guard.sh", Events: []config.HookEvent{{Event: "SubagentStop"}}},
		},
	}}}
	data, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	testrepo.Write(t, beech, map[string]string{"config.json": string(data)})
	setup, err := connect.PrepareHooks(claude)
	if err != nil {
		t.Fatal(err)
	}
	testrepo.Write(t, claude.Directory, map[string]string{"settings.json": setup.Entry})
	return beech, dir, claude, codex
}

func showJSON(t *testing.T, dir string) shown {
	t.Helper()
	output, err := plain(t, "", "show", dir, "--json")
	var result shown
	if err == nil {
		err = json.Unmarshal([]byte(output), &result)
	}
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	return result
}

func TestHookReferencesAgreeWithDependencyRemoval(t *testing.T) {
	beech := testrepo.Isolate(t)
	dir := testrepo.Dir(t)
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"m","plugins":[{"name":"top","source":"./top"},{"name":"base","source":"./base"}]}`,
		"top/.claude-plugin/plugin.json":  `{"name":"top","dependencies":["base"]}`,
		"top/hooks/hooks.json":            `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"sh \"${CLAUDE_PLUGIN_ROOT}/gate.sh\""}]}],"PostToolUse":[{"hooks":[{"type":"command","command":"sh \"${CLAUDE_PLUGIN_ROOT}/gate.sh\""}]}]}}`,
		"top/gate.sh":                     "exit 0\n",
		"base/skills/s/SKILL.md":          "Base skill.\n",
	})
	install(t, repo)
	testrepo.Write(t, beech, map[string]string{
		"config.json": `{"version":1,"roles":{"base":{"packages":["base@m"]}}}`,
	})
	const (
		file = "top@m/hook/gate.sh"
		pre  = "top@m/hook/PreToolUse:gate.sh"
		post = "top@m/hook/PostToolUse:gate.sh"
	)
	for _, step := range []struct {
		name string
		args []string
		off  []string
		on   int
	}{
		{"event selected by name", []string{"--item", pre}, []string{"--off", file}, 0},
		{"file selected with both events off", []string{"--item", file}, []string{"--off", pre, "--off", post}, 0},
		{"one event still runs", []string{"--item", file}, []string{"--off", pre}, 1},
		{"a required event still runs", []string{"--required", pre}, []string{"--off", file}, 1},
	} {
		t.Run(step.name, func(t *testing.T) {
			yes(t, append([]string{"rule", "set", "hooks", "--dir", dir}, step.args...)...)
			yes(t, append([]string{"rule", "set", "exclusions", "--dir", dir}, step.off...)...)
			view := showJSON(t, dir)
			on := 0
			for _, hook := range view.Hooks {
				if hook.Package == "top@m" && hook.State == "on" {
					on++
				}
			}
			base := slices.ContainsFunc(view.Offered, func(i shownItem) bool { return i.Package == "base@m" })
			if on != step.on || base != (step.on > 0) {
				t.Fatalf("active hooks or dependency differ from the rule: %d, base %t", on, base)
			}
			out, err := inTerminal(t, "no\n", "package", "remove", "base@m")
			if err == nil || strings.Contains(out, "which needs it") != (step.on > 0) {
				t.Fatalf("unexpected package removal response: %v\n%s", err, out)
			}
			if step.on == 0 {
				contains(t, out, "not approved")
			}
		})
	}
}

func TestShowHooks(t *testing.T) {
	_, dir, claude, codex := shownMarket(t)
	result := showJSON(t, dir)
	found := map[string]shownHook{}
	var unnamed string
	for _, hook := range result.Hooks {
		name := strings.TrimPrefix(hook.Package, "") + " " + hook.Name
		if strings.HasPrefix(hook.Name, "PreToolUse:command-") {
			name, unnamed = hook.Package+" unnamed", hook.Name
		}
		if strings.HasPrefix(hook.Name, "SubagentStop:command-") {
			name = hook.Package + " prompt"
		}
		found[name] = hook
	}
	for name, state := range map[string]string{
		"bed@garden PreToolUse:guard.sh":        "on",
		"bed@garden guard.sh":                   "missing, so Beech blocks what it guards",
		"bed@garden unnamed":                    "on",
		"bed@garden PostToolUse:log.sh":         "on",
		"bed@garden PostToolUse:off.sh":         `the rule "beds" turns it off`,
		"bed@garden prompt":                     `not supported: the type "prompt" is not supported`,
		"bed@garden Stop:stop.sh":               "on",
		"bed@garden gone.sh":                    "missing, so Beech blocks what it guards",
		"shed@garden PreToolUse:check.sh":       "on",
		"shed@garden UserPromptSubmit:note.sh":  "off by the privacy rule, unless a person can start the person-only commands of its package",
		"bed@garden PostToolUseFailure:fail.sh": "on",
	} {
		if found[name].State != state {
			t.Errorf("%s: %q, and not %q (%+v)", name, found[name].State, state, result.Hooks)
		}
	}
	guard, stop, log := found["bed@garden PreToolUse:guard.sh"], found["bed@garden Stop:stop.sh"], found["bed@garden PostToolUse:log.sh"]
	if guard.If != "Bash(git push *)" || guard.Matcher != "Bash" || guard.Type != "command" || !guard.Required ||
		!stop.Required || !log.Async || guard.Async {
		t.Errorf("%+v %+v %+v", guard, stop, log)
	}
	if odd := found["bed@garden unnamed"]; !odd.UnreadableMatcher || odd.Command != "echo frost; echo dew" ||
		guard.UnreadableMatcher || guard.Command != "" {
		t.Errorf("%+v", odd)
	}
	// Claude Code has the entry, and Codex does not.
	if want := []shownGap{{codex.ID(), "no hook entry"}}; !slices.Equal(guard.NotEnforced, want) {
		t.Errorf("%+v", guard.NotEnforced)
	}
	if want := []shownGap{{codex.ID(), "codex has no PostToolUseFailure event"}}; !slices.Equal(
		found["bed@garden PostToolUseFailure:fail.sh"].NotEnforced, want) {
		t.Errorf("%+v", found["bed@garden PostToolUseFailure:fail.sh"].NotEnforced)
	}
	if found["bed@garden PostToolUse:off.sh"].NotEnforced != nil || found["bed@garden gone.sh"].NotEnforced == nil {
		t.Errorf("only what runs or blocks is enforced: %+v", result.Hooks)
	}
	if !slices.Equal(result.CanSendData, []string{"shed@garden"}) {
		t.Errorf("%v", result.CanSendData)
	}
	states := map[string]string{}
	for _, profile := range result.Profiles {
		states[profile.ID] = profile.HookStatus
	}
	if states[claude.ID()] != connect.Present || states[codex.ID()] != connect.Missing {
		t.Errorf("%v", states)
	}

	output, err := plain(t, "", "show", dir)
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output,
		"\nhooks:\n", "  PreToolUse:guard.sh (bed@garden) on Bash if Bash(git push *), required: on; not enforced in "+codex.ID()+
			": no hook entry\n",
		unnamed+" (bed@garden) on ( [echo frost; echo dew], Beech cannot read its matcher, so it runs for each call: on",
		"PostToolUse:log.sh (bed@garden), async: Beech does not wait for it",
		"gone.sh (bed@garden) of PreToolUse on Write, required: missing, so Beech blocks what it guards",
		"note: shed@garden: Hooks and tools of this package can send data.",
		"    hooks: present\n", "    last hook run: never seen",
	)
	// A directory without a rule names no hook.
	output, err = plain(t, "", "show", t.TempDir())
	if err != nil || strings.Contains(output, "hooks:\n") || strings.Contains(output, "guard.sh") {
		t.Errorf("%v: %s", err, output)
	}

	// Another role in the entry is "different".
	other := claude
	other.Role = "sowing"
	setup, err := connect.PrepareHooks(other)
	if err != nil {
		t.Fatal(err)
	}
	testrepo.Write(t, claude.Directory, map[string]string{"settings.json": setup.Entry})
	for _, hook := range showJSON(t, dir).Hooks {
		if hook.Name == "PreToolUse:guard.sh" && (len(hook.NotEnforced) != 2 ||
			hook.NotEnforced[0].Reason != "the hook entry differs in: the role") {
			t.Errorf("%+v", hook.NotEnforced)
		}
	}
}

func TestLastHookRun(t *testing.T) {
	beech, dir, claude, _ := shownMarket(t)
	// run sends one event to the entry of the profile and returns the answer.
	run := func(event string, args ...string) string {
		t.Helper()
		started := command(t, append([]string{"hook", "claude-code", "--profile", claude.ID()}, args...)...)
		started.Dir = dir
		started.Stdin = strings.NewReader(fmt.Sprintf(
			`{"hook_event_name":%q,"session_id":"s","cwd":%q,"tool_name":"Bash","tool_input":{"command":"git push"}}`,
			event, dir))
		out, err := started.Output()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return string(out)
	}
	last := func() *connect.HookRun {
		t.Helper()
		for _, profile := range showJSON(t, dir).Profiles {
			if profile.ID == claude.ID() {
				return profile.LastHook
			}
		}
		t.Fatal("no profile")
		return nil
	}

	// "--catalog" is no run of a hook.
	run("SessionStart", "--catalog")
	if got := last(); got != nil {
		t.Fatalf("%+v", got)
	}
	// The scripts of the package are not there, so its hooks fail.
	failing := run("PreToolUse")
	got := last()
	if got == nil || got.Event != "PreToolUse" || got.Failure == nil || got.Failure.Package != "shed@garden" ||
		!strings.HasPrefix(got.Failure.Hook, "PreToolUse:") || got.Failure.Reason == "" || got.Time.IsZero() {
		t.Fatalf("%+v", got)
	}
	// A run without a failure keeps the last one.
	run("Notification")
	after := last()
	if after.Event != "Notification" || after.Failure == nil || *after.Failure != *got.Failure {
		t.Errorf("%+v", after)
	}
	output, err := plain(t, "", "show", dir)
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "    last hook run: ", ", Notification\n", "    last hook failure: ",
		"of shed@garden: "+got.Failure.Reason)

	for _, path := range []string{beech, filepath.Join(beech, "seen")} {
		if err := os.Chmod(path, 0o500); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		for _, path := range []string{beech, filepath.Join(beech, "seen")} {
			if err := os.Chmod(path, 0o700); err != nil {
				t.Error(err)
			}
		}
	}()
	if answer := run("PreToolUse"); answer != failing || answer == "" {
		t.Errorf("a home that cannot be written changes the answer: %q and %q", answer, failing)
	}
	if again := last(); again.Event != "Notification" {
		t.Errorf("%+v", again)
	}
}

// printedHooks is the hook entry of what "connect" printed.
func printedHooks(t *testing.T, client, output string) map[string]any {
	t.Helper()
	_, text, found := strings.Cut(output, "keep the hooks that the file already has:\n\n")
	if !found {
		t.Fatalf("no hook entry:\n%s", output)
	}
	text, _, _ = strings.Cut(text, "\n\n")
	var document map[string]any
	var err error
	if client == "codex" {
		err = toml.Unmarshal([]byte(text), &document)
	} else {
		err = json.Unmarshal([]byte(text), &document)
	}
	if err != nil {
		t.Fatalf("%v:\n%s", err, text)
	}
	events, _ := document["hooks"].(map[string]any)
	return events
}

func TestConnectPrintsTheHookEntry(t *testing.T) {
	beech, home := isolate(t)
	folder(t, filepath.Join(home, ".claude"))
	folder(t, filepath.Join(home, ".codex"))
	for client, want := range map[string]struct {
		has, lacks []string
		events     int
	}{
		"claude-code": {[]string{"settings.json", "Hooks are optional"}, []string{"Warning", "/hooks"}, 30},
		"codex":       {[]string{"config.toml", "Open /hooks in Codex and trust each entry"}, []string{"Warning"}, 11},
	} {
		// The test has no terminal, so the entries are printed and nothing is remembered.
		output, _ := plain(t, "", "connect", client)
		contains(t, output, want.has...)
		lacks(t, output, want.lacks...)
		if events := printedHooks(t, client, output); len(events) != want.events {
			t.Errorf("%s: %d events", client, len(events))
		}
	}
	output, _ := plain(t, "", "connect", "claude-code", "--ask", "--mcp-from-host")
	contains(t, output, "there is no MCP entry to add", " --ask", "Warning: with --ask")
	printedHooks(t, "claude-code", output)

	output, err := plain(t, "", "connect", "codex", "--ask")
	if err == nil || !strings.Contains(output, `Codex continues with the call after an "ask"`) ||
		strings.Contains(output, "[[hooks.") {
		t.Errorf("%v: %s", err, output)
	}
	profile := config.Profile{Client: "codex", Directory: filepath.Join(home, ".codex"), Ask: true}
	settings := config.Config{Version: 1, Profiles: []config.Profile{profile}}
	if err := settings.Validate(); err == nil || !strings.Contains(err.Error(), "profiles[0].ask") {
		t.Errorf("%v", err)
	}
	if got := testrepo.Read(t, filepath.Join(beech, "config.json")); got != "" {
		t.Errorf("%s", got)
	}
}

func TestPreviewOfHooks(t *testing.T) {
	testrepo.Isolate(t)
	group := func(name, declaration string) pkgformat.Component {
		return pkgformat.Component{Kind: "hook", Name: name, File: "hooks/hooks.json", Declaration: jsontext.Value(declaration)}
	}
	pkg := pkgformat.Package{Name: "shed", Version: "1", Components: []pkgformat.Component{
		group("PreToolUse Bash", `{"matcher":"Bash","hooks":[`+
			`{"type":"command","command":"sh guard.sh","timeout":5,"if":"Bash(git *)"},`+
			`{"type":"command","command":"${CLAUDE_PLUGIN_ROOT}/x","args":["a b"],"onFailure":"block"}]}`),
		group("Stop", `{"hooks":[{"type":"command","command":"echo \u001b[2J","asyncRewake":true},`+
			`{"type":"prompt","prompt":"x"}]}`),
		group("SessionStart", `{"hooks":[]}`),
	}, Items: []pkgformat.Item{{Kind: "skill", Name: "diary", PersonOnly: true}}}
	preview := func() string {
		var out strings.Builder
		describePackage(&out, "m", pkg)
		return out.String()
	}
	got := preview()
	for _, want := range []string{
		"  can run: hook PreToolUse:command-", " on Bash: sh guard.sh [only if Bash(git *); timeout 5 s]\n",
		": '${CLAUDE_PLUGIN_ROOT}/x' 'a b' [blocks when it fails]\n",
		`: echo \x1b[2J [async: Beech does not wait for it`,
		"  not supported: hook Stop:command-", `(the type "prompt" is not supported)`,
		`  not supported: hook SessionStart (hooks/hooks.json): {"hooks":[]}`,
		"  Hooks and tools of this package can send data.\n",
		"or when a rule names them: Stop:command-",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q:\n%s", want, got)
		}
	}
	// A hook that can stop a call runs, so the list does not name it.
	_, withheld, _ := strings.Cut(got, "unless a rule names them: ")
	if withheld, _, _ = strings.Cut(withheld, "\n"); strings.Contains(withheld, "PreToolUse") {
		t.Errorf("%q", withheld)
	}
	// Without an item that only a person runs, the package has no such note.
	pkg.Items[0].PersonOnly = false
	if got := preview(); strings.Contains(got, sendsData) || strings.Contains(got, "only where a person can start") {
		t.Errorf("%s", got)
	}
}
