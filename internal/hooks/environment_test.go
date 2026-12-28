package hooks

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
)

func TestEnvironmentOfAHook(t *testing.T) {
	w := newWorld(t, map[string]plugin{"a": hooked(t, map[string][]group{
		"PreToolUse": {on("", "env")}, "SessionStart": {on("", "env")}, "CwdChanged": {on("", "env")},
		"Setup": {on("", "env")},
	})})
	rule := w.rule("a")
	rule.Env = map[string]string{"BED_SIZE": "4"}
	w.rules(rule)
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	pkg := catalog.Resolve(catalog.Caller{Dir: w.dir, Role: scope.DefaultRole}).ProgramPackage(key("a"))
	binding := secrets.Binding{Source: pkg.Source, Package: pkg.Name, Variable: "SEED_KEY"}
	if err := secrets.Open(home, "file").Set(t.Context(), binding, "stored", ""); err != nil {
		t.Fatal(err)
	}
	w.env = []string{
		"HOME=" + w.home, "PATH=" + w.dir + "/bin:" + os.Getenv("PATH"), "CLAUDE_PROJECT_DIR=" + w.dir, "LC_ALL=C",
		"LANG=C", "USER=gardener", "CLIENT_TOKEN=planted", "CLAUDE_CODE_SESSION_ID=1", "BEECH_ROLE=default",
		"CLAUDE_ENV_FILE=/tmp/beds.env",
	}
	w.does("env", `awk 'BEGIN { for (name in ENVIRON) print name }' >"$HOME/names"
printf '%s %s' "$BED_SIZE" "$SEED_KEY" >"$HOME/values"
printf '%s' "$PATH" >"$HOME/path"
printf '%s' "$CLAUDE_ENV_FILE" >"$HOME/file"`)
	w.claude("PreToolUse", bash("ls"))

	// The shell adds its own names.
	names := slices.DeleteFunc(strings.Fields(w.read("names")), func(name string) bool {
		return slices.Contains([]string{"PWD", "SHLVL", "_", "OLDPWD"}, name)
	})
	slices.Sort(names)
	want := []string{
		"BED_SIZE", "CLAUDE_CONFIG_DIR", "CLAUDE_PLUGIN_DATA", "CLAUDE_PLUGIN_ROOT", "CLAUDE_PROJECT_DIR", "HOME",
		"LANG", "LC_ALL", "PATH", "PLUGIN_DATA", "PLUGIN_ROOT", "SEED_KEY", "USER",
	}
	if !slices.Equal(names, want) {
		t.Errorf("%v", names)
	}
	if got := w.read("values"); got != "4 stored" {
		t.Errorf("the values: %q", got)
	}
	if got := w.read("path"); strings.Contains(got, w.dir) || got == "" {
		t.Errorf("PATH: %q", got)
	}
	for event, file := range map[string]string{
		"PreToolUse": "", "SessionStart": "/tmp/beds.env", "CwdChanged": "/tmp/beds.env", "Setup": "/tmp/beds.env",
	} {
		w.claude(event, bash("ls"))
		if got := w.read("file"); got != file {
			t.Errorf("%s: CLAUDE_ENV_FILE is %q", event, got)
		}
	}
}

func TestExecForm(t *testing.T) {
	direct := map[string]any{
		"type": "command", "command": "sh",
		"args": []string{"${CLAUDE_PLUGIN_ROOT}/h/direct.sh", "${CLAUDE_PROJECT_DIR} $HOME"},
	}
	package_ := hooked(t, map[string][]group{"PreToolUse": {{Hooks: []map[string]any{direct}}}})
	package_["h/direct.sh"] = `printf '%s' "$1" >"$HOME/arg"`
	w := newWorld(t, map[string]plugin{"a": package_})
	w.claude("PreToolUse", bash("ls"))
	if got := w.read("arg"); got != w.dir+" $HOME" {
		t.Errorf("no shell reads the arguments, but Beech fills in the folders: %q", got)
	}
}
