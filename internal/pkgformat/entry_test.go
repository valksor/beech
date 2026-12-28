package pkgformat

import (
	"slices"
	"strings"
	"testing"
)

// With "strict": false the marketplace entry describes the package, so a manifest next to it may not be contradicted.
func TestEntryThatIsNotStrict(t *testing.T) {
	const manifest = "a/.claude-plugin/plugin.json"
	parse := func(members string, files map[string]string) Package {
		files[marketplaceFile] = `{"name":"m","plugins":[{"name":"a","source":"./a","strict":false` + members + `}]}`
		market, err := parseFiles(t, files)
		if err != nil {
			t.Fatal(err)
		}
		return market.Packages[0]
	}
	alone := parse(`,"commands":"./more/x.md"`, map[string]string{
		"a/more/x.md": "X.", "a/skills/s/SKILL.md": "S.",
		"a/hooks/hooks.json": `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"true"}]}]}}`,
	})
	if alone.Unavailable != "" || !slices.Contains(itemNames(alone), "command x") ||
		!slices.Contains(itemNames(alone), "skill s") || !slices.Contains(componentNames(alone), "hook Stop") {
		t.Errorf("without a manifest: %q, %v, %v", alone.Unavailable, itemNames(alone), componentNames(alone))
	}
	conflict := parse(`,"commands":"./more/x.md"`, map[string]string{manifest: `{"name":"a"}`, "a/more/x.md": "X."})
	if !strings.Contains(conflict.Unavailable, "commands") {
		t.Errorf("a conflict: %q", conflict.Unavailable)
	}
	both := parse(`,"mcpServers":{"s":{}}`, map[string]string{manifest: `{"name":"a"}`, "a/skills/s/SKILL.md": "S."})
	if both.Unavailable != "" || !slices.Equal(itemNames(both), []string{"skill s"}) ||
		slices.Contains(componentNames(both), "mcp-server s") {
		t.Errorf("no conflict: %q, %v, %v", both.Unavailable, itemNames(both), componentNames(both))
	}
}

// Inline hooks of the entry replace those of the package for the same event, and only those.
func TestEntryHooksReplace(t *testing.T) {
	hook := func(event, command string) string {
		return `"` + event + `":[{"hooks":[{"type":"command","command":"` + command + `"}]}]`
	}
	pkg := only(t, map[string]string{
		marketplaceFile:                `{"name":"m","plugins":[{"name":"a","source":"./a","hooks":{` + hook("Stop", "entry") + `}}]}`,
		"a/.claude-plugin/plugin.json": `{"name":"a","hooks":{` + hook("Stop", "manifest") + `}}`,
		"a/hooks/hooks.json":           `{"hooks":{` + hook("Stop", "file") + `,` + hook("PreToolUse", "other") + `}}`,
	})
	running := func(level int) (result []string) {
		pkg.Approval = Approval{Support: level, Market: "m"}
		for _, handler := range Handlers(pkg) {
			if handler.Unsupported == "" {
				result = append(result, handler.Command)
			}
		}
		slices.Sort(result)
		return result
	}
	if got := running(0); !slices.Equal(got, []string{"entry", "file", "manifest", "other"}) {
		t.Errorf("before the approval all run: %q", got)
	}
	if got := running(Support()); !slices.Equal(got, []string{"entry", "other"}) {
		t.Errorf("after the approval: %q", got)
	}
}

func TestFieldsForTheClient(t *testing.T) {
	item := func(file, head string) Item {
		pkg := only(t, map[string]string{
			marketplaceFile: `{"name":"m","plugins":[{"name":"a","source":"./a"}]}`,
			"a/" + file:     "---\n" + head + "\n---\nBody.\n",
		})
		return pkg.Items[0]
	}
	const agent, skill = "agents/x.md", "skills/x/SKILL.md"
	got := item(agent, "description: d\nskills: [one, two]\nmaxTurns: 5\nisolation: worktree\neffort: high\nbackground: true")
	if len(got.Unsupported) != 0 || !slices.Equal(got.Skills, []string{"one", "two"}) || len(got.Settings) != 4 ||
		got.Settings["maxTurns"] != "5" || got.Settings["background"] != "true" {
		t.Errorf("%+v", got)
	}
	got = item(skill, "description: d\nwhen_to_use: In frost\ncontext: fork\nagent: Explore")
	if len(got.Unsupported) != 0 || got.Description != "d - In frost" || got.Settings["agent"] != "Explore" {
		t.Errorf("%+v", got)
	}
	if got = item(skill, "when_to_use: In frost"); got.Description != "Body. - In frost" {
		t.Errorf("%q", got.Description)
	}
	// A bad value is listed, and the item stays.
	for _, test := range []struct{ file, key, value string }{
		{agent, "skills", "{a: b}"}, {agent, "skills", "[]"}, {agent, "maxTurns", "many"}, {agent, "maxTurns", "0"},
		{agent, "isolation", "[a]"}, {agent, "effort", "a b"}, {agent, "background", "maybe"},
		{agent, "when_to_use", "now"}, {agent, "context", "fork"},
		{skill, "when_to_use", "[a]"}, {skill, "context", "{a: b}"}, {skill, "agent", "a b"}, {skill, "effort", "[a]"},
		{skill, "skills", "[one]"}, {skill, "maxTurns", "5"},
	} {
		got := item(test.file, "description: d\n"+test.key+": "+test.value)
		if got.Broken != "" || got.Description != "d" || !slices.Equal(got.Unsupported, []string{test.key}) ||
			len(got.Settings) != 0 || len(got.Skills) != 0 {
			t.Errorf("%s: %s: %+v", test.key, test.value, got)
		}
	}
}
