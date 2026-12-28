package catalog

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/testrepo"
)

func TestFill(t *testing.T) {
	variables := map[string]string{
		"CLAUDE_PLUGIN_ROOT": "/root", "CLAUDE_PLUGIN_DATA": "/data",
		"CLAUDE_PROJECT_DIR": "/project", "CLAUDE_SKILL_DIR": "/root/skills/s",
	}
	names := []string{"bed", "season", "bed-row"}
	for _, test := range []struct{ body, arguments, want string }{
		{"all: $ARGUMENTS", "a  'b c'", "all: a  'b c'"},
		{"$ARGUMENTS[0]|$ARGUMENTS[1]", `"a b" c`, "a b|c"},
		{"$0|$1|$2", `'a "x"' b`, `a "x"|b|$2`},
		{"$0$1", `pre"mid dle"post ""`, "premid dlepost"},
		{"$0|$1", "don't water", "don't|water"},
		{"$0|$1", "", "$0|$1"},
		{"$ARGUMENTS and $ARGUMENTS[3]", "a", "a and $ARGUMENTS[3]"},
		{"$ARGUMENTS", "   ", "$ARGUMENTS"},
		{"$bed in $season, $bed-row", "north", "north in , "},
		{"$bed in $season", "", "$bed in $season"},
		{`\$1.00 \$ARGUMENTS \$bed $0`, "a", "$1.00 $ARGUMENTS $bed a"},
		{`\\$0 \${CLAUDE_PLUGIN_ROOT}`, "a", `\\a \/root`},
		{`$0\$1`, "a b", "a$1"},
		{"$bed-row|$bedding|$other", "a b c", "c|$bedding|$other"},
		{"$bedding $other", "a", "$bedding $other\n\nARGUMENTS: a\n"},
		{"No placeholder.\n", "a b", "No placeholder.\n\nARGUMENTS: a b\n"},
		{"No placeholder.", "", "No placeholder."},
		{"$0 then $1", `'$1' '$ARGUMENTS ${CLAUDE_PLUGIN_ROOT}'`, "$1 then $ARGUMENTS ${CLAUDE_PLUGIN_ROOT}"},
		{"Text", "$0 ${CLAUDE_PLUGIN_ROOT}", "Text\n\nARGUMENTS: $0 ${CLAUDE_PLUGIN_ROOT}\n"},
		{"${CLAUDE_PLUGIN_ROOT} ${CLAUDE_PLUGIN_DATA} ${CLAUDE_PROJECT_DIR} ${CLAUDE_SKILL_DIR}", "", "/root /data /project /root/skills/s"},
		{"$CLAUDE_PLUGIN_ROOT ${OTHER} ${CLAUDE_PLUGIN_ROOT", "", "$CLAUDE_PLUGIN_ROOT ${OTHER} ${CLAUDE_PLUGIN_ROOT"},
		{"${CLAUDE_SKILL_DIR}", "a", "/root/skills/s\n\nARGUMENTS: a\n"},
		{"$99999999999999999999", "a", "$99999999999999999999"},
	} {
		if got := fill(test.body, test.arguments, names, variables); got != test.want {
			t.Errorf("fill(%q, %q) = %q, want %q", test.body, test.arguments, got, test.want)
		}
	}
}

// A skill at the root of a package lists each file of the package.
func TestText(t *testing.T) {
	beech := testrepo.Isolate(t)
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"m","plugins":[{"name":"a","source":"./a"}]}`,
		"a/SKILL.md": "---\ndescription: root\n---\n\nRoot ${CLAUDE_PLUGIN_ROOT} ${CLAUDE_PLUGIN_DATA} " +
			"${CLAUDE_PROJECT_DIR} ${CLAUDE_SKILL_DIR}\n",
		"a/commands/secret.md": "Secret.\n",
		"a/commands/own.md":    "---\ndisable-model-invocation: true\n---\nMine.\n",
		"a/notes.md":           "Notes.\n",
		"a/large.txt":          strings.Repeat("x", maxFileBytes+1),
		"a/exact.txt":          strings.Repeat("x", maxFileBytes),
		"a/picture.bin":        "\xff\xfe",
		"a/hidden.txt":         "text \x00 hidden from a diff",
	})
	if err := os.Symlink("commands/secret.md", filepath.Join(repo, "a", "shortcut.md")); err != nil {
		t.Fatal(err)
	}
	testrepo.Commit(t, repo)
	install(t, repo)
	dir := testrepo.Dir(t)
	rules := []config.Rule{{Name: "r", Global: true, Packages: []string{"a@m"}}}
	configure(t, beech, rules, map[string]config.Role{"skill": {Items: []string{"a@m/skill/a"}}})

	view := resolve(dir, "skill")
	item, err := view.Find("a:a", "")
	if err != nil {
		t.Fatal(err)
	}
	text, err := view.Text(item, "")
	if err != nil {
		t.Fatal(err)
	}
	root := item.Root
	want := "Folder of this skill: " + root + "\n" +
		"Use the Beech tools search and load to reach other skills, commands and agents.\n\n" +
		"Root " + root + " " + filepath.Join(beech, "data", "m", "a") + " " + dir + " " + root + "\n"
	if text != want {
		t.Errorf("got:\n%q\nwant:\n%q", text, want)
	}
	if got, err := view.File(item, "notes.md"); err != nil || got != "Notes.\n" {
		t.Errorf("notes: %q %v", got, err)
	}
	if got, err := view.File(item, "exact.txt"); err != nil || len(got) != maxFileBytes {
		t.Errorf("exact: %d %v", len(got), err)
	}
	for name, want := range map[string]string{
		"large.txt": "larger than 1 MB", "picture.bin": "not UTF-8", "hidden.txt": "not UTF-8", "absent": "has no file",
		"../a/notes.md": "has no file", "/etc/hosts": "has no file",
		// The role hides these commands, also through a link.
		"commands/secret.md": "has no file", "commands/own.md": "has no file", "shortcut.md": "has no file",
	} {
		_, err := view.File(item, name)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
		if strings.Contains(want, "MB") || strings.Contains(want, "UTF") {
			if !strings.Contains(err.Error(), filepath.Join(root, name)) {
				t.Errorf("%s: the path is missing: %v", name, err)
			}
		}
	}

	view = resolve(dir, scope.DefaultRole)
	for _, name := range []string{"commands/secret.md", "shortcut.md"} {
		if got, err := view.File(item, name); err != nil || got != "Secret.\n" {
			t.Errorf("%s with all items: %q %v", name, got, err)
		}
	}
	if _, err := view.File(item, "commands/own.md"); err == nil {
		t.Error("the file of a person-only command must stay hidden")
	}
	if !slices.Contains(item.Info.SupportingFiles, "commands/own.md") {
		t.Errorf("the test needs that the parser lists it: %v", item.Info.SupportingFiles)
	}
}

// What only the client can do or knows is said above the text.
func TestTextForTheClient(t *testing.T) {
	beech := testrepo.Isolate(t)
	install(t, testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"m","plugins":[{"name":"a","source":"./a"}]}`,
		"a/agents/x.md":                   "---\ndescription: d\nskills: [one, two]\nmaxTurns: 5\neffort: high\n---\nBody.\n",
		"a/skills/s/SKILL.md": "---\ndescription: d\nallowed-tools: Bash(${CLAUDE_SKILL_DIR}/run.sh *), Read\n---\n" +
			"In ${CLAUDE_SESSION_ID} with ${CLAUDE_EFFORT}.\n",
	}))
	dir := testrepo.Dir(t)
	configure(t, beech, []config.Rule{{Name: "r", Global: true, Packages: []string{"a@m"}}}, nil)
	view := resolve(dir, scope.DefaultRole)
	has := func(text string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%q is not in %q", want, text)
			}
		}
	}
	has(textOf(t, view, "a:x", ""), "Load these skills first, with the Beech tool load: one, two\n",
		"Settings of this agent, which Beech cannot apply. Follow them if your client can: effort: high, maxTurns: 5\n")

	item, err := view.Find("a:s", "")
	if err != nil {
		t.Fatal(err)
	}
	tool := "Bash(" + filepath.Join(item.Root, "skills", "s") + "/run.sh *)"
	if !slices.Equal(item.Info.AllowedTools, []string{tool, "Read"}) {
		t.Errorf("%q", item.Info.AllowedTools)
	}
	has(textOf(t, view, "a:s", ""), "In ${CLAUDE_SESSION_ID} with",
		"does not know the value of ${CLAUDE_SESSION_ID}", "does not know the value of ${CLAUDE_EFFORT}")
	view.ClientSession = "s-1"
	text := textOf(t, view, "a:s", "")
	has(text, "In s-1 with ${CLAUDE_EFFORT}.", "does not know the value of ${CLAUDE_EFFORT}")
	if strings.Contains(text, "CLAUDE_SESSION_ID") {
		t.Errorf("%q", text)
	}
}
