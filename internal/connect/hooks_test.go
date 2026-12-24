package connect

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/testrepo"
)

// entryFile is the hook entry that "connect" prints for the profile, in the form of the file.
func entryFile(t *testing.T, profile config.Profile, file string) string {
	t.Helper()
	setup, err := PrepareHooks(profile)
	if err != nil {
		t.Fatal(err)
	}
	if profile.Client != config.ClientCodex || filepath.Base(file) == "config.toml" {
		return setup.Entry
	}
	// hooks.json of Codex has the form of the settings of Claude Code.
	var document map[string]any
	if err := toml.Unmarshal([]byte(setup.Entry), &document); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(document, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPrintedEntryHasEachEventOnce(t *testing.T) {
	testrepo.Isolate(t)
	for _, client := range []string{config.ClientClaude, config.ClientCodex} {
		profile := config.Profile{Client: client, Directory: testrepo.Dir(t), Role: "sowing"}
		setup, err := PrepareHooks(profile)
		if err != nil {
			t.Fatal(err)
		}
		var document struct {
			Hooks map[string][]struct {
				Hooks []struct {
					Type    string `json:"type" toml:"type"`
					Command string `json:"command" toml:"command"`
					Timeout int    `json:"timeout" toml:"timeout"`
					Limit   int    `json:"additionalContextLimit" toml:"additionalContextLimit"`
				} `json:"hooks" toml:"hooks"`
			} `json:"hooks" toml:"hooks"`
		}
		if client == config.ClientCodex {
			read, err := toml.Decode(setup.Entry, &document)
			if err != nil || len(read.Undecoded()) > 0 {
				t.Fatalf("%v %v:\n%s", err, read.Undecoded(), setup.Entry)
			}
		} else if err := json.Unmarshal([]byte(setup.Entry), &document, json.RejectUnknownMembers(true)); err != nil {
			t.Fatalf("%v:\n%s", err, setup.Entry)
		}
		events := hooks.Events(client)
		if len(document.Hooks) != len(events) {
			t.Errorf("%s: %d events, and not %d", client, len(document.Hooks), len(events))
		}
		var command string
		for _, event := range events {
			groups := document.Hooks[event]
			if len(groups) != 1 {
				t.Errorf("%s %s: %d groups", client, event, len(groups))
				continue
			}
			handlers := groups[0].Hooks
			if command == "" {
				command = handlers[0].Command
			}
			want := 1
			if event == "SessionStart" {
				want = 2
			}
			limit := int(hooks.Limits(client, event).Entry.Seconds())
			if len(handlers) != want || handlers[0].Command != command || handlers[0].Timeout != limit ||
				handlers[0].Type != "command" || handlers[0].Limit != 0 {
				t.Errorf("%s %s: %+v", client, event, handlers)
			}
			if want == 2 {
				list := handlers[1]
				context := 0
				if client == config.ClientCodex {
					context = 10000
				}
				if list.Command != command+" --catalog" || list.Timeout != limit || list.Limit != context {
					t.Errorf("%s: the list of skills: %+v", client, list)
				}
			}
		}
		if !strings.Contains(command, " hook "+client+" --profile "+profile.ID()+" --role sowing") ||
			strings.Contains(command, "--ask") {
			t.Errorf("%s: %s", client, command)
		}
	}
	asking := config.Profile{Client: config.ClientClaude, Directory: testrepo.Dir(t), Ask: true}
	setup, err := PrepareHooks(asking)
	if err != nil || !strings.Contains(setup.Entry, " --ask") || !strings.Contains(setup.Entry, "BEECH_HOME=") {
		t.Errorf("%v: %s", err, setup.Entry)
	}
}

func TestHookStatus(t *testing.T) {
	beech := testrepo.Isolate(t)
	for name, test := range map[string]struct{ client, file string }{
		"claude":            {config.ClientClaude, "settings.json"},
		"codex config.toml": {config.ClientCodex, "config.toml"},
		"codex hooks.json":  {config.ClientCodex, "hooks.json"},
	} {
		profile := config.Profile{Client: test.client, Directory: testrepo.Dir(t)}
		file := filepath.Join(profile.Directory, test.file)
		write := func(content string) {
			testrepo.Write(t, profile.Directory, map[string]string{test.file: content})
		}
		check := func(label, status string, detail ...string) State {
			t.Helper()
			state, err := Inspect(beech, profile)
			if err != nil {
				t.Fatalf("%s %s: %v", name, label, err)
			}
			if state.HookStatus != status {
				t.Errorf("%s %s: %s: %s", name, label, state.HookStatus, state.HookDetail)
			}
			for _, want := range detail {
				if !strings.Contains(state.HookDetail, want) {
					t.Errorf("%s %s: no %q: %s", name, label, want, state.HookDetail)
				}
			}
			return state
		}

		if state := check("no file", Missing); state.NotEnforced("Stop") != "no hook entry" {
			t.Errorf("%s: %q", name, state.NotEnforced("Stop"))
		}
		entry := entryFile(t, profile, file)
		write(entry)
		state := check("as printed", Present)
		for _, event := range hooks.Events(test.client) {
			if reason := state.NotEnforced(event); reason != "" {
				t.Errorf("%s: %s is not enforced: %s", name, event, reason)
			}
		}

		// The name of one event changes, so it has no entry.
		write(strings.ReplaceAll(strings.ReplaceAll(entry, "hooks.Stop", "hooks.Gone"), `"Stop":`, `"Gone":`))
		state = check("one event less", Different, "no entry for: Stop")
		if state.NotEnforced("Stop") != "no hook entry" || state.NotEnforced("PreToolUse") != "" {
			t.Errorf("%s: %q %q", name, state.NotEnforced("Stop"), state.NotEnforced("PreToolUse"))
		}

		other := profile
		other.Role = "sowing"
		write(entryFile(t, other, file))
		state = check("another role", Different, "the role")
		if !strings.Contains(state.NotEnforced("PreToolUse"), "differs in: the role") {
			t.Errorf("%s: %q", name, state.NotEnforced("PreToolUse"))
		}
		if test.client == config.ClientClaude {
			other = profile
			other.Ask = true
			write(entryFile(t, other, file))
			check("--ask", Different, "the --ask option")
		}

		write(strings.NewReplacer("timeout = 600", "timeout = 60", `"timeout": 600`, `"timeout": 60`,
			`"timeout":600`, `"timeout":60`).Replace(entry))
		check("a shorter timeout", Different, "the timeout")

		write(strings.ReplaceAll(entry, " --catalog", " --catalog --no"))
		if state = check("another list of skills", Different, "the arguments"); state.NotEnforced("SessionStart") != "" {
			t.Errorf("%s: the list of skills is no hook: %q", name, state.NotEnforced("SessionStart"))
		}

		write("{[ no")
		state = check("broken", Unreadable, file)
		if state.NotEnforced("Stop") == "" || strings.Contains(state.HookDetail, "{[ no") {
			t.Errorf("%s: %q %q", name, state.NotEnforced("Stop"), state.HookDetail)
		}

		off := map[string]string{
			"settings.json": strings.Replace(entry, "{", `{"disableAllHooks": true,`, 1),
			"config.toml":   entry + "\n[features]\nhooks = false\n",
			"hooks.json":    entry,
		}[test.file]
		write(off)
		if test.file == "hooks.json" {
			testrepo.Write(t, profile.Directory, map[string]string{"config.toml": "[features]\nhooks = false\n"})
		}
		state = check("turned off", Different, "hooks are turned off")
		if !strings.HasPrefix(state.NotEnforced("Stop"), "hooks are turned off") {
			t.Errorf("%s: %q", name, state.NotEnforced("Stop"))
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHookStatusWithPathsThatNeedQuotes(t *testing.T) {
	testrepo.Isolate(t)
	beech := filepath.Join(testrepo.Dir(t), "be'e $ch \"q\"")
	t.Setenv("BEECH_HOME", beech)
	for _, client := range []string{config.ClientClaude, config.ClientCodex} {
		profile := config.Profile{Client: client, Directory: testrepo.Dir(t), Role: "sowing"}
		file := hookFiles(profile)[0]
		testrepo.Write(t, profile.Directory, map[string]string{filepath.Base(file): entryFile(t, profile, file)})
		state, err := Inspect(beech, profile)
		if err != nil || state.HookStatus != Present {
			t.Errorf("%s: %v: %s: %s", client, err, state.HookStatus, state.HookDetail)
		}
	}
}

func TestBothFilesOfCodexRunTheHooks(t *testing.T) {
	beech := testrepo.Isolate(t)
	profile := config.Profile{Client: config.ClientCodex, Directory: testrepo.Dir(t)}
	files := []string{"config.toml", "hooks.json"}
	for _, file := range files {
		testrepo.Write(t, profile.Directory, map[string]string{file: entryFile(t, profile, file)})
	}
	state, err := Inspect(beech, profile)
	if err != nil {
		t.Fatal(err)
	}
	if state.HookStatus != Different || !strings.Contains(state.HookDetail, "more than one entry for: ") ||
		!slices.Contains(hooks.Events(config.ClientCodex), "Stop") || state.NotEnforced("Stop") != "" {
		t.Errorf("%s: %s", state.HookStatus, state.HookDetail)
	}
}
