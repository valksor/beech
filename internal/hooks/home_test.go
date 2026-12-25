package hooks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/testrepo"
)

// The hooks of a package and of a project name the plugins of Claude Code by fixed paths, with an old version.
func TestFixedPathsOfAHook(t *testing.T) {
	const cached = "/.claude/plugins/cache/garden/seeds/0.0.1/h/"
	seeds := hooked(t, map[string][]group{"PreToolUse": {
		{Hooks: []map[string]any{
			{"type": "command", "command": "sh ~" + cached + "guard.sh"},
			{"type": "command", "command": "sh", "args": []string{"$HOME" + cached + "exec.sh"}},
		}},
	}})
	seeds["h/exec.sh"] = script("exec")
	w := newWorld(t, map[string]plugin{"seeds": seeds})
	w.settings(w.dir, "settings.json", `sh "$HOME/.claude/plugins/marketplaces/garden/seeds/h/guard.sh"`)

	w.claude("PreToolUse", bash("ls"))
	if w.count("guard") != 1 || w.count("exec") != 1 {
		t.Errorf("a package: guard ran %d times and exec %d", w.count("guard"), w.count("exec"))
	}
	w.does("guard", "")
	w.switched(config.HooksOn, nil, w.rule("seeds"))
	w.codex(w.dir)
	if w.count("guard") != 2 {
		t.Errorf("a project: guard ran %d times", w.count("guard"))
	}

	// Without the package, the path stays and the hook fails as it would without the plugin. Some shells end with 2
	// for a missing script, and that code of a hook is a deny.
	w.does("guard", "")
	w.switched(config.HooksOn, nil)
	got := w.codex(w.dir)
	if w.count("guard") != 0 || !strings.Contains(got.SystemMessage, "failed") && got.decided() != deny {
		t.Errorf("guard ran %d times: %s", w.count("guard"), got.raw)
	}
}

// A script with a fixed path finds the package only in a mirrored home.
func TestMirroredHomeOfAHook(t *testing.T) {
	seeds := hooked(t, map[string][]group{"PreToolUse": {on("", "where")}})
	seeds["note"] = "planted"
	w := newWorld(t, map[string]plugin{"seeds": seeds})
	testrepo.Write(t, w.home, map[string]string{".claude/locks/one": "1", ".claude/other": "2", "mine": "3"})
	w.settings(w.dir, "settings.json", `sh "$CLAUDE_PROJECT_DIR/where.sh"`)
	look := `printf '%s' "$HOME" >"$CLAUDE_PROJECT_DIR/home"
cat "$HOME/.claude/plugins/marketplaces/garden/seeds/note" >"$CLAUDE_PROJECT_DIR/note" 2>/dev/null
ls "$HOME/.claude" | grep -v '^beech' >"$CLAUDE_PROJECT_DIR/claude"
cat "$HOME/mine" >"$CLAUDE_PROJECT_DIR/mine"
`
	testrepo.Write(t, w.dir, map[string]string{"where.sh": look})
	w.does("where", look)
	read := func(name string) string { return testrepo.Read(t, filepath.Join(w.dir, name)) }
	forget := func() {
		for _, name := range []string{"home", "note", "claude", "mine"} {
			if err := os.RemoveAll(filepath.Join(w.dir, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	plain := func(run func()) {
		t.Helper()
		forget()
		run()
		if read("home") != w.home || read("note") != "" {
			t.Errorf("without the switch: HOME %q, note %q", read("home"), read("note"))
		}
	}
	mirrored := func(run func()) {
		t.Helper()
		forget()
		run()
		if !strings.HasPrefix(read("home"), filepath.Join(w.beech, "homes")+"/") || read("note") != "planted" ||
			read("claude") != "locks\nplugins\nsettings.json\n" || read("mine") != "3" {
			t.Errorf("mirrored: HOME %q, note %q, .claude %q, mine %q",
				read("home"), read("note"), read("claude"), read("mine"))
		}
	}
	link := &config.Mirror{Link: []string{"locks"}}

	ofPackage := func() { w.claude("PreToolUse", bash("ls")) }
	plain(ofPackage)
	rule := w.rule("seeds")
	rule.Home = map[string]config.Mirror{key("seeds"): *link}
	w.rules(rule)
	mirrored(ofPackage)

	ofProject := func() { w.codex(w.dir) }
	project := config.Project{Directory: w.dir, Hooks: config.HooksOn}
	// The package stays on, and its hook runs too, so the rule does not mirror its home here.
	w.configure(config.Config{Rules: []config.Rule{w.rule("seeds")}, Projects: []config.Project{project}})
	w.does("where", "")
	plain(ofProject)
	project.Home = link
	w.configure(config.Config{Rules: []config.Rule{w.rule("seeds")}, Projects: []config.Project{project}})
	mirrored(ofProject)
}

// A hook of a project runs in the sandbox when its entry says so, and gets only the grant of the entry.
func TestProjectHooksInTheSandbox(t *testing.T) {
	if err := sandbox.Available(); err != nil {
		t.Skip(err)
	}
	w := newWorld(t, nil)
	key := filepath.Join(w.home, "key")
	testrepo.Write(t, w.home, map[string]string{"key": "secret"})
	w.settings(w.dir, "settings.json",
		`if cat "`+key+`" >/dev/null 2>&1; then echo readable >&2; else echo closed >&2; fi; exit 2`)
	for name, test := range map[string]struct {
		sandbox bool
		grant   *config.Grant
		want    string
	}{
		"not confined": {want: "readable"},
		"confined":     {sandbox: true, want: "closed"},
		"granted":      {sandbox: true, grant: &config.Grant{Read: []string{key}}, want: "readable"},
	} {
		w.configure(config.Config{Projects: []config.Project{
			{Directory: w.dir, Hooks: config.HooksOn, Sandbox: test.sandbox, Grant: test.grant},
		}})
		if got := w.codex(w.dir); got.decided() != deny || !strings.Contains(got.why(), test.want) {
			t.Errorf("%s: %s", name, got.raw)
		}
	}
}
