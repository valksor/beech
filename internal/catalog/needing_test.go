package catalog

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

func TestNeeding(t *testing.T) {
	testrepo.Isolate(t)
	files := map[string]string{".claude-plugin/marketplace.json": `{"name":"m","plugins":[{"name":"base","source":"./base"},` +
		`{"name":"middle","source":"./middle"},{"name":"top","source":"./top"},{"name":"alone","source":"./alone"}]}`,
		"middle/.claude-plugin/plugin.json": `{"name":"middle","dependencies":["base"]}`,
		"top/.claude-plugin/plugin.json":    `{"name":"top","dependencies":["middle"]}`,
	}
	for _, name := range []string{"base", "middle", "top", "alone"} {
		files[name+"/skills/s/SKILL.md"] = "Text.\n"
	}
	install(t, testrepo.New(t, files))
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	global := func(name string, packages, items, off []string) config.Rule {
		return config.Rule{Name: name, Global: true, Packages: packages, Items: items, Off: off}
	}
	top, both := []string{"top@m"}, []string{
		`the rule "r" turns on middle@m, which needs it`, `the rule "r" turns on top@m, which needs it`,
	}
	for name, test := range map[string]struct {
		rules []config.Rule
		want  []string
	}{
		"no rule":                   {nil, nil},
		"itself":                    {[]config.Rule{global("r", []string{"base@m"}, nil, nil)}, nil},
		"another":                   {[]config.Rule{global("r", []string{"alone@m"}, nil, nil)}, nil},
		"also indirectly":           {[]config.Rule{global("r", top, nil, nil)}, both},
		"by an item":                {[]config.Rule{global("r", nil, []string{"top@m/skill/s"}, nil)}, both},
		"an item that is not there": {[]config.Rule{global("r", nil, []string{"top@m/skill/x"}, nil)}, nil},
		"off in the rule":           {[]config.Rule{global("r", top, nil, []string{"middle@m"})}, nil},
		"the item off":              {[]config.Rule{global("r", nil, []string{"top@m/skill/s"}, []string{"top@m/skill/s"})}, nil},
		"off everywhere": {[]config.Rule{
			{Name: "r", Directory: "/w", Packages: top}, global("stop", nil, nil, []string{"middle@m"}),
		}, nil},
		"off only in another directory": {[]config.Rule{
			global("r", top, nil, nil), {Name: "stop", Directory: "/w", Off: []string{"middle@m"}},
		}, both},
	} {
		got, err := Needing(home, config.Config{Rules: test.rules}, "base@m")
		if err != nil || !slices.Equal(got, test.want) {
			t.Errorf("%s: %v %v, want %v", name, got, err, test.want)
		}
	}
}

func TestNeedingKeepsDependencyBelowLinkedWorktree(t *testing.T) {
	testrepo.Isolate(t)
	files := map[string]string{
		".claude-plugin/marketplace.json": `{"name":"m","plugins":[{"name":"base","source":"./base"},{"name":"top","source":"./top"}]}`,
		"base/skills/s/SKILL.md":          "Text.\n",
		"top/.claude-plugin/plugin.json":  `{"name":"top","dependencies":["base"]}`,
		"top/hooks/hooks.json":            `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"sh \"${CLAUDE_PLUGIN_ROOT}/guard.sh\""}]}]}}`,
		"top/guard.sh":                    "#!/bin/sh\nexit 0\n",
	}
	install(t, testrepo.New(t, files))
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	root, linked := testrepo.New(t, map[string]string{"content": "main"}), filepath.Join(testrepo.Dir(t), "linked")
	testrepo.Git(t, root, "", "worktree", "add", "--detach", linked)
	settings := config.Config{Rules: []config.Rule{
		{Name: "exclude in main", Directory: root, Off: []string{"top@m/hook/guard.sh"}},
		{Name: "enable in linked", Directory: linked, Items: []string{"top@m/hook/PreToolUse:guard.sh"}},
	}}
	got, err := Needing(home, settings, "base@m")
	if err != nil || !slices.Equal(got, []string{`the rule "enable in linked" turns on top@m, which needs it`}) {
		t.Errorf("dependency reachable from a nested checkout: %v, %v", got, err)
	}
}
