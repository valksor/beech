package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

// A person sees which hooks belong to a skill, and cannot count on one of them.
func TestHooksOfASkillAreShown(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	install(t, testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"bed","source":"./bed"}]}`,
		"bed/skills/dig/SKILL.md": "---\ndescription: Dig\nhooks:\n  PreToolUse:\n    - matcher: Bash\n      hooks:\n" +
			"        - type: command\n          command: sh \"${CLAUDE_PLUGIN_ROOT}/guard.sh\"\n          once: true\n---\nDig.\n",
	}))
	dir := testrepo.Dir(t)
	testrepo.Write(t, beech, map[string]string{"config.json": fmt.Sprintf(
		`{"version":1,"rules":[{"name":"beds","directory":%q,"packages":["bed@garden"]}]}`, dir)})
	t.Chdir(dir)
	for want, args := range map[string][]string{
		"[after the skill dig was loaded; once]":          {"source", "show", "garden"},
		"PreToolUse:guard.sh (bed@garden) on Bash, after": {"show"},
		"it runs only after its skill dig was loaded": {
			"rule", "set", "beds", "--dir", dir, "--package", "bed@garden", "--required", "bed@garden/hook/guard.sh",
		},
	} {
		output, err := plain(t, "", args...)
		if !strings.Contains(output, want) || strings.Contains(output, "not supported: hooks") || (err != nil) != (args[0] == "rule") {
			t.Errorf("%v: %v: %s", args, err, output)
		}
	}
}
