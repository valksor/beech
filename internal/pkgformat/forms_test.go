package pkgformat

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

func only(t *testing.T, files map[string]string) Package {
	t.Helper()
	market, err := parseFiles(t, files)
	if err != nil || len(market.Packages) != 1 || market.Packages[0].Unavailable != "" {
		t.Fatalf("%v %+v", err, market.Packages)
	}
	return market.Packages[0]
}

func itemsByName(pkg Package) map[string]Item {
	result := map[string]Item{}
	for _, item := range pkg.Items {
		result[item.Name] = item
	}
	return result
}

const inPackage = `{"name":"m","plugins":[{"name":"a","source":"./a"}]}`

func TestCommandForms(t *testing.T) {
	const command = "---\ndescription: Plan a bed\nargument-hint: <bed>\nmodel: small\nallowed-tools: Read Grep\n" +
		"---\nPlan $ARGUMENTS with !`ls`.\n"
	const bare = "Plan $ARGUMENTS with !`ls`.\n"
	declared := `"description":"Plan a bed","argumentHint":"<bed>","model":"small","allowedTools":["Read","Grep"]`
	read := func(manifest string) map[string]Item {
		t.Helper()
		return itemsByName(only(t, map[string]string{
			marketplaceFile: inPackage, "a/" + manifestFile: manifest, "a/texts/plan.md": command, "a/texts/bare.md": bare,
		}))
	}
	want := read(`{"name":"a","commands":"./texts/plan.md"}`)["plan"]
	if want.Description != "Plan a bed" || want.ArgumentHint != "<bed>" || want.Model != "small" ||
		!slices.Equal(want.AllowedTools, []string{"Read", "Grep"}) || !want.InlineShell {
		t.Fatalf("%+v", want)
	}
	// same compares what a person and an agent get, without the place of the text.
	same := func(label string, got Item) {
		t.Helper()
		got.File, got.Content, got.Name = want.File, want.Content, want.Name
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n%+v\n%+v", label, got, want)
		}
	}
	same("list", read(`{"name":"a","commands":["./texts/plan.md"]}`)["plan"])
	quoted := strings.ReplaceAll(command, "\n", `\n`)
	mapped := read(`{"name":"a","commands":{
		"file": {"source":"./texts/plan.md"},
		"inline": {"content":"` + quoted + `"},
		"keys": {"source":"./texts/bare.md",` + declared + `},
		"text": {"content":"Plan $ARGUMENTS with !` + "`ls`" + `.\n",` + declared + `,"colour":1}}}`)
	same("source", mapped["file"])
	same("content", mapped["inline"])
	same("keys of a file", mapped["keys"])
	if got := mapped["text"]; !slices.Equal(got.Unsupported, []string{"colour"}) || got.Description != "Plan a bed" {
		t.Errorf("%+v", got)
	}
	if got := mapped["inline"]; got.File != manifestFile || got.Content != command {
		t.Errorf("%q %q", got.File, got.Content)
	}
}

func TestBrokenCommandEntries(t *testing.T) {
	pkg := only(t, map[string]string{marketplaceFile: `{"name":"m","plugins":[{"name":"a","source":"./a","commands":{
		"both": {"source":"./c.md","content":"x"},
		"neither": {"description":"x"},
		"empty": {"content":""},
		"outside": {"source":"./../x.md"},
		"other": {"source":"./c.txt"},
		"wrong": {"content":"x","allowedTools":"Read"},
		"list": [],
		"bad name": {"content":"x"}}}]}`, "a/c.md": "text", "a/c.txt": "text", "x.md": "text"})
	items := itemsByName(pkg)
	for name, want := range map[string]string{
		"both": "exactly one of", "neither": "exactly one of", "empty": "exactly one of", "outside": "not a .md file",
		"other": "not a .md file", "wrong": "allowedTools", "list": "not a JSON object", "bad name": "not a valid name",
	} {
		if got := items[name]; !strings.Contains(got.Broken, want) || got.Content != "" {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestTOMLAgents(t *testing.T) {
	pkg := only(t, map[string]string{
		marketplaceFile: inPackage,
		"a/agents/pruner.toml": `name = "pruner"
description = "Prunes"
developer_instructions = """
Cut with !` + "`date`" + `."""
model = "small"
tools = ["Read", "Edit"]
sandbox_mode = "read-only"
[mcp_servers.weather]
command = "weather"
`,
		"a/agents/beds/digger.toml": "name = \"digger\"\ndescription = \"Digs\"\ndeveloper_instructions = \"Dig.\"\n" +
			"[tools]\nRead = true\nBash = false\n",
		"a/agents/short.toml": "name = \"short\"\ndescription = \"Short\"\ninstructions = \"Rake.\"\ntools = [\"Read\"]\n",
		"a/agents/both.toml": "name = \"both\"\ndescription = \"Both\"\ndeveloper_instructions = \"Dig.\"\n" +
			"instructions = \"Rake.\"\n",
		"a/agents/nameless.toml": "description = \"x\"\ndeveloper_instructions = \"x\"\n",
		"a/agents/broken.toml":   "name = \n",
		"a/agents/note.txt":      "not an agent",
	})
	items := itemsByName(pkg)
	want := Item{
		Kind: "agent", Name: "pruner", Description: "Prunes", UserInvocable: true, AllowedTools: []string{"Read", "Edit"},
		Model: "small", File: "agents/pruner.toml", InlineShell: true, Servers: []string{"weather"},
		Unsupported: []string{"sandbox_mode"},
	}
	if got := items["pruner"]; !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
	if got := items["beds:digger"]; got.Broken != "" || !slices.Equal(got.AllowedTools, []string{"Read"}) {
		t.Errorf("%+v", got)
	}
	if got := items["short"]; got.Broken != "" || !slices.Equal(got.AllowedTools, []string{"Read"}) || got.Unsupported != nil {
		t.Errorf("%+v", got)
	}
	if got := items["both"]; got.Broken != "" || !slices.Equal(got.Unsupported, []string{"instructions"}) {
		t.Errorf("%+v", got)
	}
	for name, why := range map[string]string{"nameless": `needs a text "name"`, "broken": "not valid TOML"} {
		if got := items[name]; !strings.Contains(got.Broken, why) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if len(pkg.Items) != 6 {
		t.Errorf("%+v", pkg.Items)
	}
	for text, want := range map[string]string{
		"developer_instructions = \"Cut.\"\n": "Cut.", "instructions = \"Rake.\"\n": "Rake.",
		"instructions = \"Rake.\"\ndeveloper_instructions = \"Cut.\"\n": "Cut.",
	} {
		body, err := Body(items["pruner"], "name = \"a\"\ndescription = \"b\"\n"+text)
		if err != nil || body != want {
			t.Errorf("%q %v", body, err)
		}
	}
}

func looseOf(t *testing.T, files map[string]string) (Package, string) {
	t.Helper()
	testrepo.Isolate(t)
	dir := t.TempDir()
	testrepo.Write(t, dir, files)
	if _, err := Parse(dir, nil); !errors.Is(err, ErrLoose) {
		t.Fatalf("not loose: %v", err)
	}
	market, err := ParseLoose(dir, "garden")
	if err != nil {
		t.Fatal(err)
	}
	if !market.Loose || market.Name != "garden" || len(market.Packages) != 1 || market.Packages[0].Name != "garden" {
		t.Fatalf("%+v", market)
	}
	return market.Packages[0], dir
}

func TestLooseSkills(t *testing.T) {
	const skill = "---\ndescription: one\n---\nText.\n"
	pkg, _ := looseOf(t, map[string]string{
		"pruning/SKILL.md": skill, "skills/water/SKILL.md": skill, ".claude/skills/compost/SKILL.md": skill,
		".agents/skills/harvest/SKILL.md": skill, ".hidden/SKILL.md": skill, "a/b/SKILL.md": skill,
		// Another manifest of this name is not one of a package.
		"plugin.json": `{"name":"tool"}`, "README.md": "x",
	})
	if got := itemNames(pkg); !slices.Equal(got,
		[]string{"skill pruning", "skill water", "skill compost", "skill harvest"}) {
		t.Errorf("%q", got)
	}

	root, _ := looseOf(t, map[string]string{"SKILL.md": skill, "skills/water/SKILL.md": skill, "other/SKILL.md": skill})
	if got := itemNames(root); !slices.Equal(got, []string{"skill garden", "skill water"}) {
		t.Errorf("%q", got)
	}

	// A link to a folder that is read already gives no second skill.
	linked := t.TempDir()
	testrepo.Write(t, linked, map[string]string{"skills/water/SKILL.md": skill, ".claude/x": ""})
	if err := os.Symlink("../skills", filepath.Join(linked, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	market, err := ParseLoose(linked, "garden")
	if err != nil || !slices.Equal(itemNames(market.Packages[0]), []string{"skill water"}) {
		t.Errorf("%v %+v", err, market.Packages)
	}
}

func TestLooseNeedsSkills(t *testing.T) {
	testrepo.Isolate(t)
	dir := t.TempDir()
	testrepo.Write(t, dir, map[string]string{"README.md": "x", "skills/water/notes.md": "x"})
	if _, err := ParseLoose(dir, "garden"); err == nil || !strings.Contains(err.Error(), "no SKILL.md") {
		t.Errorf("%v", err)
	}
	if _, err := ParseLoose(dir, "../x"); err == nil {
		t.Error("an unsafe name")
	}
	// A package manifest makes it a package without a marketplace, which is not loose.
	for _, manifest := range []string{manifestFile, codexManifest} {
		testrepo.Write(t, dir, map[string]string{manifest: `{"name":"a"}`})
		if _, err := Parse(dir, nil); err == nil || errors.Is(err, ErrLoose) {
			t.Errorf("%s: %v", manifest, err)
		}
		if err := os.Remove(filepath.Join(dir, manifest)); err != nil {
			t.Fatal(err)
		}
	}
}
