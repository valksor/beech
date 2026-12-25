package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/testrepo"
)

// opened says which of the descriptors 7 and 8 the script has, and its temporary folder. Then it waits.
const openedScript = `for n in 7 8; do if (true <&$n) 2>/dev/null; then echo "open $n"; else echo "closed $n"; fi; done >"$CLAUDE_PLUGIN_DATA/part"
echo "$TMPDIR" >>"$CLAUDE_PLUGIN_DATA/part"
mv "$CLAUDE_PLUGIN_DATA/part" "$CLAUDE_PLUGIN_DATA/said"
read line
`

func isLocked(t *testing.T, path string) bool {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	}()
	err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil && !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatal(err)
	}
	return err != nil
}

// A confined program gets nothing that the caller has open, but what Beech passes on. Without the sandbox, "beech run"
// behaves as a direct start.
func TestWhatTheCallerHasOpen(t *testing.T) {
	if err := sandbox.Available(); err != nil {
		t.Skip(err)
	}
	beech := testrepo.Isolate(t)
	noRole(t)
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	install(t, testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"seeds","source":"./seeds"}]}`,
		"seeds/scripts/opened.sh":         openedScript,
	}))
	dir, source := testrepo.Dir(t), sourceOf(t, "garden")
	said := filepath.Join(beech, "data", "garden", "seeds", "said")
	snapshot := filepath.Join(beech, "store", "garden", source.Active, "snapshot.json")
	file, err := os.Open(filepath.Join(os.Getenv("HOME"), ".."))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	})
	for name, test := range map[string]struct {
		confined bool
		grant    config.Grant
	}{
		"no sandbox": {},
		// On macOS, the program replaces Beech here, and gets the locks that Beech leaves open for it.
		"a sandbox":               {confined: true, grant: config.Grant{HereDocuments: true}},
		"a sandbox with a parent": {confined: true},
	} {
		rule := config.Rule{Name: "beds", Directory: dir, Packages: []string{"seeds@garden"}}
		want := "open 7\nopen 8\n"
		if test.confined {
			rule.Sandbox, want = []string{config.EachPackage}, "closed 7\nclosed 8\n"
		}
		test.grant.Source = source.Address
		writeConfig(t, beech, config.Config{
			Version: 1, SecretStore: "file", Rules: []config.Rule{rule},
			Grants: map[string]config.Grant{"seeds@garden": test.grant},
		})
		if err := os.RemoveAll(said); err != nil {
			t.Fatal(err)
		}
		run := command(t, "run", "seeds", "--", "sh", filepath.Join(seeds(t, dir).Root, "scripts", "opened.sh"))
		var problems strings.Builder
		run.Dir, run.Stderr = dir, &problems
		// The descriptors 3 to 8 of Beech.
		run.ExtraFiles = []*os.File{file, file, file, file, file, file}
		input, err := run.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := run.Start(); err != nil {
			t.Fatal(err)
		}
		got := outcome(t, said, "the script did not start: "+problems.String())
		lines := strings.Split(got, "\n")
		if len(lines) < 3 {
			t.Fatalf("%s: %q", name, got)
		}
		temporary := lines[2]
		if !strings.HasPrefix(got, want) {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
		if !isLocked(t, snapshot) {
			t.Errorf("%s: the snapshot is not held while the program runs", name)
		}
		if test.confined && !isLocked(t, temporary) {
			t.Errorf("%s: the temporary folder %q is not held (%s)", name, temporary, runtime.GOOS)
		}
		if _, err := io.WriteString(input, "done\n"); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(input.Close(), run.Wait()); err != nil {
			t.Errorf("%s: %v: %s", name, err, problems.String())
		}
		if isLocked(t, snapshot) {
			t.Errorf("%s: the snapshot stays held", name)
		}
	}
}
