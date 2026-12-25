package claudedir

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// helperArgument makes the test binary a process that writes one folder.
const helperArgument = "write-folder"

func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == helperArgument {
		if _, err := fill(os.Args[2], samples(os.Args[3])); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fill(folder string, registry Registry) (reports []string, err error) {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	return Sync(root, folder, registry, func() (func() error, error) {
		return store.Flock(context.Background(), filepath.Join(folder, "lock"))
	})
}

func samples(snapshot string) Registry {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	var listed []catalog.Listed
	for _, name := range []string{"seeds", "tools", "hoses"} {
		listed = append(listed, catalog.Listed{
			Name: name, Marketplace: "garden", Version: "1.0.0", Commit: "abc",
			Root: filepath.Join(snapshot, name), Market: snapshot, Source: "https://github.com/a/garden.git",
			Approved: at, Checked: at,
		})
	}
	return Build(listed, Registry{})
}

func folder(t *testing.T) (dir, snapshot string) {
	t.Helper()
	dir, snapshot = testrepo.Dir(t), testrepo.Dir(t)
	testrepo.Write(t, snapshot, map[string]string{"seeds/file": "s", "tools/file": "t", "hoses/file": "h"})
	return dir, snapshot
}

func enabled(t *testing.T, dir string) []string {
	t.Helper()
	var found struct {
		Enabled map[string]bool `json:"enabledPlugins"`
	}
	if err := json.Unmarshal([]byte(testrepo.Read(t, filepath.Join(dir, settingsFile))), &found); err != nil {
		t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(found.Enabled))
}

// times are the modification times of everything in the folder, also of the links.
func times(t *testing.T, dir string) map[string]time.Time {
	t.Helper()
	result := map[string]time.Time{}
	err := filepath.WalkDir(dir, func(name string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(name)
		if err == nil {
			result[name] = info.ModTime()
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestWriting(t *testing.T) {
	dir, snapshot := folder(t)
	want := []string{"hoses@garden", "seeds@garden", "tools@garden"}
	if reports, err := fill(dir, samples(snapshot)); err != nil || len(reports) > 0 {
		t.Fatal(reports, err)
	}
	if got := enabled(t, dir); !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
	link := filepath.Join(dir, "plugins", "cache", "garden", "seeds", "1.0.0")
	if got := testrepo.Read(t, filepath.Join(link, "file")); got != "s" {
		t.Errorf("the link: %q", got)
	}
	markets := testrepo.Read(t, filepath.Join(dir, "plugins", "known_marketplaces.json"))
	for _, part := range []string{`"source": "github"`, `"repo": "a/garden"`, `"lastUpdated": "2026-01-02T03:04:05.000Z"`} {
		if !strings.Contains(markets, part) {
			t.Errorf("%s is not in %s", part, markets)
		}
	}

	// Nothing is written when nothing differs.
	before := times(t, dir)
	if _, err := fill(dir, samples(snapshot)); err != nil {
		t.Fatal(err)
	}
	if after := times(t, dir); !maps.Equal(before, after) {
		t.Errorf("something was written: %v, %v", before, after)
	}

	// Other members of settings.json stay with their order, and only "enabledPlugins" changes.
	settings := filepath.Join(dir, settingsFile)
	testrepo.Write(t, dir, map[string]string{
		settingsFile: `{"zeta": 1, "enabledPlugins": {"other@x": true}, "alpha": {"b": 2, "a": 1}}`,
	})
	if _, err := fill(dir, samples(snapshot)); err != nil {
		t.Fatal(err)
	}
	text := testrepo.Read(t, settings)
	order := []int{}
	for _, name := range []string{`"zeta"`, `"enabledPlugins"`, `"alpha"`, `"b"`, `"a"`} {
		order = append(order, strings.Index(text, name))
	}
	if !slices.IsSorted(order) || order[0] < 0 || strings.Contains(text, "other@x") {
		t.Errorf("%s", text)
	}

	// A package that goes takes its links and empty folders with it.
	less := samples(snapshot)
	delete(less.Plugins, "seeds@garden")
	if _, err := fill(dir, less); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "plugins", "cache", "garden", "seeds")); !os.IsNotExist(err) {
		t.Errorf("seeds stays: %v", err)
	}
	if got := testrepo.Read(t, filepath.Join(snapshot, "seeds", "file")); got != "s" {
		t.Errorf("the target: %q", got)
	}
}

func TestWhatStays(t *testing.T) {
	dir, snapshot := folder(t)
	testrepo.Write(t, dir, map[string]string{
		settingsFile: `["no object"]`, "plugins/cache/garden/seeds/1.0.0/own": "mine",
	})
	reports, err := fill(dir, samples(snapshot))
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 2 || !strings.Contains(strings.Join(reports, "\n"), "not a link of Beech") ||
		!strings.Contains(strings.Join(reports, "\n"), "not a JSON object") {
		t.Errorf("%q", reports)
	}
	if got := testrepo.Read(t, filepath.Join(dir, settingsFile)); got != `["no object"]` {
		t.Errorf("settings.json: %q", got)
	}
	if got := testrepo.Read(t, filepath.Join(dir, "plugins", "cache", "garden", "seeds", "1.0.0", "own")); got != "mine" {
		t.Errorf("the folder: %q", got)
	}
	if got := testrepo.Read(t, filepath.Join(dir, "plugins", "cache", "garden", "tools", "1.0.0", "file")); got != "t" {
		t.Errorf("the others are written: %q", got)
	}
}

func TestTwentyProcesses(t *testing.T) {
	dir, snapshot := folder(t)
	var wait sync.WaitGroup
	for range 20 {
		wait.Go(func() {
			child := exec.Command(os.Args[0], helperArgument, dir, snapshot)
			child.Env = append(os.Environ(), "GORACE=atexit_sleep_ms=0")
			if out, err := child.CombinedOutput(); err != nil {
				t.Errorf("%v: %s", err, out)
			}
		})
	}
	wait.Wait()
	if got := enabled(t, dir); len(got) != 3 {
		t.Errorf("%v", got)
	}
	for _, name := range []string{"seeds", "tools", "hoses"} {
		if _, err := os.Stat(filepath.Join(dir, "plugins", "cache", "garden", name, "1.0.0", "file")); err != nil {
			t.Error(err)
		}
	}
	left, err := filepath.Glob(filepath.Join(dir, "plugins", "*.tmp-*"))
	if err != nil || len(left) > 0 {
		t.Errorf("%v %v", left, err)
	}
}

// claude is a profile of Claude Code with plugins: "loaded" counts, and each other one does not.
func claude(t *testing.T, project string) (profile string, plugins string) {
	t.Helper()
	profile, plugins = testrepo.Dir(t), testrepo.Dir(t)
	installed := map[string]any{}
	add := func(name, scope, projectPath string, exists bool) {
		path := filepath.Join(plugins, name)
		if exists {
			testrepo.Write(t, path, map[string]string{"file": name})
		}
		installed[name+"@shed"] = []any{map[string]string{
			"scope": scope, "projectPath": projectPath, "installPath": path, "version": "2.0",
			"installedAt": "2026-01-01T00:00:00.000Z", "lastUpdated": "2026-01-01T00:00:00.000Z",
		}}
	}
	add("loaded", "user", "", true)
	add("off", "user", "", true)
	add("here", "project", project, true)
	add("elsewhere", "project", t.TempDir(), true)
	add("gone", "user", "", false)
	add("local", "user", "", true)
	encode := func(value any) string {
		data, err := json.Marshal(value, json.Deterministic(true))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	testrepo.Write(t, profile, map[string]string{
		"plugins/installed_plugins.json": encode(map[string]any{"version": 2, "plugins": installed}),
		"plugins/known_marketplaces.json": encode(map[string]any{"shed": map[string]any{
			"source": map[string]string{"source": "github", "repo": "a/shed"}, "installLocation": plugins,
		}, "bare": map[string]any{
			"source": map[string]string{"source": "github", "repo": "a/bare"}, "installLocation": plugins,
		}}),
		settingsFile: `{"enabledPlugins":{"loaded@shed":true,"off@shed":false,"here@shed":true,"elsewhere@shed":true,` +
			`"gone@shed":true,"local@shed":true}}`,
	})
	return profile, plugins
}

func TestNativePlugins(t *testing.T) {
	project := testrepo.Dir(t)
	profile, plugins := claude(t, project)
	testrepo.Write(t, project, map[string]string{".claude/settings.local.json": `{"enabledPlugins":{"local@shed":false}}`})
	native, err := Native(profile, project, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(native.Plugins)); !slices.Equal(got, []string{"here@shed", "loaded@shed"}) {
		t.Errorf("%v", got)
	}
	// The record of a marketplace without a loaded plugin is not taken over.
	if got := slices.Sorted(maps.Keys(native.Markets)); !slices.Equal(got, []string{"shed"}) {
		t.Errorf("markets: %v", got)
	}
	// Another project has its own.
	other, err := Native(profile, testrepo.Dir(t), "")
	if err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(other.Plugins)); !slices.Equal(got, []string{"loaded@shed", "local@shed"}) {
		t.Errorf("%v", got)
	}

	// Beech wins with the same plugin and the same marketplace name.
	at := time.Unix(0, 0)
	both := Build([]catalog.Listed{{
		Name: "loaded", Marketplace: "shed", Version: "3.0", Root: filepath.Join(plugins, "loaded"), Market: project,
		Source: "/x", Approved: at, Checked: at,
	}}, native)
	if both.Plugins["loaded@shed"].Version != "3.0" || both.Markets["shed"].Folder != project || len(both.Plugins) != 2 {
		t.Errorf("%+v", both)
	}
	dir := testrepo.Dir(t)
	if _, err := fill(dir, Build(nil, native)); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "plugins", "cache", "shed", "loaded", "2.0", "file")
	if got := testrepo.Read(t, link); got != "loaded" {
		t.Errorf("the link: %q", got)
	}
}

func TestABrokenProfileFileGivesNoPlugin(t *testing.T) {
	for _, file := range []string{"plugins/installed_plugins.json", "plugins/known_marketplaces.json", settingsFile} {
		profile, _ := claude(t, testrepo.Dir(t))
		testrepo.Write(t, profile, map[string]string{file: "{"})
		native, err := Native(profile, testrepo.Dir(t), "")
		if err == nil || len(native.Plugins) > 0 {
			t.Errorf("%s: %v %v", file, native, err)
		}
	}
	// A profile without plugins is no problem.
	if native, err := Native(testrepo.Dir(t), testrepo.Dir(t), ""); err != nil || len(native.Plugins) > 0 {
		t.Errorf("%v %v", native, err)
	}
}
