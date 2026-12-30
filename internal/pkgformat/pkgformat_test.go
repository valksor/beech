package pkgformat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

var example = filepath.Join("..", "..", "testdata", "example")

func digestOf(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(example, file))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func asJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value, json.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestParseExample(t *testing.T) {
	testrepo.Isolate(t)
	got, err := Parse(example, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The text of the YAML error belongs to the YAML library.
	broken := ""
	for i, item := range got.Packages[0].Items {
		if item.Name == "tangled" {
			broken = item.Broken
			got.Packages[0].Items[i].Broken = "?"
		}
	}
	if !strings.Contains(broken, "not valid YAML") {
		t.Errorf("reason for the broken item: %q", broken)
	}

	want := Marketplace{
		Name: "garden", Owner: "Garden Example", Description: "Help with a small vegetable garden",
		Packages: []Package{{
			Name: "tools", Version: "1.2.0", Description: "Care for the beds", Author: "Garden Example",
			License: "MIT", Dir: "plugins/tools",
			Items: []Item{
				{Kind: "skill", Name: "compost", Description: "Use when: the heap is cold or smells.",
					UserInvocable: true, File: "skills/compost/SKILL.md"},
				{Kind: "skill", Name: "pruning", Description: "Use when a plant has dead or crowded branches.",
					UserInvocable: true, File: "skills/pruning/SKILL.md",
					AllowedTools:    []string{"Read", `Bash(sh "${CLAUDE_SKILL_DIR}/scripts/count.sh" *)`},
					SupportingFiles: []string{"skills/pruning/scripts/count.sh", "skills/pruning/seasons.md"},
					Executables:     []string{"skills/pruning/scripts/count.sh"}},
				{Kind: "skill", Name: "tangled", File: "skills/tangled/SKILL.md", Broken: "?"},
				{Kind: "command", Name: "beds:plan", Description: "Plan what grows in a bed", UserInvocable: true,
					ArgumentNames: []string{"bed", "season"}, File: "commands/beds/plan.md"},
				{Kind: "command", Name: "frost", Description: "Turn frost warnings on or off", UserInvocable: true,
					PersonOnly: true, File: "commands/frost.md"},
				{Kind: "command", Name: "water", Description: "Water one bed", ArgumentHint: "<bed> [minutes]",
					UserInvocable: true, File: "commands/water.md"},
			},
			Components: []Component{{Kind: "program", Name: "rows", File: "bin/rows",
				Digest: digestOf(t, "plugins/tools/bin/rows")}},
		}, {
			Name: "seeds", Description: "Sow and harvest", Dir: "plugins/seeds",
			Dependencies: []Dependency{{Name: "tools", Marketplace: "garden"}},
			Items: []Item{
				{Kind: "command", Name: "harvest", Description: "List what is ready to pick", UserInvocable: true,
					File: "commands/harvest.md", InlineShell: true},
				{Kind: "agent", Name: "sower", Description: "Plans a sowing calendar for one bed.",
					UserInvocable: true, AllowedTools: []string{"Read", "Grep"}, Model: "inherit",
					File: "agents/sower.md"},
			},
			Components: []Component{
				{Kind: "unknown-key", Name: "gardenNotes", File: ".claude-plugin/plugin.json",
					Digest:      digestOf(t, "plugins/seeds/.claude-plugin/plugin.json"),
					Declaration: jsontext.Value(`{"zone":6}`)},
				{Kind: "hook", Name: "PreToolUse Bash", File: "hooks/hooks.json",
					Digest: digestOf(t, "plugins/seeds/hooks/hooks.json"),
					Declaration: jsontext.Value(`{"matcher":"Bash","hooks":[{"type":"command",` +
						`"command":"sh \"${CLAUDE_PLUGIN_ROOT}/scripts/check-frost.sh\""}]}`)},
				{Kind: "mcp-server", Name: "almanac", File: ".mcp.json",
					Digest:      digestOf(t, "plugins/seeds/.mcp.json"),
					Declaration: jsontext.Value(`{"command":"python3","args":["${CLAUDE_PLUGIN_ROOT}/scripts/almanac.py"]}`)},
			},
		}},
	}
	if g, w := asJSON(t, got), asJSON(t, want); g != w {
		t.Errorf("parsed:\n%s\nwant:\n%s", g, w)
	}
}

func parseFiles(t *testing.T, files map[string]string) (Marketplace, error) {
	t.Helper()
	testrepo.Isolate(t)
	dir := t.TempDir()
	testrepo.Write(t, dir, files)
	return Parse(dir, nil)
}

func TestNamesAndVersions(t *testing.T) {
	bad := []string{"../x", "a/b", "$(reboot)", "a;b", ".", "..", "", "a b", "x\u001b"}
	good := []string{"a..b", "..a", "1.0.0+build.2", "A_b-c"}
	fields := map[string]func(string) map[string]string{
		"marketplace name": func(v string) map[string]string {
			return map[string]string{marketplaceFile: `{"name":` + v + `,"plugins":[]}`}
		},
		"entry name": func(v string) map[string]string {
			return map[string]string{marketplaceFile: `{"name":"m","plugins":[{"name":` + v + `,"source":"./a"}]}`,
				"a/x": ""}
		},
		"entry version": func(v string) map[string]string {
			return map[string]string{
				marketplaceFile: `{"name":"m","plugins":[{"name":"a","source":"./a","version":` + v + `}]}`, "a/x": ""}
		},
		"manifest version": func(v string) map[string]string {
			return map[string]string{marketplaceFile: `{"name":"m","plugins":[{"name":"a","source":"./a"}]}`,
				"a/.claude-plugin/plugin.json": `{"name":"a","version":` + v + `}`}
		},
		"manifest name": func(v string) map[string]string {
			return map[string]string{marketplaceFile: `{"name":"m","plugins":[{"name":"a","source":"./a"}]}`,
				"a/.claude-plugin/plugin.json": `{"name":` + v + `}`}
		},
	}
	for field, files := range fields {
		for _, value := range bad {
			// An empty version or manifest name is the same as none.
			if value == "" && field != "marketplace name" && field != "entry name" {
				continue
			}
			if _, err := parseFiles(t, files(asJSON(t, value))); err == nil {
				t.Errorf("%s %q must be refused", field, value)
			}
		}
		for _, value := range good {
			if _, err := parseFiles(t, files(asJSON(t, value))); err != nil {
				t.Errorf("%s %q: %v", field, value, err)
			}
		}
	}
	two := `{"name":"m","plugins":[{"name":"a","source":"./a"},{"name":"%s","source":"./a"}]}`
	if _, err := parseFiles(t, map[string]string{marketplaceFile: strings.Replace(two, "%s", "A", 1), "a/x": ""}); err == nil {
		t.Error("two package names that differ only in letter case must be refused")
	}
	if _, err := parseFiles(t, map[string]string{marketplaceFile: strings.Replace(two, "%s", "b", 1), "a/x": ""}); err != nil {
		t.Error(err)
	}
}

func TestSources(t *testing.T) {
	market, err := parseFiles(t, map[string]string{
		marketplaceFile: `{"name":"m","extra":1,"plugins":[
			{"name":"root","source":"./"},
			{"name":"up","source":"./../x"},
			{"name":"bare","source":"a"},
			{"name":"remote","source":{"source":"github","repo":"o/r"}},
			{"name":"loose","source":"./a","strict":false},
			{"name":"missing","source":"./nothing"},
			{"name":"broken","source":"./b"},
			{"name":"a","source":"./a"}]}`,
		"a/x":                          "",
		"b/.claude-plugin/plugin.json": `{"name":"broken",}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	reasons := map[string]string{
		"root": "", "a": "", "loose": "", "up": "leaves the marketplace", "bare": `must start with "./"`,
		"remote": "another repository", "missing": "not a folder", "broken": "plugin.json",
	}
	for _, pkg := range market.Packages {
		want := reasons[pkg.Name]
		if (want == "") != (pkg.Unavailable == "") || !strings.Contains(pkg.Unavailable, want) {
			t.Errorf("%s: unavailable %q, want %q", pkg.Name, pkg.Unavailable, want)
		}
	}
	if len(market.Unsupported) != 1 || market.Unsupported[0].Name != "extra" {
		t.Errorf("unsupported: %+v", market.Unsupported)
	}
}

func itemNames(pkg Package) []string {
	var names []string
	for _, item := range pkg.Items {
		name := item.Kind + " " + item.Name
		if item.Broken != "" {
			name += " broken"
		}
		names = append(names, name)
	}
	return names
}

func componentNames(pkg Package) []string {
	var names []string
	for _, component := range pkg.Components {
		names = append(names, component.Kind+" "+component.Name)
	}
	return names
}

// Claude Code: "skills" adds to the default folder, and "commands" and "agents" replace it.
func TestManifestPaths(t *testing.T) {
	files := map[string]string{
		marketplaceFile:            `{"name":"m","plugins":[{"name":"a","source":"./a"}]}`,
		"a/skills/one/SKILL.md":    "one",
		"a/more/two/SKILL.md":      "two",
		"a/commands/default.md":    "default",
		"a/other/deep/listed.md":   "listed",
		"a/agents/default.md":      "default",
		"a/agents/sub/nested.md":   "nested",
		"a/my/helper.md":           "helper",
		"a/hooks/hooks.json":       `{"hooks":{"Stop":[{"hooks":[]}]}}`,
		"a/extra-hooks.json":       `{"hooks":{"SessionStart":[{"hooks":[]}]}}`,
		"a/.mcp.json":              `{"same":{"command":"first"},"own":{"command":"own"}}`,
		"a/.lsp.json":              `{"go":{"command":"ls"}}`,
		"a/bin/tool":               "#!/bin/sh",
		"a/.claude-plugin/ignored": "",
	}
	market, err := parseFiles(t, files)
	if err != nil {
		t.Fatal(err)
	}
	got := itemNames(market.Packages[0])
	want := []string{"skill one", "command default", "agent default", "agent sub:nested"}
	if !slices.Equal(got, want) {
		t.Errorf("default folders: %v, want %v", got, want)
	}

	files["a/.claude-plugin/plugin.json"] = `{"name":"a","skills":"./more/","commands":["./other/","./../up.md","x.md"],
		"agents":["./my/helper.md","./agents"],"hooks":["./extra-hooks.json",{"PreToolUse":[{"matcher":"Edit"}]}],
		"mcpServers":{"same":{"command":"second"}},"userConfig":{"token":{}},"outputStyles":"./styles/"}`
	market, err = parseFiles(t, files)
	if err != nil {
		t.Fatal(err)
	}
	pkg := market.Packages[0]
	got = itemNames(pkg)
	want = []string{"skill one", "skill two", "command deep:listed", "agent helper"}
	if !slices.Equal(got, want) {
		t.Errorf("declared folders: %v, want %v", got, want)
	}
	got = componentNames(pkg)
	want = []string{
		`bad-path "./../up.md"`, `bad-path "x.md"`, `bad-path agents`, "hook Stop", "hook SessionStart",
		"hook PreToolUse Edit", "mcp-server own", "mcp-server same", "lsp-server go", "user-config token",
		"output-style outputStyles", "program tool",
	}
	if !slices.Equal(got, want) {
		t.Errorf("components: %q, want %q", got, want)
	}
	for _, component := range pkg.Components {
		if component.Name == "same" && !strings.Contains(string(component.Declaration), "second") {
			t.Errorf("a later server declaration must win: %s", component.Declaration)
		}
	}
}

func TestEntryAndRootSkill(t *testing.T) {
	market, err := parseFiles(t, map[string]string{
		marketplaceFile: `{"name":"m","plugins":[
			{"name":"entry","source":"./e","version":"2","dependencies":["x@other"],"mcpServers":{"s":{}},"category":"c"},
			{"name":"both","source":"./b","version":"2","description":"from entry","mcpServers":{"s":{}},"skills":"./more"},
			{"name":"solo","source":"./solo"}]}`,
		"e/x":                          "",
		"b/.claude-plugin/plugin.json": `{"name":"renamed","version":"3","description":"from manifest"}`,
		"b/more/extra/SKILL.md":        "extra",
		"solo/SKILL.md":                "the whole package is one skill",
		"solo/notes.md":                "notes",
	})
	if err != nil {
		t.Fatal(err)
	}
	entry, both, solo := market.Packages[0], market.Packages[1], market.Packages[2]
	if entry.Version != "2" || !slices.Equal(componentNames(entry), []string{"mcp-server s"}) ||
		entry.Dependencies[0] != (Dependency{Name: "x", Marketplace: "other"}) {
		t.Errorf("an entry without plugin.json is the manifest: %+v", entry)
	}
	if both.Version != "3" || both.Description != "from entry" {
		t.Errorf("the manifest version and the entry description win: %+v", both)
	}
	if !slices.Equal(componentNames(both), []string{"other-name renamed", "ignored-key mcpServers"}) ||
		!slices.Equal(itemNames(both), []string{"skill extra"}) {
		t.Errorf("entry keys next to plugin.json: %v %v", componentNames(both), itemNames(both))
	}
	if len(solo.Items) != 1 || solo.Items[0].Name != "solo" ||
		!slices.Equal(solo.Items[0].SupportingFiles, []string{"notes.md"}) {
		t.Errorf("root skill: %+v", solo.Items)
	}
}

func TestFrontMatter(t *testing.T) {
	item := func(head string) Item {
		market, err := parseFiles(t, map[string]string{
			marketplaceFile:   `{"name":"m","plugins":[{"name":"a","source":"./a"}]}`,
			"a/commands/c.md": "---\n" + head + "\n---\nBody.\n",
		})
		if err != nil {
			t.Fatal(err)
		}
		return market.Packages[0].Items[0]
	}
	// An unclear person-only mark must not offer the item to an agent.
	for _, head := range []string{
		"disable-model-invocation: maybe",
		"description: a: b\ndisable-model-invocation: true # now",
		"disable-model-invocation: true\ndisable-model-invocation: false",
		"description: [a\ndisable-model-invocation: true\n  - b",
		"description: {a: b}",
		"description: a\n---\nText \x00 hidden from a diff.\n---",
	} {
		if got := item(head); got.Broken == "" || got.UserInvocable {
			t.Errorf("%q must be broken: %+v", head, got)
		}
	}
	for _, head := range []string{"disable-model-invocation: true", "disable-model-invocation: YES",
		"description: a: b\ndisable-model-invocation: \"on\""} {
		if got := item(head); got.Broken != "" || !got.PersonOnly {
			t.Errorf("%q must be person-only: %+v", head, got)
		}
	}
	got := item("argument-hint: [file]\nuser-invocable: false\neffort: low\nhooks:\n  Stop: []")
	if got.ArgumentHint != "[file]" || got.UserInvocable || got.Description != "Body." ||
		!slices.Equal(got.Unsupported, []string{"hooks"}) || got.Settings["effort"] != "low" {
		t.Errorf("%+v", got)
	}
}

// A fence with trailing spaces must not hide the person-only mark.
func TestFences(t *testing.T) {
	for _, text := range []string{
		"--- \ndisable-model-invocation: true\n---\n",
		"---\ndisable-model-invocation: true\n---\t\nBody",
		"\ufeff---\r\ndisable-model-invocation: true\r\n---",
	} {
		meta, _, err := frontMatter(text)
		if err != nil || meta["disable-model-invocation"] != true {
			t.Errorf("%q: %v %v", text, meta, err)
		}
	}
	if _, _, err := frontMatter("---\ndisable-model-invocation: true\n"); err == nil {
		t.Error("a front matter without an end must be refused")
	}
	if meta, body, err := frontMatter("----\ntext"); err != nil || meta != nil || body != "----\ntext" {
		t.Errorf("a line of four dashes is no front matter: %v %q %v", meta, body, err)
	}
}

func TestSkillsPathThatIsAFile(t *testing.T) {
	market, err := parseFiles(t, map[string]string{
		marketplaceFile:                `{"name":"m","plugins":[{"name":"a","source":"./a"}]}`,
		"a/.claude-plugin/plugin.json": `{"skills":"./notes.md","commands":"./c.md"}`,
		"a/notes.md":                   "notes",
		"a/c.md":                       "command",
	})
	if err != nil {
		t.Fatal(err)
	}
	pkg := market.Packages[0]
	if pkg.Unavailable != "" || len(pkg.Items) != 1 || !slices.Equal(componentNames(pkg), []string{"bad-path notes.md"}) {
		t.Errorf("%q %v %v", pkg.Unavailable, itemNames(pkg), componentNames(pkg))
	}
}

func TestBrokenComponentFile(t *testing.T) {
	market, err := parseFiles(t, map[string]string{
		marketplaceFile:      `{"name":"m","plugins":[{"name":"a","source":"./a"}]}`,
		"a/.mcp.json":        `{"s":{},"s":{}}`,
		"a/commands/c.md":    "command",
		"a/hooks/hooks.json": `[`,
	})
	if err != nil {
		t.Fatal(err)
	}
	pkg := market.Packages[0]
	want := []string{"broken-file hooks/hooks.json", "broken-file .mcp.json"}
	if pkg.Unavailable != "" || len(pkg.Items) != 1 || !slices.Equal(componentNames(pkg), want) {
		t.Errorf("%q %v %v", pkg.Unavailable, itemNames(pkg), componentNames(pkg))
	}
}

func TestDuplicateItemNames(t *testing.T) {
	market, err := parseFiles(t, map[string]string{
		marketplaceFile:       `{"name":"m","plugins":[{"name":"a","source":"./a"}]}`,
		"a/skills/x/SKILL.md": "skill",
		"a/commands/x.md":     "command",
		"a/agents/x.md":       "agent",
		"a/agents/y.md":       "---\nname: not a name\n---\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"skill x", "command x broken", "agent x", "agent not a name broken"}
	if got := itemNames(market.Packages[0]); !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

func TestInlineShell(t *testing.T) {
	for _, text := range []string{"!`date`", "Day: !`date`", "```!\ndate\n```"} {
		if !inlineShell.MatchString(text) {
			t.Errorf("%q has inline shell", text)
		}
	}
	for _, text := range []string{"Great!`x`", "`date`", "```\ndate\n```", "Not this! ` `"} {
		if inlineShell.MatchString(text) {
			t.Errorf("%q has no inline shell", text)
		}
	}
}
