package scope

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func write(t *testing.T, path, text string) {
	t.Helper()
	testrepo.Write(t, filepath.Dir(path), map[string]string{filepath.Base(path): text})
}

// repo returns a repository and a worktree of it outside its tree.
func repo(t *testing.T) (main, tree string) {
	t.Helper()
	base := tempDir(t)
	main, tree = filepath.Join(base, "main"), filepath.Join(base, "elsewhere", "tree")
	write(t, filepath.Join(main, "sub", "file"), "x")
	testrepo.Git(t, main, "", "init", "-q")
	testrepo.Git(t, main, "", "add", ".")
	testrepo.Git(t, main, "", "commit", "-qm", "x")
	testrepo.Git(t, main, "", "worktree", "add", "-q", tree)
	return main, tree
}

func locate(t *testing.T, dir string) Location {
	t.Helper()
	loc, err := Locate(dir)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestLocateWorktree(t *testing.T) {
	t.Parallel()
	for name, relative := range map[string]bool{"absolute": false, "relative": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			main, tree := repo(t)
			if relative {
				// What "git worktree add --relative-paths" writes, which Git has only since 2.48.
				write(t, filepath.Join(tree, ".git"), "gitdir: ../../main/.git/worktrees/tree\n")
				write(t, filepath.Join(main, ".git", "worktrees", "tree", "gitdir"), "../../../../elsewhere/tree/.git\n")
			}
			want := Location{Dir: filepath.Join(tree, "sub"), MainDir: filepath.Join(main, "sub")}
			if got := locate(t, filepath.Join(tree, "sub")); got != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
			if got := locate(t, main); got != (Location{Dir: main}) {
				t.Errorf("main checkout: got %+v", got)
			}
		})
	}
}

func TestLocateRefusesOneSidedLinks(t *testing.T) {
	t.Parallel()
	tests := map[string]func(t *testing.T, main, tree string) string{
		"directory that names another worktree's entry": func(t *testing.T, main, tree string) string {
			fake := filepath.Join(filepath.Dir(main), "fake")
			write(t, filepath.Join(fake, ".git"), "gitdir: "+filepath.Join(main, ".git", "worktrees", "tree")+"\n")
			return fake
		},
		"entry that names an unwilling directory": func(t *testing.T, main, tree string) string {
			other := filepath.Join(filepath.Dir(main), "other")
			write(t, filepath.Join(other, "file"), "x")
			testrepo.Git(t, other, "", "init", "-q")
			write(t, filepath.Join(main, ".git", "worktrees", "tree", "gitdir"), filepath.Join(other, ".git")+"\n")
			return other
		},
		"hard link to another worktree's file": func(t *testing.T, main, tree string) string {
			fake := filepath.Join(filepath.Dir(main), "linked")
			if err := os.Mkdir(fake, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(filepath.Join(tree, ".git"), filepath.Join(fake, ".git")); err != nil {
				t.Fatal(err)
			}
			return fake
		},
		"removed entry": func(t *testing.T, main, tree string) string {
			if err := os.RemoveAll(filepath.Join(main, ".git", "worktrees")); err != nil {
				t.Fatal(err)
			}
			return tree
		},
		"changed entry": func(t *testing.T, main, tree string) string {
			write(t, filepath.Join(main, ".git", "worktrees", "tree", "gitdir"), filepath.Join(main, ".git")+"\n")
			return tree
		},
		"core.worktree": func(t *testing.T, main, tree string) string {
			own := filepath.Join(filepath.Dir(main), "own")
			write(t, filepath.Join(own, "file"), "x")
			testrepo.Git(t, own, "", "init", "-q")
			testrepo.Git(t, own, "", "config", "core.worktree", main)
			return own
		},
		"submodule style link": func(t *testing.T, main, tree string) string {
			sub := filepath.Join(main, "module")
			write(t, filepath.Join(main, ".git", "modules", "module", "gitdir"), filepath.Join(sub, ".git"))
			write(t, filepath.Join(sub, ".git"), "gitdir: ../.git/modules/module\n")
			return sub
		},
	}
	for name, setup := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			main, tree := repo(t)
			// The real worktree is accepted first, so a later change in the same process must take effect.
			if got := locate(t, tree); got.MainDir != main {
				t.Fatalf("before the change: got %+v, want the main checkout %s", got, main)
			}
			dir := setup(t, main, tree)
			if got := locate(t, dir); got != (Location{Dir: dir}) {
				t.Errorf("got %+v, want only %s", got, dir)
			}
		})
	}
}

func TestLocateIgnoresLetterCaseWhereTheDiskDoes(t *testing.T) {
	t.Parallel()
	main, tree := repo(t)
	other := filepath.Join(filepath.Dir(tree), "TREE")
	if !SameDir(tree, other) {
		t.Skip("this disk separates letter case")
	}
	if got := locate(t, other); got.MainDir != main {
		t.Errorf("got %+v, want the main checkout %s", got, main)
	}
}

func TestLocateIgnoresGitEnvironment(t *testing.T) {
	main, _ := repo(t)
	plain := tempDir(t)
	t.Setenv("GIT_DIR", filepath.Join(main, ".git"))
	t.Setenv("GIT_WORK_TREE", main)
	if got := locate(t, plain); got != (Location{Dir: plain}) {
		t.Errorf("got %+v", got)
	}
}

func TestLocateResolvesSymlinks(t *testing.T) {
	t.Parallel()
	dir := tempDir(t)
	link := filepath.Join(tempDir(t), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if got := locate(t, link); got.Dir != dir {
		t.Errorf("got %s, want %s", got.Dir, dir)
	}
	if _, err := Locate(filepath.Join(dir, "missing")); err == nil {
		t.Error("a missing directory gave no error")
	}
}

func TestRole(t *testing.T) {
	t.Parallel()
	s := func(v string) *string { return &v }
	tests := []struct {
		name      string
		flag, env *string
		want      string
	}{
		{"none", nil, nil, DefaultRole},
		{"flag only", s("full"), nil, "full"},
		{"environment only", nil, s("limited"), "limited"},
		{"equal", s("full"), s("full"), "full"},
		{"different", s("full"), s("limited"), ""},
		{"empty flag", s(""), nil, ""},
		{"empty environment", nil, s(""), ""},
		{"empty environment with a flag", s("full"), s(""), ""},
		{"path", s("../full"), nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := Role(tt.flag, tt.env)
			if got != tt.want || (err != nil) != (tt.want == "") {
				t.Errorf("got %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}
