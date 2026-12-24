package sandbox

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/testrepo"
)

func itoa(n int) string { return strconv.Itoa(n) }

func link(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

func TestEachGrantOpensItsPart(t *testing.T) {
	w := newWorld(t)
	testrepo.Write(t, w.home, map[string]string{"bin/trowel": "#!/bin/sh\necho dug\n"})
	if err := os.Chmod(filepath.Join(w.home, "bin", "trowel"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.env = append(w.env, "ADDRESS="+listen(t, "tcp", "127.0.0.1:0"), "SOCKET="+socket(t), "USERHOME="+w.home)
	attempts := map[string]string{
		"git":       gets(`cat "$PROJECT/.git/config"`),
		"git write": gets(`touch "$PROJECT/.git/hook"`),
		"read":      gets(`cat "$USERHOME/notes/plan"`),
		"read over": gets(`touch "$USERHOME/notes/new"`),
		"write":     gets(`cat "$USERHOME/shed/list" && touch "$USERHOME/shed/new"`),
		"program":   gets(`"$USERHOME/bin/trowel"`),
		"network":   `curl -sS -m 5 "http://$ADDRESS"`,
		"socket":    `curl -sS -m 5 --unix-socket "$SOCKET" http://x/`,
		"key":       gets(`cat "$KEY"`),
	}
	for name, grant := range map[string]struct {
		grant    config.Grant
		programs []string
		open     []string
	}{
		"nothing":                  {},
		"git":                      {grant: config.Grant{Git: true}, open: []string{"git"}},
		"read":                     {grant: config.Grant{Read: []string{"~/notes"}}, open: []string{"read"}},
		"write":                    {grant: config.Grant{Write: []string{"~/shed"}}, open: []string{"write"}},
		"program":                  {programs: []string{filepath.Join(w.home, "bin", "trowel")}, open: []string{"program"}},
		"network":                  {grant: config.Grant{Network: config.Network{All: true}}, open: []string{"network"}},
		"decide":                   {grant: config.Grant{Decide: true}},
		"a path that is not there": {grant: config.Grant{Read: []string{"~/nothing"}, Write: []string{"./nothing"}}},
	} {
		w.limits.Grant, w.limits.Programs = grant.grant, grant.programs
		for part, script := range attempts {
			w.opens(name+": "+part, script, slices.Contains(grant.open, part))
		}
		if err := os.RemoveAll(filepath.Join(w.home, "shed", "new")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRefusedPaths(t *testing.T) {
	w := newWorld(t)
	testrepo.Write(t, w.limits.Home, map[string]string{"x": ""})
	command := Command{Path: "/bin/sh", Args: []string{"sh", "-c", "true"}, Env: w.env}
	link(t, w.home, filepath.Join(w.home, "notes", "home"))
	for name, path := range map[string]string{
		"the root":               "/",
		"the home folder":        w.home,
		"the home folder, short": "~/",
		"above the home folder":  filepath.Dir(w.home),
		"a link to it":           "~/notes/home",
		"the Beech home":         w.limits.Home,
		"in the Beech home":      w.limits.Home + "/store",
		"the config of Beech":    "~/beech/credentials.json",
	} {
		for _, grant := range []config.Grant{{Read: []string{path}}, {Write: []string{path}}} {
			w.limits.Grant = grant
			if _, err := Wrap(command, w.limits); err == nil || !strings.Contains(err.Error(), "cannot open it") {
				t.Errorf("%s: %v", name, err)
			}
		}
		if err := CheckPath(path, w.limits.Home); err == nil {
			t.Errorf("%s: can be granted", name)
		}
	}
	for _, path := range []string{"~/notes", "~/nothing", "./anything", "/usr/share"} {
		if err := CheckPath(path, w.limits.Home); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func TestLinks(t *testing.T) {
	w := newWorld(t)
	project := w.limits.Project
	testrepo.Write(t, project, map[string]string{"docs/a": "a"})
	link(t, filepath.Join(w.home, ".ssh"), filepath.Join(w.home, "shed", "out"))
	w.env = append(w.env, "SHED="+filepath.Join(w.home, "shed"))

	// A link below a granted folder that points out of it does not open its target.
	w.limits.Grant = config.Grant{Read: []string{"~/shed"}}
	w.opens("the folder", gets(`cat "$SHED/list"`), true)
	w.opens("its link", gets(`cat "$SHED/out/key"`), false)

	link(t, filepath.Join(w.home, ".ssh"), filepath.Join(project, "away"))
	link(t, "docs", filepath.Join(project, "near"))
	link(t, "shed", filepath.Join(w.home, "dotfiles"))
	link(t, filepath.Join(w.home, ".ssh"), filepath.Join(w.limits.Data, "planted"))
	command := Command{Path: "/bin/sh", Args: []string{"sh", "-c", "true"}, Env: w.env}
	for path, want := range map[string]string{
		"./away":                   "leads out of the project",
		project + "/away":          "leads out of the project",
		"./docs/../away":           "leads out of the project",
		w.limits.Data + "/planted": "the package can change",
		"./near":                   "",
		"~/dotfiles":               "",
		"./docs/../../" + filepath.Base(testrepo.Dir(t)): "leads out of the project",
	} {
		w.limits.Grant = config.Grant{Read: []string{path}}
		started, err := Wrap(command, w.limits)
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", path, err)
		}
		if err := started.Close(); err != nil {
			t.Fatal(err)
		}
	}
	// A link that the package made in a folder that it writes does not choose what opens at its next start.
	w.limits.Grant = config.Grant{Write: []string{"~/shed"}, Read: []string{"~/shed/out"}}
	if _, err := Wrap(command, w.limits); err == nil || !strings.Contains(err.Error(), "the package can change") {
		t.Errorf("%v", err)
	}
}

func TestProjectThatHoldsHome(t *testing.T) {
	w := newWorld(t)
	testrepo.Write(t, w.home, map[string]string{"work/beds.txt": "beds", ".git/config": "[dotfiles]"})
	w.env = append(w.env, "USERHOME="+w.home)
	for name, project := range map[string]string{"the home folder": w.home, "a folder above it": filepath.Dir(w.home)} {
		w.limits.Project, w.limits.Grant = project, config.Grant{}
		w.opens(name, gets(`cat "$USERHOME/work/beds.txt"`), false)
		w.opens(name+", the key", gets(`cat "$KEY"`), false)
		// A "read" grant opens its own folder, and "git" nothing of a repository that holds the home folder.
		w.limits.Grant = config.Grant{Read: []string{"~/work"}, Git: true}
		w.opens(name+", granted", gets(`cat "$USERHOME/work/beds.txt"`), true)
		w.opens(name+", the rest", gets(`cat "$KEY"`), false)
		w.opens(name+", its Git data", gets(`cat "$USERHOME/.git/config"`), false)
	}
}

func TestGitOfAWorktree(t *testing.T) {
	w := newWorld(t)
	main := testrepo.New(t, map[string]string{"beds.txt": "beds"})
	tree := filepath.Join(testrepo.Dir(t), "tree")
	testrepo.Git(t, main, "", "worktree", "add", "--quiet", "--detach", tree)
	w.limits.Project = tree
	w.env = append(w.env, "MAIN="+main)
	for _, git := range []bool{false, true} {
		w.limits.Grant.Git = git
		w.opens("the main Git data", gets(`cat "$MAIN/.git/HEAD"`), git)
		w.opens("the pointer", gets(`cat "$PROJECT/.git" 2>/dev/null || cat ./.git`), git)
		w.opens("the main files", gets(`cat "$MAIN/beds.txt"`), false)
	}
}

// With a folder to write, Git data must not change, also not after the package moved it to where it may write.
func TestGitDataCannotChange(t *testing.T) {
	w := newWorld(t)
	work := testrepo.Dir(t)
	testrepo.Write(t, work, map[string]string{"repo/.git/config": "[core]", "repo/beds.txt": "beds"})
	w.env = append(w.env, "WORK="+work)
	w.limits.Grant = config.Grant{Write: []string{work}, Git: true}
	kept := filepath.Join(work, "repo", ".git", "config")
	for _, script := range []string{
		`echo x >>"$WORK/repo/.git/config"`,
		`mv "$WORK/repo" "$DATA/moved" && echo x >>"$DATA/moved/.git/config"; mv "$DATA/moved" "$WORK/repo"`,
		`ln "$WORK/repo/.git/config" "$DATA/hard" && echo x >>"$DATA/hard"`,
		`mv "$WORK/repo/.git" "$WORK/repo/plain" && echo x >>"$WORK/repo/plain/config"`,
		`mkdir -p "$DATA/new/.git/hooks"`,
	} {
		w.inside(script)
		if got := testrepo.Read(t, kept); got != "[core]" {
			t.Fatalf("%s: %q", script, got)
		}
	}
	w.opens("a file of the granted folder", gets(`touch "$WORK/repo/new"`), true)
	// Without a folder to write, the package can have Git data of its own.
	w.limits.Grant = config.Grant{}
	w.opens("Git data in its data folder", gets(`mkdir -p "$DATA/clone/.git" && touch "$DATA/clone/.git/config"`), true)
}

func TestPrivateFoldersStayOwn(t *testing.T) {
	w := newWorld(t)
	command := Command{Path: "/bin/sh", Args: []string{"sh", "-c", "true"}, Env: w.env}
	home := filepath.Join(w.limits.State, "home")
	w.env = append(w.env, "USERHOME="+w.home)
	// The package cannot put a link in the place of a folder that its next start opens.
	for _, folder := range []string{`"$DATA"`, `"$HOME"`} {
		w.inside(`cd /; rm -rf ` + folder + `; mv ` + folder + ` "$TMPDIR/away"; ln -sfn "$USERHOME" ` + folder)
	}
	for _, folder := range []string{w.limits.Data, home} {
		if info, err := os.Lstat(folder); err != nil || !info.IsDir() {
			t.Errorf("%s: %v %v", folder, info, err)
		}
	}
	// A link that is there already is refused and not followed.
	for name, folder := range map[string]string{
		"the data folder":   w.limits.Data,
		"the home":          home,
		"its Claude folder": filepath.Join(home, ".claude"),
	} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(folder), 0o700), os.RemoveAll(folder)); err != nil {
			t.Fatal(err)
		}
		link(t, filepath.Join(w.home, ".ssh"), folder)
		if _, err := Wrap(command, w.limits); err == nil || !strings.Contains(err.Error(), "is not a folder") {
			t.Errorf("%s: %v", name, err)
		}
		if err := os.Remove(folder); err != nil {
			t.Fatal(err)
		}
	}
	if found, err := os.ReadDir(filepath.Join(w.home, ".ssh")); err != nil || len(found) != 1 {
		t.Errorf("written through a link: %v %v", found, err)
	}
}

func TestTemporaryFolders(t *testing.T) {
	w := newWorld(t)
	command := Command{Path: "/bin/sh", Args: []string{"sh", "-c", "true"}, Env: w.env}
	wrap := func() *Started {
		t.Helper()
		started, err := Wrap(command, w.limits)
		if err != nil {
			t.Fatal(err)
		}
		return started
	}
	there := func(started *Started) bool {
		_, err := os.Stat(started.temporary.path)
		return err == nil
	}
	running := wrap()
	ended := wrap()
	// What a replaced process leaves: a folder whose lock is gone.
	if err := ended.temporary.lock.Close(); err != nil {
		t.Fatal(err)
	}
	next := wrap()
	if !there(running) || !there(next) || there(ended) {
		t.Errorf("running %v, next %v, ended %v", there(running), there(next), there(ended))
	}
	for _, started := range []*Started{running, next} {
		if err := started.Close(); err != nil || there(started) {
			t.Errorf("%v: still there %v", err, there(started))
		}
	}
}
