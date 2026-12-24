package mirror_test

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/mirror"
	"github.com/valksor/beech/internal/testrepo"
)

// world is a "real" home, a Claude-shaped folder and a Beech home, all for a test.
type world struct {
	beech, real, claude string
}

func newWorld(t *testing.T) world {
	t.Helper()
	w := world{beech: testrepo.Dir(t), real: testrepo.Dir(t), claude: testrepo.Dir(t)}
	testrepo.Write(t, w.real, map[string]string{
		"notes": "mine", "work/plan": "dig", ".claude.json": "login", ".claude/settings.json": "{}",
		".claude/locks/one": "1", ".claude/tool.json": "tool", ".claude/.credentials.json": "secret",
		".claude/plugins/installed_plugins.json": "native",
	})
	testrepo.Write(t, w.claude, map[string]string{"plugins/installed_plugins.json": "beech", "settings.json": "{}"})
	return w
}

func (w world) home() mirror.Home {
	return mirror.Home{Owner: "package seeds@garden", Real: w.real, Claude: w.claude, Link: []string{"locks", "tool.json"}}
}

func (w world) build(t *testing.T) (string, []string) {
	t.Helper()
	path, reports, err := w.home().Make(w.beech)
	if err != nil {
		t.Fatal(err)
	}
	return path, reports
}

// tree is all below dir: each file with its content and each link with its target. It follows no link.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	result := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return err
		}
		name, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		switch {
		case entry.IsDir():
			result[name] = "folder"
		case entry.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			result[name] = "-> " + target
			return err
		default:
			result[name] = testrepo.Read(t, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	return slices.Sorted(maps.Keys(tree(t, dir)))
}

func TestMirroredHome(t *testing.T) {
	w := newWorld(t)
	before := tree(t, w.real)
	path, reports := w.build(t)
	if len(reports) > 0 {
		t.Errorf("reports: %v", reports)
	}
	want := map[string]string{
		"notes": "-> " + w.real + "/notes", "work": "-> " + w.real + "/work", ".claude": "folder",
		".claude/plugins": "-> " + w.claude + "/plugins", ".claude/settings.json": "-> " + w.claude + "/settings.json",
		".claude/locks": "-> " + w.real + "/.claude/locks", ".claude/tool.json": "-> " + w.real + "/.claude/tool.json",
	}
	if got := tree(t, path); !maps.Equal(got, want) {
		t.Errorf("the mirrored home is %v", got)
	}
	if got := testrepo.Read(t, filepath.Join(path, ".claude", "plugins", "installed_plugins.json")); got != "beech" {
		t.Errorf("the plugins are those of Beech: %q", got)
	}
	// A script changes a named item, and nothing else of the real ".claude" changes.
	testrepo.Write(t, path, map[string]string{".claude/locks/two": "2"})
	after := tree(t, w.real)
	before[".claude/locks/two"] = "2"
	if !maps.Equal(after, before) {
		t.Errorf("the real home changed: %v", after)
	}
}

func TestMirroredHomeFollowsTheRealHome(t *testing.T) {
	w := newWorld(t)
	path, _ := w.build(t)
	testrepo.Write(t, w.real, map[string]string{"new": "here"})
	if err := os.Remove(filepath.Join(w.real, "notes")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(w.real, ".claude", "tool.json")); err != nil {
		t.Fatal(err)
	}
	_, reports := w.build(t)
	if got := names(t, path); !slices.Contains(got, "new") || slices.Contains(got, "notes") ||
		slices.Contains(got, ".claude/tool.json") {
		t.Errorf("%v", got)
	}
	if len(reports) != 1 || !strings.Contains(reports[0], "tool.json of the mirrored home is missing") {
		t.Errorf("%v", reports)
	}
}

// What a script makes stays, also a link of its own to a file of the real home, and is reported.
func TestMirroredHomeKeepsWhatAScriptMade(t *testing.T) {
	w := newWorld(t)
	path, _ := w.build(t)
	replaced := filepath.Join(path, ".claude", "settings.json")
	if err := os.Remove(replaced); err != nil {
		t.Fatal(err)
	}
	testrepo.Write(t, path, map[string]string{"made": "by a script", ".claude/settings.json": "own"})
	if err := os.Symlink(filepath.Join(w.real, "notes"), filepath.Join(path, "shortcut")); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		_, reports := w.build(t)
		text := strings.Join(reports, "\n")
		for _, part := range []string{"made is new", "shortcut is new", "settings.json is not the link of Beech"} {
			if !strings.Contains(text, part) {
				t.Errorf("no report %q in %v", part, reports)
			}
		}
	}
	got := tree(t, path)
	if got["made"] != "by a script" || got[".claude/settings.json"] != "own" || got["shortcut"] == "" {
		t.Errorf("%v", got)
	}
	problems, err := mirror.Problems(w.beech)
	if err != nil || len(problems) != 3 || !strings.Contains(problems[0], "package seeds@garden") {
		t.Errorf("%v: %v", err, problems)
	}
}

func TestMirroredHomeWritesOnlyWhatDiffers(t *testing.T) {
	w := newWorld(t)
	path, _ := w.build(t)
	before, err := os.Lstat(filepath.Join(path, "work"))
	if err != nil {
		t.Fatal(err)
	}
	// A program in a mirrored home has it as HOME, and that is not mirrored again.
	nested := w.home()
	nested.Real = path
	again, _, err := nested.Make(w.beech)
	if err != nil || again != path {
		t.Fatalf("%q: %v", again, err)
	}
	after, err := os.Lstat(filepath.Join(path, "work"))
	if err != nil || !os.SameFile(before, after) {
		t.Errorf("a link that was right is new: %v", err)
	}
}

func TestCleanupKeepsTheRealHome(t *testing.T) {
	for name, own := range map[string]bool{"links only": false, "a file of a script": true} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			path, _ := w.build(t)
			if own {
				testrepo.Write(t, path, map[string]string{".claude/made": "kept"})
			}
			before := tree(t, w.real)
			if err := mirror.Cleanup(w.beech); err != nil {
				t.Fatal(err)
			}
			if len(names(t, path)) == 0 {
				t.Fatal("removed while its Claude folder is there")
			}
			if err := os.RemoveAll(w.claude); err != nil {
				t.Fatal(err)
			}
			if err := mirror.Cleanup(w.beech); err != nil {
				t.Fatal(err)
			}
			// "work" is a link to a folder, so a cleanup that follows links would empty it.
			if got := tree(t, w.real); !maps.Equal(got, before) {
				t.Errorf("the real home changed: %v", got)
			}
			_, err := os.Lstat(filepath.Dir(path))
			switch {
			case !own && !errors.Is(err, fs.ErrNotExist):
				t.Errorf("the folder stays: %v", err)
			case own:
				if got := tree(t, path); !maps.Equal(got, map[string]string{".claude": "folder", ".claude/made": "kept"}) {
					t.Errorf("%v", got)
				}
			}
		})
	}
}
