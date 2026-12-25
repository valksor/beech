package hooks

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/store"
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

	// The client first, and then both at the same time.
	w.does("guard", `sleep 0.2; echo frost >&2; exit 2`)
	for i, together := range []bool{false, true} {
		members["tool_use_id"] = fmt.Sprintf("t-%d", 10+i)
		input, err := json.Marshal(w.event("PreToolUse", members), json.Deterministic(true))
		if err != nil {
			t.Fatal(err)
		}
		var client []byte
		var host HostAnswer
		var clientErr, hostErr error
		asClient := func() {
			client, clientErr = Run(context.Background(), Request{
				Client: Codex, Caller: w.holding(handle), Env: w.env, Input: input,
				Clean: func(text string) string { return text },
			})
		}
		asHost := func() { host, hostErr = w.sends(context.Background(), handle, "PreToolUse", members) }
		before := w.count("guard")
		if together {
			var both sync.WaitGroup
			both.Go(asClient)
			both.Go(asHost)
			both.Wait()
		} else {
			asClient()
			asHost()
		}
		if clientErr != nil || hostErr != nil {
			t.Fatal(clientErr, hostErr)
		}
		if !strings.Contains(string(client), `"deny"`) || host.Decision != deny || w.count("guard") != before+1 {
			t.Errorf("together %v: %q and %+v after %d runs", together, client, host, w.count("guard")-before)
		}
	}
}

// A hook of a profile of Claude Code also finds the plugins that Claude Code itself loads in its project.
func TestNativePluginsOfTheProfile(t *testing.T) {
	list := hooked(t, map[string][]group{"PreToolUse": {on("", "list")}})
	w := newWorld(t, map[string]plugin{"seeds": list})
	w.does("list", `cp "$CLAUDE_CONFIG_DIR/plugins/installed_plugins.json" "$CLAUDE_PROJECT_DIR/installed"`)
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
		event := w.event("PreToolUse", bash("ls"))
		event["cwd"] = directory
		input, err := json.Marshal(event, json.Deterministic(true))
		if err != nil {
			t.Error(err)
			return nil
		}
		client := []string{"HOME=" + w.home, "PATH=" + os.Getenv("PATH")}
		if _, err := Run(context.Background(), Request{
			Client: ClaudeCode, Input: input, Env: client, Clean: func(text string) string { return text },
			Caller: catalog.Caller{Dir: directory, Role: scope.DefaultRole, Profile: id},
		}); err != nil {
			t.Error(err)
			return nil
		}
		var found struct {
			Plugins map[string]any `json:"plugins"`
		}
		if err := json.Unmarshal([]byte(testrepo.Read(t, filepath.Join(directory, "installed"))), &found); err != nil {
			t.Error(err)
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

	// At the same time: each hook waits until both have started, and then reads its list.
	w.does("list", `echo >"$HOME/started.$$"
while [ "$(ls "$HOME"/started.* | wc -l)" -lt 2 ]; do sleep 0.01; done
cp "$CLAUDE_CONFIG_DIR/plugins/installed_plugins.json" "$CLAUDE_PROJECT_DIR/installed"`)
	var both sync.WaitGroup
	for directory, own := range map[string]string{w.dir: "here@shed", other: "there@shed"} {
		if err := os.Remove(filepath.Join(directory, "installed")); err != nil {
			t.Fatal(err)
		}
		both.Go(func() {
			want := []string{own, key("seeds")}
			slices.Sort(want)
			if got := sees(directory, profile.ID()); !slices.Equal(got, want) {
				t.Errorf("at the same time: %v, want %v", got, want)
			}
		})
	}
	both.Wait()
}

// A hook of the project is confined in a session that requires the sandbox, and above its maximum it does not start.
func TestProjectHookWithARequiredSandbox(t *testing.T) {
	if err := sandbox.Available(); err != nil {
		t.Skip(err)
	}
	w := newWorld(t, nil)
	outside := testrepo.Dir(t)
	planted := filepath.Join(outside, "planted")
	w.settings(w.dir, "settings.json", `echo x >>"$HOME/guard.count"; echo x >"`+planted+`" 2>/dev/null; true`)
	// A confined hook has a private HOME.
	private := filepath.Join(store.ProjectSandboxDir(w.beech, w.dir), "home", "guard.count")
	grant := config.Grant{Write: []string{outside}}
	granted := config.Project{Directory: w.dir, Hooks: config.HooksOn, Sandbox: true, Grant: &grant}
	plain := config.Project{Directory: w.dir, Hooks: config.HooksOn}
	members := map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "ls"}}
	for name, test := range map[string]struct {
		project       config.Project
		session       session.Session
		ran, confined bool
		wrote         bool
	}{
		"not required":             {project: plain, ran: true, wrote: true},
		"required":                 {project: plain, session: session.Session{Sandbox: session.Required}, ran: true, confined: true},
		"a grant above":            {project: granted, session: session.Session{Sandbox: session.Required}},
		"a grant within":           {project: granted, session: session.Session{Sandbox: session.Required, MaxGrants: grant}, ran: true, confined: true, wrote: true},
		"required, its own switch": {project: config.Project{Directory: w.dir, Hooks: config.HooksOn, Sandbox: true}, session: session.Session{Sandbox: session.Required}, ran: true, confined: true},
	} {
		w.configure(config.Config{Projects: []config.Project{test.project}})
		w.does("guard", "")
		for _, file := range []string{planted, private} {
			if err := os.RemoveAll(file); err != nil {
				t.Fatal(err)
			}
		}
		test.session.Client = Codex
		handle, _ := w.stored(test.session)
		got := w.host(handle, "PreToolUse", members)
		inHome, inPrivate := w.count("guard"), strings.Count(testrepo.Read(t, private), "x")
		if (inHome+inPrivate == 1) != test.ran || (inPrivate == 1) != test.confined ||
			(testrepo.Read(t, planted) != "") != test.wrote || (got.Hooks[0].Result == failed) == test.ran {
			t.Errorf("%s: %d runs in HOME, %d confined, wrote %q: %+v",
				name, inHome, inPrivate, testrepo.Read(t, planted), got)
		}
	}
}
