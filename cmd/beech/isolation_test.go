package main

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/testrepo"
)

// outside maps each entry below dirs, without those of the Beech folder, to its mode and content.
func outside(t *testing.T, beech string, dirs ...string) map[string]string {
	t.Helper()
	result := map[string]string{}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if path == beech {
				return fs.SkipDir
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			var content []byte
			switch {
			case info.Mode()&fs.ModeSymlink != 0:
				target, err := os.Readlink(path)
				if err != nil {
					return err
				}
				content = []byte(target)
			case info.Mode().IsRegular():
				if content, err = os.ReadFile(path); err != nil {
					return err
				}
			}
			result[path] = info.Mode().String() + " " + string(content)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return result
}

// A session with hooks, an update and a removal change nothing outside the Beech folder.
func TestNothingChangesOutsideTheBeechFolder(t *testing.T) {
	beech, home := isolate(t)
	testrepo.Write(t, home, map[string]string{".claude/settings.json": "{}", ".codex/config.toml": "", "mine": "1"})
	source := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"seeds","source":"./seeds"}]}`,
		"seeds/hooks/hooks.json": `{"hooks":{"PreToolUse":[{"hooks":[` +
			`{"type":"command","command":"echo ran >>\"$CLAUDE_PLUGIN_DATA/runs\""}]}]}}`,
	})
	install(t, source)
	dir := testrepo.Dir(t)
	testrepo.Write(t, dir, map[string]string{"notes": "sow in spring"})
	testrepo.Commit(t, dir)
	writeConfig(t, beech, config.Config{
		Version: 1, SecretStore: "file",
		Rules: []config.Rule{{Name: "beds", Directory: dir, Packages: []string{"seeds@garden"}}},
	})
	before := outside(t, beech, home, dir)

	session := func() {
		t.Helper()
		run := command(t, "hook", "claude-code")
		run.Dir, run.Stdin = dir, strings.NewReader(hookEvent(dir))
		if output, err := run.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, output)
		}
	}
	runs := filepath.Join(beech, "data", "garden", "seeds", "runs")
	session()
	testrepo.Write(t, source, map[string]string{"seeds/note": "new"})
	testrepo.Commit(t, source)
	if output := yes(t, "source", "update", "garden"); !strings.Contains(output, "seeds") {
		t.Fatalf("no update: %s", output)
	}
	session()
	if got := testrepo.Read(t, runs); got != "ran\nran\n" {
		t.Fatalf("the hook ran %q", got)
	}
	yes(t, "source", "remove", "garden")
	session()

	after := outside(t, beech, home, dir)
	for _, path := range slices.Sorted(maps.Keys(after)) {
		if after[path] != before[path] {
			t.Errorf("%s is new or changed", path)
		}
	}
	if len(after) != len(before) {
		t.Errorf("%d entries before, %d after", len(before), len(after))
	}
}
