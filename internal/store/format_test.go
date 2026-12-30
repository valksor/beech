package store

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

// A Beech with another parser must not refuse or misread a snapshot that an older one stored.
func TestOtherFormatIsParsedAgain(t *testing.T) {
	beech := testrepo.Isolate(t)
	repo := testrepo.Example(t)
	testrepo.Git(t, repo, "", "update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("1", 40)+",vendor/other")
	testrepo.Git(t, repo, "", "commit", "--quiet", "--message", "submodule")
	home := open(t)
	built := add(t, home, repo)
	file := filepath.Join(beech, "store", "garden", built.ID, snapshotFile)
	if built.Format != snapshotFormat || built.Marketplace.Unsupported[0].Kind != "submodule" {
		t.Fatalf("%+v", built)
	}
	legacySnapshot(t, home, Snapshot{Dir: filepath.Dir(file)})

	var stored map[string]any
	if err := json.Unmarshal([]byte(read(t, file)), &stored); err != nil {
		t.Fatal(err)
	}
	rewrite := func() {
		t.Helper()
		data, err := json.Marshal(stored)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(file, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The format of this Beech is read strictly.
	stored["extra"] = true
	rewrite()
	if _, err := home.Load("garden"); err == nil {
		t.Error("an unknown key must be refused")
	}
	// Part 1 wrote no format. The stored packages are not used then.
	delete(stored, "format")
	market := stored["marketplace"].(map[string]any)
	market["packages"] = []any{map[string]any{"name": 7, "oldKey": 1}}
	rewrite()
	loaded, err := home.Load("garden")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ID != built.ID || loaded.Digest != built.Digest || loaded.Format != snapshotFormat ||
		!reflect.DeepEqual(loaded.Marketplace, built.Marketplace) {
		t.Errorf("parsed again:\n%+v\nbuilt:\n%+v", loaded.Marketplace, built.Marketplace)
	}
	// An update starts from the old snapshot.
	testrepo.Write(t, repo, map[string]string{"later.txt": "later\n"})
	testrepo.Commit(t, repo)
	next := update(t, home, "garden")
	if next.ID == built.ID || next.Format != snapshotFormat {
		t.Errorf("after the update: %s, format %d", next.ID, next.Format)
	}
}

func TestExecutablesOfSkills(t *testing.T) {
	testrepo.Isolate(t)
	snapshot := add(t, open(t), testrepo.Example(t))
	var found []string
	for _, pkg := range snapshot.Marketplace.Packages {
		for _, item := range pkg.Items {
			for _, file := range item.Executables {
				found = append(found, item.Name+" "+file)
			}
		}
	}
	if want := []string{"pruning skills/pruning/scripts/count.sh"}; !slices.Equal(found, want) {
		t.Errorf("%v", found)
	}
}
