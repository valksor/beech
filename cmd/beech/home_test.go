package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/testrepo"
)

func TestMirrorHomeAndSandboxChoices(t *testing.T) {
	beech, _ := isolate(t)
	dir := testrepo.Dir(t)
	testrepo.Write(t, dir, map[string]string{
		"guard.sh": "cat ~/.claude/plugins/installed_plugins.json\n",
		".claude/settings.json": `{"hooks":{"PreToolUse":[{"hooks":[` +
			`{"type":"command","command":"sh guard.sh"},{"type":"command","command":"true","args":[]}]}]}}`,
	})
	install(t, testrepo.Example(t))
	refused := func(want string, args ...string) {
		t.Helper()
		before := testrepo.Read(t, filepath.Join(beech, "config.json"))
		output, err := inTerminal(t, "yes\n", args...)
		if err == nil || !strings.Contains(output, want) ||
			testrepo.Read(t, filepath.Join(beech, "config.json")) != before {
			t.Errorf("%v: %v: %s", args, err, output)
		}
	}
	project := []string{"project", "set", dir, "--hooks", "on"}
	for _, name := range []string{"plugins", "Settings.json", ".credentials.json", "a/b", "..", ""} {
		refused(`home`, "rule", "set", "beds", "--dir", dir, "--mirror-home", "seeds@garden="+name)
		refused(`home`, append(project, "--mirror-home="+name)...)
	}
	refused("give --sandbox too", append(project, "--read", "/usr/share")...)
	refused("cannot be granted", append(project, "--sandbox", "--read", "~/")...)
	refused("takes no other flag", "project", "set", dir, "--hooks", "off", "--sandbox")

	output, err := inTerminal(t, "yes\n", "rule", "set", "beds", "--dir", dir, "--package", "seeds@garden",
		"--mirror-home", "seeds@garden=locks,tool.json")
	if err != nil || !strings.Contains(output, "Mirrored home: the programs of seeds@garden") ||
		!strings.Contains(output, "locks, tool.json") {
		t.Fatalf("%v: %s", err, output)
	}
	if got := settings(t, beech).Rules[0].Home["seeds@garden"].Link; !slices.Equal(got, []string{"locks", "tool.json"}) {
		t.Errorf("%v", got)
	}

	// The note on fixed paths goes away for what has a mirrored home.
	if got := shownIn(t, dir); !slices.Equal(got.FixedPaths, []string{"project"}) {
		t.Errorf("%v", got.FixedPaths)
	}
	output, err = inTerminal(t, "yes\n", append(project, "--mirror-home", "--sandbox", "--read", "/usr/share")...)
	if err != nil || !strings.Contains(output, "in its sandbox") || !strings.Contains(output, "shell wrapper") || !strings.Contains(output, "read /usr/share") ||
		!strings.Contains(output, "Mirrored home: these hooks") {
		t.Fatalf("%v: %s", err, output)
	}
	entry := settings(t, beech).Projects[0]
	if entry.Home == nil || len(entry.Home.Link) > 0 || !entry.Sandbox ||
		!slices.Equal(entry.Grant.Read, []string{"/usr/share"}) {
		t.Errorf("%+v %+v", entry, entry.Grant)
	}
	got := shownIn(t, dir)
	if len(got.FixedPaths) > 0 || !slices.ContainsFunc(got.Sandbox, func(s shownSandbox) bool {
		return s.Package == config.ProjectKey && s.Grant != nil
	}) {
		t.Errorf("%v %+v", got.FixedPaths, got.Sandbox)
	}
}

func TestConnectAndShowTheWrapper(t *testing.T) {
	beech, home := isolate(t)
	claude := folder(t, filepath.Join(home, ".claude"))
	dir := testrepo.Dir(t)
	testrepo.Write(t, dir, map[string]string{".claude/settings.json": `{"hooks":{"PreToolUse":[{"hooks":[` +
		`{"type":"command","command":"true"},{"type":"command","command":"true","args":[]},` +
		`{"type":"command","command":"dir","shell":"powershell"}]}]}}`})
	output, err := inTerminal(t, "yes\n", "connect", "claude-code")
	for _, part := range []string{
		"CLAUDE_CODE_SHELL_PREFIX", connect.WrapperFile(beech), "optional", "before you remove Beech",
	} {
		if err != nil || !strings.Contains(output, part) {
			t.Errorf("connect misses %q: %v: %s", part, err, output)
		}
	}
	if info, err := os.Stat(connect.WrapperFile(beech)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("%v", err)
	}
	got := shownIn(t, dir)
	if len(got.Profiles) != 1 || got.Profiles[0].WrapperStatus != connect.Missing {
		t.Errorf("%+v", got.Profiles)
	}
	var covered []string
	for _, hook := range got.ProjectHooks {
		covered = append(covered, hook.Command+"|"+hook.Wrapper)
	}
	if want := []string{"true|", "true|" + notWrapped, "dir|" + notWrapped}; !slices.Equal(covered, want) {
		t.Errorf("%q", covered)
	}

	// The cleanup writes the file again.
	if err := os.Remove(connect.WrapperFile(beech)); err != nil {
		t.Fatal(err)
	}
	install(t, testrepo.Example(t))
	if output, err := inTerminal(t, "yes\n", "source", "remove", "garden"); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	if _, err := os.Stat(connect.WrapperFile(beech)); err != nil {
		t.Errorf("after the cleanup: %v", err)
	}

	output, err = inTerminal(t, "yes\n", "disconnect", "claude-code", "--profile", claude)
	if err != nil || !strings.Contains(output, "remove it from "+filepath.Join(claude, "settings.json")) {
		t.Errorf("%v: %s", err, output)
	}
}

// The sandbox has its own home: no mirrored one is made, and a linked item of the real home needs a grant.
func TestNoMirroredHomeInTheSandbox(t *testing.T) {
	if err := sandbox.Available(); err != nil {
		t.Skip(err)
	}
	beech, home := isolate(t)
	dir := testrepo.Dir(t)
	testrepo.Write(t, home, map[string]string{".claude/locks/one": "planted"})
	install(t, testrepo.Example(t))
	item := filepath.Join(home, ".claude", "locks", "one")
	rule := config.Rule{
		Name: "beds", Directory: dir, Packages: []string{"seeds@garden"}, Sandbox: []string{"seeds@garden"},
		Home: map[string]config.Mirror{"seeds@garden": {Link: []string{"locks"}}},
	}
	for name, test := range map[string]struct {
		grants map[string]config.Grant
		want   string
	}{
		"no grant": {},
		"granted": {
			grants: map[string]config.Grant{"seeds@garden": {
				Source: sourceOf(t, "garden").Address, Read: []string{filepath.Dir(item)},
			}},
			want: "planted",
		},
	} {
		writeConfig(t, beech, config.Config{
			Version: 1, SecretStore: "file", Rules: []config.Rule{rule}, Grants: test.grants,
		})
		stdout, stderr, err := beechIn(t, dir, "run", "seeds", "--", "cat", item)
		if stdout != test.want || (err == nil) != (test.want != "") ||
			!strings.Contains(stderr, "there is no mirrored home for package seeds@garden") {
			t.Errorf("%s: %v: %q %q", name, err, stdout, stderr)
		}
		stdout, stderr, err = beechIn(t, dir, "run", "seeds", "--", "printenv", "HOME")
		if err != nil || strings.HasPrefix(stdout, filepath.Join(beech, "homes")) || strings.TrimSpace(stdout) == home {
			t.Errorf("%s: HOME is %q: %v: %s", name, stdout, err, stderr)
		}
	}
}
