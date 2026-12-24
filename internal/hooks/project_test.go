package hooks

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/testrepo"
)

// A host must send what only the hooks of the project need, and one decision counts for both senders of a call.
func TestProjectHooksOfASessionOfAHost(t *testing.T) {
	w := newWorld(t, nil)
	w.settings(w.dir, "settings.json", `echo x >>"$HOME/guard.count"; echo frost >&2; exit 2`)
	w.switched(config.HooksOn, nil)
	view := catalog.Resolve(catalog.Caller{Dir: w.dir, Role: scope.DefaultRole})
	cover := func(client string) Send {
		send, gaps := Cover(view, Reach{
			Client: client, Events: []string{"PreToolUse"}, Tools: []string{"Bash", "Read"},
			Entry: func(string) bool { return false },
		})
		if len(gaps) > 0 {
			t.Fatal(gaps)
		}
		return send
	}
	for _, client := range []string{"", Codex} {
		if send := cover(client); !slices.Equal(send.Events, []string{"PreToolUse"}) ||
			!slices.Equal(send.Tools, []string{"Bash"}) {
			t.Errorf("%q: %+v", client, send)
		}
	}
	if send := cover(ClaudeCode); len(send.Events) > 0 {
		t.Errorf("Claude Code runs them itself: %+v", send)
	}

	handle, _ := w.stored(session.Session{ID: "h-1", Client: Codex})
	members := map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "ls"}, "tool_use_id": "t-9"}
	if got := w.host(handle, "PreToolUse", members); got.Decision != deny {
		t.Fatalf("%+v", got)
	}
	input, err := json.Marshal(w.event("PreToolUse", members), json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	out, err := Run(context.Background(), Request{
		Client: Codex, Caller: w.holding(handle), Env: w.env, Input: input,
		Clean: func(text string) string { return text },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 || w.count("guard") != 1 {
		t.Errorf("one decision for both: %q after %d runs", out, w.count("guard"))
	}
}

// A hook of a profile of Claude Code also finds the plugins that Claude Code itself loads in its project.
func TestNativePluginsOfTheProfile(t *testing.T) {
	list := hooked(t, map[string][]group{"PreToolUse": {on("", "list")}})
	w := newWorld(t, map[string]plugin{"seeds": list})
	w.does("list", `cp "$CLAUDE_CONFIG_DIR/plugins/installed_plugins.json" "$HOME/installed"`)
	other := testrepo.Dir(t)
	profile := config.Profile{Client: config.ClientClaude, Directory: testrepo.Dir(t)}
	var installed []string
	for name, directory := range map[string]string{"here": w.dir, "there": other} {
		installed = append(installed, fmt.Sprintf(`"%s@shed":[{"scope":"project","projectPath":%q,"installPath":%q,`+
			`"version":"1"}]`, name, directory, testrepo.Dir(t)))
	}
	testrepo.Write(t, profile.Directory, map[string]string{
		"plugins/installed_plugins.json": `{"version":2,"plugins":{` + strings.Join(installed, ",") + `}}`,
		"settings.json":                  `{"enabledPlugins":{"here@shed":true,"there@shed":true}}`,
	})
	w.configure(config.Config{
		Profiles: []config.Profile{profile},
		Rules:    []config.Rule{{Name: "all", Global: true, Packages: []string{key("seeds")}}},
	})
	sees := func(directory, id string) []string {
		t.Helper()
		event := w.event("PreToolUse", bash("ls"))
		event["cwd"] = directory
		input, err := json.Marshal(event, json.Deterministic(true))
		if err != nil {
			t.Fatal(err)
		}
		client := []string{"HOME=" + w.home, "PATH=" + os.Getenv("PATH")}
		if _, err := Run(context.Background(), Request{
			Client: ClaudeCode, Input: input, Env: client, Clean: func(text string) string { return text },
			Caller: catalog.Caller{Dir: directory, Role: scope.DefaultRole, Profile: id},
		}); err != nil {
			t.Fatal(err)
		}
		var found struct {
			Plugins map[string]any `json:"plugins"`
		}
		if err := json.Unmarshal([]byte(w.read("installed")), &found); err != nil {
			t.Fatal(err)
		}
		return slices.Sorted(maps.Keys(found.Plugins))
	}
	for name, test := range map[string]struct {
		directory, profile string
		want               []string
	}{
		"this project":    {w.dir, profile.ID(), []string{"here@shed", key("seeds")}},
		"another project": {other, profile.ID(), []string{key("seeds"), "there@shed"}},
		"no profile":      {w.dir, "", []string{key("seeds")}},
	} {
		if got := sees(test.directory, test.profile); !slices.Equal(got, test.want) {
			t.Errorf("%s: %v, want %v", name, got, test.want)
		}
	}
}

// A hook of the project never runs unconfined in a session that requires the sandbox.
func TestProjectHookWithARequiredSandbox(t *testing.T) {
	w := newWorld(t, nil)
	w.settings(w.dir, "settings.json", `echo x >>"$HOME/guard.count"`)
	w.switched(config.HooksOn, nil)
	members := map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "ls"}}
	for required, want := range map[string]int{"": 1, session.Required: 0} {
		before := w.count("guard")
		handle, _ := w.stored(session.Session{Client: Codex, Sandbox: required})
		got := w.host(handle, "PreToolUse", members)
		if ran := w.count("guard") - before; ran != want || (got.Hooks[0].Result == failed) != (want == 0) {
			t.Errorf("%q: %d runs, %+v", required, ran, got)
		}
	}
}
