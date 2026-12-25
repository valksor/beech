package claudedir_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/claudedir"
)

// awkward is a folder name that each way of quoting has to keep as it is.
const awkward = `a b $HOME 'c' "d" ` + "`e` \\f"

// fixedWorld is a package copy and a home folder with awkward paths. The home has no plugins of its own, so only a
// changed command finds a file.
func fixedWorld(t *testing.T) (claudedir.Fixed, string, string, string) {
	t.Helper()
	base := filepath.Join(t.TempDir(), awkward)
	root, market, home := filepath.Join(base, "copy"), filepath.Join(base, "market"), filepath.Join(base, "home")
	for file, text := range map[string]string{
		filepath.Join(root, "note"): "planted", filepath.Join(root, "with space"): "spaced",
		filepath.Join(market, "note"): "listed", filepath.Join(home, "empty"): "",
	} {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	listed := []catalog.Listed{{Name: "seeds", Marketplace: "garden", Version: "2.0.0", Root: root, Market: market}}
	return claudedir.FixedPaths(listed), home, root, market
}

// shells are those that the changed commands must work in.
func shells(t *testing.T) []string {
	t.Helper()
	result := []string{"/bin/sh"}
	if _, err := os.Stat("/bin/dash"); err == nil {
		result = append(result, "/bin/dash")
	}
	return result
}

func output(t *testing.T, shell, home, command string) string {
	t.Helper()
	run := exec.Command(shell, "-c", command)
	run.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	run.Dir = home
	out, err := run.Output()
	if err != nil {
		return "failed: " + string(out)
	}
	return string(out)
}

func TestShellPaths(t *testing.T) {
	fixed, home, _, _ := fixedWorld(t)
	const (
		cached = "/.claude/plugins/cache/garden/seeds/1.0.0"
		listed = "/.claude/plugins/marketplaces/garden"
	)
	for command, want := range map[string]string{
		"cat $HOME" + cached + "/note":                                   "planted",
		"cat ${HOME}" + cached + "/note":                                 "planted",
		"cat ~" + cached + "/note":                                       "planted",
		`cat "$HOME` + cached + `/note"`:                                 "planted",
		`cat "${HOME}` + cached + `/note"`:                               "planted",
		`cat "$HOME"` + cached + "/note":                                 "planted",
		`cat "${HOME}"` + cached + "/note":                               "planted",
		`cat "$HOME` + cached + `/with space"`:                           "spaced",
		"cat $HOME" + cached + "/with\\ space":                           "spaced",
		"cat ~" + listed + "/note":                                       "listed",
		"d=~" + listed + `; cat "$d/note"`:                               "listed",
		"d=$HOME" + cached + `; cat "$d/note"`:                           "planted",
		`printf %s "$(cat "$HOME` + listed + `/note")"`:                  "listed",
		`printf %s "$(cat ~` + listed + `/note)"`:                        "listed",
		"(cat ~" + listed + "/note)":                                     "listed",
		"true&&cat ~" + listed + "/note;true":                            "listed",
		"# it's here\ncat ~" + listed + "/note":                          "listed",
		"printf %s 'a \" b'; cat ~" + listed + "/note":                   `a " blisted`,
		"cat ~" + listed + "/note <<-END\nEND":                           "listed",
		"printf '%s,' x ~" + listed + "/note >/dev/null; printf %s done": "done",
	} {
		changed := fixed.Shell(command)
		for _, shell := range shells(t) {
			if got := output(t, shell, home, changed); got != want {
				t.Errorf("%s: %q became %q, which prints %q and not %q", shell, command, changed, got, want)
			}
		}
	}
}

func TestShellPathsThatStay(t *testing.T) {
	fixed, _, _, _ := fixedWorld(t)
	const (
		cached = "/.claude/plugins/cache/garden/seeds/1.0.0"
		listed = "/.claude/plugins/marketplaces/garden"
	)
	for _, command := range []string{
		"echo '$HOME" + listed + "'",
		"echo '~" + listed + "'",
		`echo "~` + listed + `"`,
		`echo \$HOME` + listed,
		"echo $$HOME" + listed,
		"echo a~" + listed,
		"echo $HOMES" + listed,
		"echo $OTHER" + listed,
		"ls $HOME/.claude/plugins/cache/garden/seeds/*/note",
		"ls $HOME" + cached + "/*",
		`ls "$HOME` + cached + `/*"`,
		"cat $HOME" + cached + "/$name",
		`cat "$HOME` + cached + `/$(echo note)"`,
		`cat "$HOME` + cached + `"/"$name"`,
		"cat $HOME" + cached + "/`echo note`",
		"cat $HOME/.claude/plugins/cache/garden/seeds/1.?/note",
		"cat $HOME/.claude/plugins/cache/garden/seeds/$v/note",
		"cat $HOME/.claude/plugins/cache/garden/tools/1.0.0/note",
		"cat $HOME/.claude/plugins/marketplaces/orchard/note",
		"cat $HOME/.claude/plugins/installed_plugins.json",
		"cat $HOME/.claude/settings.json",
		"# cat $HOME" + listed,
		"cat <<END\n$HOME" + listed + "\nEND",
		"echo `cat ~" + listed + "/note`",
		"echo $(case x in x) echo ~" + listed + ";; esac)",
		"echo ${d:-'}'} '~" + listed + "'",
		"echo 'open ~" + listed,
	} {
		if changed := fixed.Shell(command); changed != command {
			t.Errorf("%q became %q", command, changed)
		}
	}
}

func TestExecFormPaths(t *testing.T) {
	fixed, _, root, market := fixedWorld(t)
	const cached = "/.claude/plugins/cache/garden/seeds/1.0.0"
	for word, want := range map[string]string{
		"~" + cached + "/bin/plant":                      root + "/bin/plant",
		"$HOME" + cached:                                 root,
		"${HOME}/.claude/plugins/marketplaces/garden/x":  market + "/x",
		"--dir=$HOME" + cached + "/x":                    "--dir=" + root + "/x",
		"see ~" + cached:                                 "see ~" + cached,
		"a=b c=~" + cached:                               "a=b c=~" + cached,
		"~/.claude/plugins/cache/garden/tools/1.0.0/bin": "~/.claude/plugins/cache/garden/tools/1.0.0/bin",
	} {
		if got := fixed.Arg(word); got != want {
			t.Errorf("%q became %q and not %q", word, got, want)
		}
	}
}
