package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
	sessions "github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/testrepo"
)

// personMarket installs "hive", with a command for a person only and a hook that keeps the event of the end of a turn,
// and "coop", which has a command of the same short name.
func personMarket(t *testing.T) (beech, dir string) {
	t.Helper()
	beech = testrepo.Isolate(t)
	noRole(t)
	install(t, testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"hive","source":"./hive"},` +
			`{"name":"coop","source":"./coop"}]}`,
		"hive/commands/smoke.md": "---\ndisable-model-invocation: true\n---\nSmoke $ARGUMENTS.\n",
		"hive/commands/feed.md":  "Feed.\n",
		"coop/commands/smoke.md": "Air.\n",
		"hive/hooks/hooks.json": `{"hooks":{"Stop":[{"hooks":[{"type":"command",` +
			`"command":"cat >\"$HOME/hive.kept\""}]}]}}`,
	}))
	dir = testrepo.Dir(t)
	testrepo.Write(t, beech, map[string]string{"config.json": fmt.Sprintf(
		`{"version":1,"rules":[{"name":"r","directory":%q,"packages":["hive@garden","coop@garden"]}]}`, dir)})
	t.Chdir(dir)
	return beech, dir
}

func TestCommandNeedsATerminal(t *testing.T) {
	_, dir := personMarket(t)
	output, err := inTerminal(t, "", "command", "hive:smoke", "--", "late", "tonight")
	if err != nil || !strings.Contains(output, "Smoke late tonight.") || !strings.Contains(output, noSessionNote) {
		t.Errorf("%v: %s", err, output)
	}
	output, err = plain(t, "yes\n", "command", "hive:smoke")
	if err == nil || !strings.Contains(output, "needs an interactive terminal") || strings.Contains(output, "Smoke") {
		t.Errorf("%v: %s", err, output)
	}
	handle, _ := madeSession(t, sessions.Session{Directory: dir, Commands: true})
	t.Setenv(sessions.Env, handle)
	output, err = plain(t, "", "command", "hive:smoke")
	if err == nil || strings.Contains(output, "Smoke") {
		t.Errorf("with a session: %v: %s", err, output)
	}
	// A handle does not count in a terminal, and the command says so.
	output, err = inTerminal(t, "", "command", "hive:smoke")
	if err != nil || !strings.Contains(output, noSessionNote) {
		t.Errorf("%v: %s", err, output)
	}
	output, err = inTerminal(t, "", "command", "smoke")
	if err == nil || strings.Contains(output, "Smoke .") || strings.Contains(output, "Air.") {
		t.Errorf("a short name of two: %v: %s", err, output)
	}
	// The command is no session, so a hook of the private package gets no event of it.
	if got := testrepo.Read(t, filepath.Join(os.Getenv("HOME"), "hive.kept")); got != "" {
		t.Errorf("the hook got %s", got)
	}
}

// In "beech hook" for Claude Code, a person can start the commands as prompts, so the hooks get the session ID.
func TestPrivacyOfTheSessionIDWithAProfile(t *testing.T) {
	for name, row := range map[string]struct{ mcp, hooks, ran bool }{
		"both entries":  {true, true, true},
		"no MCP entry":  {false, true, false},
		"no hook entry": {true, false, false},
		"no entry":      {false, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			beech, dir := personMarket(t)
			profile := config.Profile{Client: config.ClientClaude, Directory: testrepo.Dir(t)}
			data, err := json.Marshal([]config.Profile{profile})
			if err != nil {
				t.Fatal(err)
			}
			testrepo.Write(t, beech, map[string]string{"config.json": fmt.Sprintf(`{"version":1,"profiles":%s,`+
				`"rules":[{"name":"r","directory":%q,"packages":["hive@garden"]}]}`, data, dir)})
			files := map[string]string{}
			if row.mcp {
				setup, err := connect.Prepare(profile)
				if err != nil {
					t.Fatal(err)
				}
				files[".claude.json"] = setup.Entry
			}
			if row.hooks {
				setup, err := connect.PrepareHooks(profile)
				if err != nil {
					t.Fatal(err)
				}
				files["settings.json"] = setup.Entry
			}
			testrepo.Write(t, profile.Directory, files)
			event := fmt.Sprintf(`{"hook_event_name":"Stop","session_id":"s","cwd":%q}`, dir)
			kept := filepath.Join(os.Getenv("HOME"), "hive.kept")
			output, err := plain(t, event, "hook", "claude-code", "--profile", profile.ID())
			if err != nil {
				t.Fatal(err, output)
			}
			if got := testrepo.Read(t, kept) != ""; got != row.ran {
				t.Errorf("ran %v: %s", got, output)
			}
			if err := os.RemoveAll(kept); err != nil {
				t.Fatal(err)
			}
			if output, err = plain(t, event, "hook", "claude-code"); err != nil {
				t.Fatal(err, output)
			}
			if testrepo.Read(t, kept) != "" {
				t.Errorf("without a profile, it ran: %s", output)
			}
		})
	}
}
