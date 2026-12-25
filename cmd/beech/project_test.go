package main

import (
	"encoding/json/jsontext"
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
			`{"matcher":"mcp__almanac__.*","hooks":[{"type":"command","command":"false"}]}]}}`,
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
	current.OwnServers = map[string]jsontext.Value{"almanac": jsontext.Value(`{"command":"true"}`)}
	current.Rules[0].Items = []string{"server/almanac"}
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
	// Claude Code does not run a hook around a tool of Beech, and the other hook gets no such line.
	unseen := shownGap{claude.ID(), "Claude Code does not see the tools of Beech by this name"}
	if on[1].State != hookOn || !slices.Contains(on[1].NotEnforced, unseen) {
		t.Errorf("%+v", on[1])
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

	// A change after an approval is reported, although Claude Code runs the hook.
	if err := os.Remove(filepath.Join(dir, ".claude", "settings.local.json")); err != nil {
		t.Fatal(err)
	}
	if output, err := inTerminal(t, "yes\n", "project", "approve", dir); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	if got := shownIn(t, dir).ProjectHooks[0]; got.State != hookOn {
		t.Errorf("approved: %+v", got)
	}
	file := filepath.Join(dir, ".claude", "settings.json")
	changed := strings.Replace(testrepo.Read(t, file), `"command":"true"`, `"command":"exit 0"`, 1)
	testrepo.Write(t, dir, map[string]string{".claude/settings.json": changed})
	if got := shownIn(t, dir).ProjectHooks[0]; got.Command != "exit 0" || !strings.HasPrefix(got.State, "not approved") {
		t.Errorf("changed: %+v", got)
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

// The local file of the main checkout does not reach a worktree, so its hooks are no guard there.
func TestShowTheLocalHookOfTheMainCheckout(t *testing.T) {
	isolate(t)
	dir := testrepo.Dir(t)
	declared := `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"true"}]}]}}`
	testrepo.Write(t, dir, map[string]string{".claude/settings.json": declared})
	testrepo.Commit(t, dir)
	testrepo.Write(t, dir, map[string]string{".claude/settings.local.json": strings.Replace(declared, "true", "false", 1)})
	tree := filepath.Join(testrepo.Dir(t), "tree")
	testrepo.Git(t, dir, "", "worktree", "add", "-q", tree)

	unenforced := func(where string) []string {
		var result []string
		for _, hook := range shownIn(t, where).ProjectHooks {
			if strings.HasPrefix(hook.State, "not enforced here") {
				result = append(result, hook.Command)
			}
		}
		return result
	}
	if got := unenforced(tree); !slices.Equal(got, []string{"false"}) {
		t.Errorf("the worktree: %q", got)
	}
	if got := unenforced(dir); got != nil {
		t.Errorf("the main checkout: %q", got)
	}
}

// Only a plugin that Claude Code and Beech both load is there twice.
func TestShowAPluginThatIsThereTwice(t *testing.T) {
	_, dir, claude, _ := shownMarket(t)
	installed := func(name string) string {
		return `"` + name + `":[{"scope":"user","installPath":"` + claude.Directory + `","version":"1"}]`
	}
	testrepo.Write(t, claude.Directory, map[string]string{
		"plugins/installed_plugins.json": `{"version":2,"plugins":{` + installed("bed@garden") + `,` +
			installed("other@shed") + `}}`,
	})
	testrepo.Write(t, dir, map[string]string{
		".claude/settings.json": `{"enabledPlugins":{"bed@garden":true,"other@shed":true}}`,
	})
	var twice []string
	for _, problem := range shownIn(t, dir).Problems {
		if strings.Contains(problem, "there twice") {
			twice = append(twice, problem)
		}
	}
	// "other" is only in Claude Code, and "shed" only in Beech.
	if len(twice) != 1 || !strings.Contains(twice[0], "bed@garden") {
		t.Errorf("%q", twice)
	}
}
