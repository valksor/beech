package launch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// gardener installs a package with a script that needs an interpreter, and returns the project of its rule.
func gardener(t *testing.T) (project string) {
	t.Helper()
	beech := testrepo.Isolate(t)
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"m","plugins":[{"name":"a","source":"./a"}]}`,
		"a/skills/s/SKILL.md":             "A.\n",
		"a/scripts/path.sh":               "echo real\necho \"$PATH\"\n",
	})
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	found, err := home.Prepare(context.Background(), repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(home.Activate(context.Background(), found), found.Close()); err != nil {
		t.Fatal(err)
	}
	project = testrepo.Dir(t)
	testrepo.Write(t, beech, map[string]string{"config.json": fmt.Sprintf(
		`{"version":1,"rules":[{"name":"r","directory":%q,"packages":["a@m"]}]}`, project)})
	return project
}

// planted puts an "sh" into dir that says so.
func planted(t *testing.T, dir string) string {
	t.Helper()
	testrepo.Write(t, dir, map[string]string{"sh": "#!/bin/sh\necho planted\n"})
	if err := os.Chmod(filepath.Join(dir, "sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func link(t *testing.T, target, name string) string {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestRunLeavesOutWritableFolders(t *testing.T) {
	main := gardener(t)
	testrepo.Commit(t, planted(t, filepath.Join(main, "tools")))
	// The rule matches the main checkout, and the caller works in a linked worktree of it.
	testrepo.Commit(t, main)
	project := filepath.Join(testrepo.Dir(t), "tree")
	testrepo.Git(t, main, "", "worktree", "add", "--quiet", "--detach", project)
	planted(t, filepath.Join(project, "tools"))

	temporary, shared, other := testrepo.Dir(t), testrepo.Dir(t), testrepo.Dir(t)
	planted(t, filepath.Join(temporary, "tools"))
	planted(t, filepath.Join(shared, "tools"))
	planted(t, filepath.Join(other, "tools"))
	old := sharedTemporary
	sharedTemporary = shared
	t.Cleanup(func() { sharedTemporary = old })

	view := catalog.Resolve(catalog.Caller{Dir: project, Role: scope.DefaultRole})
	path := func(entries ...string) (string, string) {
		t.Helper()
		client := []string{"TMPDIR=" + temporary, "PATH=" + strings.Join(entries, ":"), "HOME=" + os.Getenv("HOME")}
		got, err := Run(context.Background(), context.Background(), view, client,
			Call{Package: "a", Command: []string{"sh", "scripts/path.sh"}, Timeout: 20 * time.Second})
		if err != nil || got.ExitCode != 0 {
			t.Fatalf("%v: %v %+v", entries, err, got)
		}
		first, rest, _ := strings.Cut(strings.TrimSuffix(got.Stdout, "\n"), "\n")
		return first, rest
	}

	for name, entry := range map[string]string{
		"the project":                   filepath.Join(project, "tools"),
		"the project itself":            planted(t, project),
		"the main checkout":             filepath.Join(main, "tools"),
		"TMPDIR":                        filepath.Join(temporary, "tools"),
		"the shared temporary folder":   filepath.Join(shared, "tools"),
		"a link into the project":       link(t, filepath.Join(project, "tools"), filepath.Join(other, "to-project")),
		"a link into a temporary place": link(t, filepath.Join(shared, "tools"), filepath.Join(other, "to-shared")),
		"a relative folder":             "tools",
		"a folder that does not exist":  filepath.Join(other, "later"),
	} {
		first, rest := path(entry, "/bin")
		if first != "real" || strings.Contains(rest, "tools") || strings.Contains(rest, "later") || strings.Contains(rest, "to-") {
			t.Errorf("%s: %q, PATH %s", name, first, rest)
		}
	}
	// The other direction: a folder that the agent cannot write stays, also through a link, which is resolved.
	for name, entry := range map[string]string{
		"another folder":        filepath.Join(other, "tools"),
		"a link to it":          link(t, filepath.Join(other, "tools"), filepath.Join(other, "to-tools")),
		"a link in the project": link(t, filepath.Join(other, "tools"), filepath.Join(project, "out")),
	} {
		if first, rest := path(entry, "/bin"); first != "planted" {
			t.Errorf("%s: %q, PATH %s", name, first, rest)
		}
	}
}

// The real shared temporary folder, without the replacement of the test above.
func TestRunLeavesOutTmp(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "beech-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	planted(t, dir)
	got := trustedPath([]string{"PATH=" + dir + ":/bin"}, testrepo.Dir(t), "")
	bin, err := filepath.EvalSymlinks("/bin")
	if err != nil {
		t.Fatal(err)
	}
	if got[0] != "PATH="+bin {
		t.Errorf("%q", got[0])
	}
}

// A program that Beech starts on its own always finds the system folders, also with a client that has none.
func TestUnattendedPath(t *testing.T) {
	project := testrepo.Dir(t)
	got := filepath.SplitList(UnattendedPath([]string{"PATH=" + project}, project, ""))
	if !slices.Equal(got, systemDirs) {
		t.Errorf("%q", got)
	}
}
