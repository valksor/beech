package main

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/testrepo"
)

func TestProjectCommands(t *testing.T) {
	beech, _ := isolate(t)
	dir := testrepo.Dir(t)
	for _, args := range [][]string{
		{"project", "set", dir, "--hooks", "on"}, {"project", "approve", dir}, {"project", "remove", dir},
	} {
		if output, err := plain(t, "yes\n", args...); err == nil || !strings.Contains(output, "interactive terminal") {
			t.Errorf("%v: %v: %s", args, err, output)
		}
	}
	// A folder without a repository and without ".claude" is no project.
	if output, err := inTerminal(t, "yes\n", "project", "set", dir, "--hooks", "on"); err == nil ||
		!strings.Contains(output, "not the top of a repository") {
		t.Errorf("%v: %s", err, output)
	}
	testrepo.Write(t, dir, map[string]string{
		"check.sh": "true\n",
		".claude/settings.json": `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[` +
			`{"type":"command","command":"sh check.sh"}]}]}}`,
	})
	output, err := inTerminal(t, "yes\n", "project", "set", dir, "--hooks", "pinned")
	for _, part := range []string{"PreToolUse on Bash: sh check.sh (settings.json)", "files: check.sh", "checked out"} {
		if err != nil || !strings.Contains(output, part) {
			t.Errorf("the preview misses %q: %v: %s", part, err, output)
		}
	}
	projects := func() []config.Project { return settings(t, beech).Projects }
	if got := projects(); len(got) != 1 || got[0].Directory != dir || len(got[0].Pinned.Hooks) != 1 {
		t.Fatalf("%+v", got)
	}
	list, err := plain(t, "", "project", "list")
	if err != nil || !strings.Contains(list, dir+"  hooks: pinned (1 approved)") {
		t.Errorf("%v: %s", err, list)
	}

	if output, err := inTerminal(t, "yes\n", "project", "approve", dir); err != nil ||
		!strings.Contains(output, "Nothing changed") {
		t.Errorf("%v: %s", err, output)
	}
	testrepo.Write(t, dir, map[string]string{"check.sh": "false\n"})
	before := slices.Clone(projects()[0].Pinned.Hooks)
	output, err = inTerminal(t, "no\n", "project", "approve", dir)
	if err == nil || !strings.Contains(output, "changed file check.sh") ||
		projects()[0].Pinned.Hooks[0].Files["check.sh"] != before[0].Files["check.sh"] {
		t.Errorf("a no changes nothing: %v: %s", err, output)
	}
	if output, err := inTerminal(t, "yes\n", "project", "approve", dir); err != nil ||
		projects()[0].Pinned.Hooks[0].Files["check.sh"] == before[0].Files["check.sh"] {
		t.Errorf("%v: %s", err, output)
	}

	if output, err := inTerminal(t, "yes\n", "project", "set", dir, "--hooks", "off"); err != nil || len(projects()) != 0 {
		t.Errorf("%v: %s", err, output)
	}
	if output, err := inTerminal(t, "yes\n", "project", "remove", dir); err == nil ||
		!strings.Contains(output, "has no entry") {
		t.Errorf("%v: %s", err, output)
	}
}

// shown reads "show --json" of the directory.
func shownIn(t *testing.T, dir string) shown {
	t.Helper()
	output, err := plain(t, "", "show", dir, "--json")
	var result shown
	if err != nil || json.Unmarshal([]byte(output), &result) != nil {
		t.Fatalf("%v: %s", err, output)
	}
	return result
}

func TestShowProjectHooks(t *testing.T) {
	beech, dir, claude, codex := shownMarket(t)
	testrepo.Write(t, dir, map[string]string{
		".claude/settings.json": `{"enabledPlugins":{"elsewhere@shed":true},"hooks":{"PreToolUse":[` +
			`{"matcher":"Bash","hooks":[{"type":"command","command":"true"}]},` +
			`{"matcher":"mcp__plugin_.*","hooks":[{"type":"command","command":"false"}]}]}}`,
		".claude/settings.local.json": "{",
	})
	folder(t, filepath.Join(claude.Directory, "plugins"))
	testrepo.Write(t, claude.Directory, map[string]string{"plugins/installed_plugins.json": "{"})
	first := shownIn(t, dir)
	problems := strings.Join(first.Problems, "\n")
	for _, part := range []string{"settings.local.json", "elsewhere@shed", "installed_plugins.json"} {
		if !strings.Contains(problems, part) {
			t.Errorf("%q is not in the problems: %s", part, problems)
		}
	}
	if len(first.ProjectHooks) != 2 || !strings.HasPrefix(first.ProjectHooks[0].State, "off: ") {
		t.Fatalf("%+v", first.ProjectHooks)
	}

	current := settings(t, beech)
	current.Projects = []config.Project{{Directory: dir, Hooks: config.HooksOn}}
	data, err := json.Marshal(current)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(beech, "config.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	on := shownIn(t, dir).ProjectHooks
	want := []shownGap{{codex.ID(), "no hook entry"}}
	if on[0].State != hookOn || !slices.Equal(on[0].NotEnforced, want) {
		t.Errorf("%+v", on[0])
	}

	// Nothing is approved, and Claude Code does not ask about that.
	current.Projects = []config.Project{{Directory: dir, Hooks: config.HooksPinned}}
	if data, err = json.Marshal(current); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(beech, "config.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := shownIn(t, dir).ProjectHooks[0]; !strings.HasPrefix(got.State, "not approved") || got.NotEnforced != nil {
		t.Errorf("%+v", got)
	}

	// What a program put in the way in the Claude-shaped folder is reported.
	if output, err := plain(t, "", "run", "--project", dir, "shed@garden", "--", "sh", "-c",
		`rm "$CLAUDE_CONFIG_DIR/settings.json" && echo '[]' >"$CLAUDE_CONFIG_DIR/settings.json"`); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	if got := strings.Join(shownIn(t, dir).Problems, "\n"); !strings.Contains(got, "is not a JSON object") {
		t.Errorf("%s", got)
	}
}
