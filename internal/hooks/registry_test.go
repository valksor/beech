package hooks

import (
	"context"
	"encoding/json/v2"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/projecthooks"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// The guard of a project blocks until the package "seeds" is installed and enabled for Claude Code.
const (
	installedGuard = `grep -q '"seeds@garden"' "$CLAUDE_CONFIG_DIR/plugins/installed_plugins.json" || {
  echo "seeds is not installed" >&2; exit 2; }
grep -q '"seeds@garden": true' "$CLAUDE_CONFIG_DIR/settings.json" || { echo "seeds is not enabled" >&2; exit 2; }
`
	newestRunner = `dir=$(ls -d "$CLAUDE_CONFIG_DIR"/plugins/cache/garden/seeds/* | sort | tail -n 1)
sh "$dir/bin/plant" >"$HOME/planted"
`
)

// settings writes a settings file of the project with one command hook of PreToolUse for each command.
func (w *world) settings(dir, file string, commands ...string) {
	w.t.Helper()
	var handlers []map[string]any
	for _, line := range commands {
		handlers = append(handlers, map[string]any{"type": "command", "command": line})
	}
	w.declare(dir, file, map[string]any{"hooks": map[string]any{
		"PreToolUse": []any{map[string]any{"matcher": "Bash", "hooks": handlers}},
	}})
}

func (w *world) declare(dir, file string, content map[string]any) {
	w.t.Helper()
	data, err := json.Marshal(content, json.Deterministic(true))
	if err != nil {
		w.t.Fatal(err)
	}
	testrepo.Write(w.t, dir, map[string]string{".claude/" + file: string(data)})
}

// switched configures the rules with the hooks of the project of the world in the mode.
func (w *world) switched(mode string, approval *config.Approval, rules ...config.Rule) {
	w.t.Helper()
	settings := config.Config{Rules: rules}
	if mode != "" {
		settings.Projects = []config.Project{{Directory: w.dir, Hooks: mode, Pinned: approval}}
	}
	w.configure(settings)
}

func (w *world) codex(dir string) reply {
	w.t.Helper()
	event := w.event("PreToolUse", bash("ls"))
	event["cwd"] = dir
	return w.ask(options{client: Codex, dir: dir}, event)
}

func versioned(version string) plugin {
	return plugin{
		".claude-plugin/plugin.json": `{"name":"seeds","version":"` + version + `"}`,
		"bin/plant":                  "echo planted " + version,
		"skills/sow/SKILL.md":        "---\ndescription: sow\n---\nText.\n",
	}
}

func TestAProjectHookSeesThePackages(t *testing.T) {
	w := newWorld(t, map[string]plugin{"seeds": versioned("1.0.0")})
	testrepo.Write(t, w.dir, map[string]string{
		".claude/guard.sh": installedGuard, ".claude/run.sh": newestRunner,
		".claude/local.sh": installedGuard + `touch "$HOME/local"`,
	})
	w.settings(w.dir, "settings.json", `sh "$CLAUDE_PROJECT_DIR/.claude/guard.sh"`,
		`sh "${CLAUDE_PROJECT_DIR}/.claude/run.sh"`)
	w.settings(w.dir, "settings.local.json", `sh "$CLAUDE_PROJECT_DIR"/.claude/local.sh`)

	w.switched(config.HooksOn, nil, w.rule("seeds"))
	if got := w.codex(w.dir); got.decided() != "" {
		t.Fatalf("the package is on: %q", got.raw)
	}
	if got := w.read("planted"); got != "planted 1.0.0" {
		t.Errorf("the newest version in the cache: %q", got)
	}
	if _, err := os.Stat(filepath.Join(w.home, "local")); err != nil {
		t.Errorf("a hook of settings.local.json: %v", err)
	}

	// Off, and then on again.
	w.switched(config.HooksOn, nil)
	if got := w.codex(w.dir); got.decided() != deny || !strings.Contains(got.why(), "seeds is not installed") {
		t.Errorf("the guard blocks without the package: %q", got.raw)
	}
	w.switched(config.HooksOn, nil, w.rule("seeds"))
	if got := w.codex(w.dir); got.decided() != "" {
		t.Errorf("and passes with it again: %q", got.raw)
	}
}

func TestAPromptGuardFollowsThePackage(t *testing.T) {
	w := newWorld(t, map[string]plugin{"seeds": versioned("1.0.0")})
	testrepo.Write(t, w.dir, map[string]string{".claude/guard.sh": installedGuard})
	w.declare(w.dir, "settings.json", map[string]any{"hooks": map[string]any{"UserPromptSubmit": []any{map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": `sh "$CLAUDE_PROJECT_DIR/.claude/guard.sh"`}},
	}}}})
	for i, on := range []bool{true, false, true} {
		var rules []config.Rule
		if on {
			rules = []config.Rule{w.rule("seeds")}
		}
		w.switched(config.HooksOn, nil, rules...)
		got := w.ask(options{client: Codex}, w.event("UserPromptSubmit", map[string]any{"prompt": "dig"}))
		if (got.Decision == "block") == on {
			t.Errorf("prompt %d, package on %v: %q", i, on, got.raw)
		}
	}
}

// update approves the next commit of the source with the files.
func (w *world) update(files map[string]string, activate bool) {
	w.t.Helper()
	home, err := store.Open()
	if err != nil {
		w.t.Fatal(err)
	}
	sources, err := home.Sources()
	if err != nil {
		w.t.Fatal(err)
	}
	repo := sources["garden"].Address
	testrepo.Write(w.t, repo, files)
	testrepo.Commit(w.t, repo)
	found, err := home.PrepareUpdate(context.Background(), "garden")
	if err != nil {
		w.t.Fatal(err)
	}
	if activate {
		err = home.Activate(context.Background(), found)
	}
	if err := errors.Join(err, found.Close()); err != nil {
		w.t.Fatal(err)
	}
}

func TestTheCacheHasOnlyTheActiveVersion(t *testing.T) {
	w := newWorld(t, map[string]plugin{"seeds": versioned("1.0.0")})
	testrepo.Write(t, w.dir, map[string]string{
		".claude/list.sh": `ls "$CLAUDE_CONFIG_DIR/plugins/cache/garden/seeds" | tr '\n' ' ' >"$HOME/versions"`,
	})
	w.settings(w.dir, "settings.json", `sh "$CLAUDE_PROJECT_DIR/.claude/list.sh"`)
	w.switched(config.HooksOn, nil, w.rule("seeds"))
	versions := func(when, want string) {
		t.Helper()
		w.codex(w.dir)
		if got := w.read("versions"); got != want {
			t.Errorf("%s: %q, want %q", when, got, want)
		}
	}
	versions("first", "1.0.0")
	w.update(map[string]string{"seeds/.claude-plugin/plugin.json": `{"name":"seeds","version":"2.0.0"}`}, false)
	versions("an update waits", "1.0.0")
	w.update(map[string]string{"seeds/.claude-plugin/plugin.json": `{"name":"seeds","version":"3.0.0"}`}, true)
	versions("after the update", "3.0.0")
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	source, err := home.Source("garden")
	if err != nil {
		t.Fatal(err)
	}
	if err := home.Rollback(context.Background(), "garden", source); err != nil {
		t.Fatal(err)
	}
	versions("after a rollback", "1.0.0")
}

func TestTheRegistryListsWhatIsOn(t *testing.T) {
	skill := func(name string, dependencies ...string) plugin {
		manifest, err := json.Marshal(map[string]any{"name": name, "dependencies": append([]string{}, dependencies...)})
		if err != nil {
			t.Fatal(err)
		}
		return plugin{
			".claude-plugin/plugin.json":   string(manifest),
			"skills/" + name + "/SKILL.md": "---\ndescription: d\n---\nText.\n",
		}
	}
	w := newWorld(t, map[string]plugin{
		"whole": skill("whole", "needed"), "needed": skill("needed"), "single": skill("single", "under"),
		"under": skill("under"), "off": skill("off"), "lonely": skill("lonely", "nowhere"),
		"after": skill("after", "off"), "unnamed": skill("unnamed"), "everywhere": skill("everywhere"),
		// Its own files are broken.
		"torn": {".claude-plugin/plugin.json": "{", "skills/torn/SKILL.md": "Text.\n"},
	})
	testrepo.Write(t, w.dir, map[string]string{
		".claude/list.sh": `cp "$CLAUDE_CONFIG_DIR/plugins/installed_plugins.json" "$HOME/installed"
cp "$CLAUDE_CONFIG_DIR/plugins/known_marketplaces.json" "$HOME/markets"`,
	})
	w.settings(w.dir, "settings.json", `sh "$CLAUDE_PROJECT_DIR/.claude/list.sh"`)
	rule := w.rule("whole", "off", "lonely", "after", "torn")
	rule.Items = []string{key("single") + "/skill/single"}
	rule.Off = []string{key("off")}
	w.configure(config.Config{
		// A global rule and the rule of the directory add up.
		Rules:    []config.Rule{rule, {Name: "all", Global: true, Packages: []string{key("everywhere")}}},
		Roles:    map[string]config.Role{"narrow": {}},
		Projects: []config.Project{{Directory: w.dir, Hooks: config.HooksOn}},
	})
	listed := func(role string) []string {
		t.Helper()
		w.ask(options{client: Codex, role: role}, w.event("PreToolUse", bash("ls")))
		var found struct {
			Plugins map[string][]map[string]string `json:"plugins"`
		}
		if err := json.Unmarshal([]byte(w.read("installed")), &found); err != nil {
			t.Fatal(err)
		}
		for name, entries := range found.Plugins {
			path := entries[0]["installPath"]
			if _, err := os.Stat(filepath.Join(path, ".claude-plugin", "plugin.json")); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			if entries[0]["scope"] != "user" || entries[0]["gitCommitSha"] == "" || entries[0]["installedAt"] == "" {
				t.Errorf("%s: %v", name, entries[0])
			}
		}
		return slices.Sorted(maps.Keys(found.Plugins))
	}
	want := []string{key("everywhere"), key("needed"), key("single"), key("under"), key("whole")}
	for _, role := range []string{"", "narrow"} {
		if got := listed(role); !slices.Equal(got, want) {
			t.Errorf("role %q: %v", role, got)
		}
	}
	var markets map[string]struct {
		Source struct {
			Source string `json:"source"`
			Path   string `json:"path"`
		} `json:"source"`
		InstallLocation string `json:"installLocation"`
		LastUpdated     string `json:"lastUpdated"`
	}
	if err := json.Unmarshal([]byte(w.read("markets")), &markets); err != nil {
		t.Fatal(err)
	}
	garden := markets["garden"]
	if _, err := os.Stat(filepath.Join(garden.InstallLocation, ".claude-plugin", "marketplace.json")); err != nil ||
		garden.Source.Source != "directory" || garden.Source.Path == "" || garden.LastUpdated == "" {
		t.Errorf("%+v %v", garden, err)
	}
}

func TestProjectHooksAreOffByDefault(t *testing.T) {
	w := newWorld(t, nil)
	testrepo.Write(t, w.dir, map[string]string{".claude/note.sh": `echo x >>"$HOME/note.count"`})
	w.settings(w.dir, "settings.json", `sh "$CLAUDE_PROJECT_DIR/.claude/note.sh"`)
	// The same hook in both files runs once.
	w.settings(w.dir, "settings.local.json", `sh "$CLAUDE_PROJECT_DIR/.claude/note.sh"`)
	runs := func(when string, want int, do func()) {
		t.Helper()
		before := w.count("note")
		do()
		if got := w.count("note") - before; got != want {
			t.Errorf("%s: %d runs, want %d", when, got, want)
		}
	}
	codex := func() { w.codex(w.dir) }
	w.switched("", nil)
	runs("off", 0, codex)
	w.switched(config.HooksOn, nil)
	runs("on", 1, codex)
	runs("in Claude Code", 0, func() { w.claude("PreToolUse", bash("ls")) })

	// A second repository in the same tree does not run its own, also after a "cd" into it.
	other := filepath.Join(w.dir, "sub")
	testrepo.Write(t, other, map[string]string{"file": "x"})
	testrepo.Commit(t, other)
	w.settings(other, "settings.json", `echo x >>"$HOME/other.count"`)
	event := w.event("PreToolUse", bash("ls"))
	event["cwd"] = other
	runs("an event in another repository", 1, func() { w.ask(options{client: Codex}, event) })
	runs("a session in another repository", 0, func() { w.codex(other) })
	if got := w.count("other"); got != 0 {
		t.Errorf("the hooks of the other repository ran %d times", got)
	}

	testrepo.Write(t, w.dir, map[string]string{".claude/settings.local.json": "{"})
	runs("a broken local file", 1, codex)
	w.declare(w.dir, "settings.local.json", map[string]any{"disableAllHooks": true})
	runs("disableAllHooks", 0, codex)
}

func TestAWorktreeFollowsItsMainCheckout(t *testing.T) {
	w := newWorld(t, nil)
	w.settings(w.dir, "settings.json", `echo x >>"$HOME/shared.count"`)
	testrepo.Commit(t, w.dir)
	w.settings(w.dir, "settings.local.json", `echo x >>"$HOME/local.count"`)
	tree := filepath.Join(testrepo.Dir(t), "tree")
	testrepo.Git(t, w.dir, "", "worktree", "add", "-q", tree)
	w.switched(config.HooksOn, nil)
	w.codex(tree)
	if w.count("shared") != 1 || w.count("local") != 0 {
		t.Errorf("shared %d, local %d", w.count("shared"), w.count("local"))
	}
	project := projecthooks.Load(config.Config{
		Projects: []config.Project{{Directory: w.dir, Hooks: config.HooksOn}},
	}, tree, w.dir)
	if !project.On || len(project.Elsewhere) != 1 || project.Elsewhere[0].Source != projecthooks.LocalFile {
		t.Errorf("the missing local file is reported: %+v", project)
	}
}

func TestAnAskOfAProjectHookIsADeny(t *testing.T) {
	w := newWorld(t, nil)
	testrepo.Write(t, w.dir, map[string]string{"ask.sh": says("ask", "sure?")})
	w.settings(w.dir, "settings.json", "sh ask.sh")
	w.switched(config.HooksOn, nil)
	if got := w.codex(w.dir); got.decided() != deny {
		t.Errorf("%q", got.raw)
	}
}

func TestAnAsyncProjectHook(t *testing.T) {
	w := newWorld(t, nil)
	w.declare(w.dir, "settings.json", map[string]any{"hooks": map[string]any{"PreToolUse": []any{map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": `echo x >>"$HOME/later.count"`, "async": true}},
	}}}})
	w.switched(config.HooksOn, nil)
	w.codex(w.dir)
	w.settle()
	if got := w.count("later"); got != 1 {
		t.Errorf("%d runs", got)
	}
}

func TestPinnedProjectHooks(t *testing.T) {
	w := newWorld(t, nil)
	testrepo.Write(t, w.dir, map[string]string{
		"a.sh": `echo x >>"$HOME/a.count"`, "b.sh": `echo x >>"$HOME/b.count"`,
	})
	first, second := `sh "$CLAUDE_PROJECT_DIR/a.sh"`, `sh -x "${CLAUDE_PROJECT_DIR}/b.sh"`
	w.settings(w.dir, "settings.json", first, second)
	approval := projecthooks.Approval(projecthooks.Read(w.dir).Hooks)
	w.switched(config.HooksPinned, approval)
	runs := func(when string, a, b, c int) {
		t.Helper()
		before := []int{w.count("a"), w.count("b"), w.count("c")}
		w.codex(w.dir)
		got := []int{w.count("a") - before[0], w.count("b") - before[1], w.count("c") - before[2]}
		if !slices.Equal(got, []int{a, b, c}) {
			t.Errorf("%s: %v", when, got)
		}
	}
	runs("approved", 1, 1, 0)
	testrepo.Write(t, w.dir, map[string]string{"b.sh": `echo x >>"$HOME/b.count"; true`})
	runs("a changed script", 1, 0, 0)
	w.settings(w.dir, "settings.json", first+" --loud", `echo x >>"$HOME/c.count"`)
	runs("a changed command and a new hook", 0, 0, 0)
	w.switched(config.HooksOn, nil)
	runs("not pinned", 1, 0, 1)
}

func TestAProjectHookGetsNoValues(t *testing.T) {
	w := newWorld(t, map[string]plugin{"seeds": versioned("1.0.0")})
	testrepo.Write(t, w.dir, map[string]string{
		"env.sh": `printf '%s|%s|%s|%s|%s' "${CLIENT_TOKEN-none}" "${BED_SIZE-none}" "${SEED_KEY-none}" \
  "${CLAUDE_PLUGIN_ROOT-none}" "$CLAUDE_PROJECT_DIR" >"$HOME/seen"
printf '%s' "$PATH" >"$HOME/path"`,
	})
	w.settings(w.dir, "settings.json", "sh env.sh")
	rule := w.rule("seeds")
	rule.Env = map[string]string{"BED_SIZE": "4"}
	w.switched(config.HooksOn, nil, rule)
	w.storeValue("seeds", "SEED_KEY")
	w.env = []string{"HOME=" + w.home, "PATH=" + w.dir + "/bin:" + os.Getenv("PATH"), "CLIENT_TOKEN=planted"}
	w.codex(w.dir)
	if got, want := w.read("seen"), "none|none|none|none|"+w.dir; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got := w.read("path"); strings.Contains(got, w.dir) || got == "" {
		t.Errorf("PATH: %q", got)
	}
}

// storeValue stores a value for the programs of a package.
func (w *world) storeValue(name, variable string) {
	w.t.Helper()
	home, err := store.Open()
	if err != nil {
		w.t.Fatal(err)
	}
	pkg := catalog.Resolve(catalog.Caller{Dir: w.dir, Role: scope.DefaultRole}).ProgramPackage(key(name))
	binding := secrets.Binding{Source: pkg.Source, Package: pkg.Name, Variable: variable}
	if err := secrets.Open(home, "file").Set(w.t.Context(), binding, "stored", ""); err != nil {
		w.t.Fatal(err)
	}
}
