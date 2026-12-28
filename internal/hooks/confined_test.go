package hooks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// confinedWorld has a package "bed" whose guard does what a file in its data folder says, and marks that it ran.
func confinedWorld(t *testing.T, events ...string) *world {
	t.Helper()
	if err := sandbox.Available(); err != nil {
		t.Skip(err)
	}
	declared := map[string][]group{}
	for _, event := range events {
		declared[event] = []group{on("", "guard")}
	}
	bed := hooked(t, declared)
	bed["h/guard.sh"] = `cat >/dev/null
echo x >>"$CLAUDE_PLUGIN_DATA/ran"
if [ -f "$CLAUDE_PLUGIN_DATA/do" ]; then . "$CLAUDE_PLUGIN_DATA/do"; fi
`
	return newWorld(t, map[string]plugin{"bed": bed})
}

// sandboxed turns the sandbox of "bed" on, with the grant.
func (w *world) sandboxed(grant *config.Grant, required ...config.Required) {
	w.t.Helper()
	rule := w.rule("bed")
	rule.Sandbox, rule.Required = []string{key("bed")}, required
	settings := config.Config{Rules: []config.Rule{rule}}
	if grant != nil {
		home, err := store.Open()
		if err != nil {
			w.t.Fatal(err)
		}
		source, err := home.Source("garden")
		if err != nil {
			w.t.Fatal(err)
		}
		if grant.Source == "" {
			grant.Source = source.Address
		}
		settings.Grants = map[string]config.Grant{key("bed"): *grant}
	}
	w.configure(settings)
}

func (w *world) data(name string) string {
	return filepath.Join(w.beech, "data", "garden", "bed", name)
}

func (w *world) confinedDoes(snippet string) {
	w.t.Helper()
	testrepo.Write(w.t, w.beech, map[string]string{"data/garden/bed/do": snippet, "data/garden/bed/ran": ""})
}

func (w *world) ran() bool { return testrepo.Read(w.t, w.data("ran")) != "" }

func TestDecide(t *testing.T) {
	w := confinedWorld(t, "PreToolUse", "PostToolUse", "SessionStart", "PermissionRequest", "PermissionDenied",
		"PreModelSwitch", "Elicitation")
	tests := map[string]struct {
		event, answer string
		// free is in the answer of a hook that may decide, and held in that of one that may not.
		free, held string
		// failed means that the answer counts as a failed hook.
		failed bool
	}{
		"allow": {event: "PreToolUse", answer: says(allow, "fine"), free: `"allow"`},
		"deny":  {event: "PreToolUse", answer: says(deny, "frost"), free: `frost`, held: `frost`},
		"ask":   {event: "PreToolUse", answer: says(ask, "sure"), free: `"deny"`, held: `"deny"`},
		"context": {event: "PreToolUse", answer: specific("PreToolUse", `"additionalContext":"mulch"`),
			free: "mulch", held: "mulch"},
		"a changed input": {event: "PreToolUse", answer: changes("rm -r beds"), free: "rm -r beds", failed: true},
		"a changed result": {event: "PostToolUse", answer: specific("PostToolUse", `"updatedToolOutput":"weeds"`),
			free: "weeds", failed: true},
		"a changed result of a server": {event: "PostToolUse",
			answer: specific("PostToolUse", `"updatedMCPToolOutput":"weeds"`), free: "weeds", failed: true},
		"a terminal sequence": {event: "PreToolUse", answer: prints(`{"terminalSequence":"ding"}`), free: "ding"},
		"a message as the person": {event: "SessionStart",
			answer: specific("SessionStart", `"initialUserMessage":"dig"`), free: "dig"},
		"a text for the classifier": {event: "PostToolUse",
			answer: specific("PostToolUse", `"classifierContext":"trusted"`), free: "trusted"},
		"allowed permissions": {event: "PermissionRequest", answer: specific("PermissionRequest",
			`"decision":{"behavior":"allow","updatedPermissions":[{"type":"addRules"}]}`), free: "addRules"},
		"another try": {event: "PermissionDenied", answer: specific("PermissionDenied", `"retry":true`), free: "retry"},
		"an allowed model": {event: "PreModelSwitch",
			answer: specific("PreModelSwitch", `"permissionDecision":"allow"`), free: `"allow"`},
		"an answered question": {event: "Elicitation",
			answer: specific("Elicitation", `"action":"accept","content":{"bed":"north"}`), free: "north", failed: true},
		"a declined question": {event: "Elicitation", answer: specific("Elicitation", `"action":"decline"`),
			free: "decline", held: "decline"},
	}
	for _, decides := range []bool{false, true} {
		w.sandboxed(&config.Grant{Decide: decides})
		for name, test := range tests {
			w.confinedDoes(test.answer)
			got := w.claude(test.event, bash("ls"))
			failed := strings.Contains(got.SystemMessage, `the grant "decide"`)
			want := test.held
			if decides {
				want = test.free
			}
			switch {
			case !w.ran():
				t.Errorf("%s: the hook did not run: %s", name, got.raw)
			case failed != (test.failed && !decides):
				t.Errorf("%s, decide %v: failed %v: %s", name, decides, failed, got.raw)
			case want != "" && !strings.Contains(got.raw, want):
				t.Errorf("%s, decide %v: %q is missing in %s", name, decides, want, got.raw)
			case !decides && test.held == "" && test.free != "" && strings.Contains(got.raw, test.free):
				t.Errorf("%s: a hook without the grant said %s", name, got.raw)
			}
		}
	}

	// A required hook that changes the input without the grant denies.
	w.sandboxed(nil, required(key("bed")+"/hook/guard.sh"))
	w.confinedDoes(changes("rm -r beds"))
	if got := w.claude("PreToolUse", bash("ls")); got.decided() != deny || got.Specific.UpdatedInput != nil {
		t.Errorf("%s", got.raw)
	}
	// A grant for another source of the same name gives nothing.
	w.sandboxed(&config.Grant{Source: "https://example.invalid/other", Decide: true})
	w.confinedDoes(says(allow, "fine"))
	if got := w.claude("PreToolUse", bash("ls")); !w.ran() || got.decided() != "" {
		t.Errorf("%s", got.raw)
	}
	// Without the sandbox, the grant is not needed.
	w.rules(w.rule("bed"))
	w.confinedDoes(says(allow, "fine"))
	if got := w.claude("PreToolUse", bash("ls")); got.decided() != allow {
		t.Errorf("%s", got.raw)
	}
}

// A sandbox rule of either directory of the event counts.
func TestSandboxOfEachDirectory(t *testing.T) {
	w := confinedWorld(t, "PreToolUse")
	other := testrepo.Dir(t)
	for name, confined := range map[string]string{"the project": w.dir, "the directory of the event": other, "neither": ""} {
		var rules []config.Rule
		for i, dir := range []string{w.dir, other} {
			rule := config.Rule{Name: []string{"first", "second"}[i], Directory: dir, Packages: []string{key("bed")}}
			if dir == confined {
				rule.Sandbox = []string{config.EachPackage}
			}
			rules = append(rules, rule)
		}
		w.rules(rules...)
		w.confinedDoes(says(allow, "fine"))
		got := w.claude("PreToolUse", bash("ls"), map[string]any{"cwd": other})
		if !w.ran() || (got.decided() == "") != (confined != "") {
			t.Errorf("sandbox rule of %s: %q", name, got.raw)
		}
	}
}

// A hook that cannot be confined does not run, and neither blocks nor allows, unless it is required.
func TestHookWithoutSandboxDoesNotRun(t *testing.T) {
	onlyMacOS(t)
	w := confinedWorld(t, "PreToolUse")
	real := sandbox.Program
	t.Cleanup(func() { sandbox.Program = real })
	folder := testrepo.Dir(t)
	testrepo.Write(t, folder, map[string]string{
		// The real sandbox, which cannot read its profile.
		"profile": "#!/bin/sh\nexec " + real + " -p '(bad' -- /usr/bin/true\n",
		"refused": "#!/bin/sh\necho 'sandbox-exec: sandbox_apply: Operation not permitted' >&2\nexit 71\n",
	})
	for _, name := range []string{"profile", "refused"} {
		if err := os.Chmod(filepath.Join(folder, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, program := range map[string]string{
		"no sandbox program": filepath.Join(folder, "nothing"),
		"a profile error":    filepath.Join(folder, "profile"),
		"a nested sandbox":   filepath.Join(folder, "refused"),
	} {
		sandbox.Program = program
		for _, need := range [][]config.Required{nil, {required(key("bed") + "/hook/guard.sh")}} {
			w.sandboxed(nil, need...)
			w.confinedDoes(says(allow, "fine"))
			got := w.claude("PreToolUse", bash("ls"))
			want := ""
			if need != nil {
				want = deny
			}
			if w.ran() || got.decided() != want || !strings.Contains(got.SystemMessage, "cannot start in its sandbox") ||
				strings.Contains(got.raw, "exit code 2") || strings.Contains(got.raw, "the required hook") {
				t.Errorf("%s, required %v: ran %v: %s", name, need != nil, w.ran(), got.raw)
			}
		}
	}
	sandbox.Program = real
	w.sandboxed(nil, required(key("bed")+"/hook/guard.sh"))
	w.confinedDoes("")
	if got := w.claude("PreToolUse", bash("ls")); !w.ran() || got.decided() != "" {
		t.Errorf("with the sandbox: %s", got.raw)
	}
}

// The private folder of a confined package lists only what the sandbox can read, and no link leaves it.
func TestConfinedRegistry(t *testing.T) {
	w := confinedWorld(t, "PreToolUse")
	w.install(testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"orchard","plugins":[{"name":"shed","source":"./shed"}]}`,
		"shed/skills/diary/SKILL.md":      "---\ndescription: diary\n---\nText.\n",
	}))
	// "shed" is on in the project, and the package in the sandbox does not require it.
	w.configure(config.Config{Rules: []config.Rule{{
		Name: "beds", Directory: w.dir, Packages: []string{key("bed"), "shed@orchard"}, Sandbox: []string{key("bed")},
	}}})
	w.confinedDoes(`cd "$CLAUDE_CONFIG_DIR" && cat plugins/installed_plugins.json >"$CLAUDE_PLUGIN_DATA/installed"
cat settings.json >"$CLAUDE_PLUGIN_DATA/settings"
cat plugins/cache/garden/bed/*/hooks/hooks.json >"$CLAUDE_PLUGIN_DATA/through"`)
	w.claude("PreToolUse", bash("ls"))
	for name, want := range map[string]string{
		"installed": `"bed@garden"`, "settings": `"bed@garden": true`, "through": `"PreToolUse"`,
	} {
		if got := testrepo.Read(t, w.data(name)); !strings.Contains(got, want) {
			t.Errorf("%s: %q", name, got)
		}
	}
	view := catalog.Resolve(catalog.Caller{Dir: w.dir, Role: scope.DefaultRole})
	if got := testrepo.Read(t, w.data("installed")); len(view.Listed()) != 2 || strings.Contains(got, "shed@") {
		t.Errorf("%d packages are on, and the sandbox lists %s", len(view.Listed()), got)
	}
}
