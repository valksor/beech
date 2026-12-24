package store

import (
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

func TestPrivateFoldersGoWithTheData(t *testing.T) {
	beech := testrepo.Isolate(t)
	home := open(t)
	add(t, home, testrepo.New(t, testrepo.Market("m")))
	testrepo.Write(t, beech, map[string]string{
		"sandbox/package/m/a/home/x": "1", "sandbox/package/m/b/home/x": "1", "sandbox/package/other/a/home/x": "1",
	})
	// What a program made cannot stop the removal.
	protect(t, beech+"/sandbox/package/m/a/home", 0o500)
	if found, err := home.DataFolders("m"); err != nil || len(found) != 2 {
		t.Errorf("%v: %+v", err, found)
	}
	if err := home.RemoveData(bg, "m", "a"); err != nil {
		t.Fatal(err)
	}
	if stored(t, beech, "sandbox", "package", "m", "a") || !stored(t, beech, "sandbox", "package", "m", "b") {
		t.Error("only the folder of the package must go")
	}
	forget(t, home, "m")
	if stored(t, beech, "sandbox", "package", "m") || !stored(t, beech, "sandbox", "package", "other", "a", "home", "x") {
		t.Error("only the folders of the marketplace must go")
	}
}
