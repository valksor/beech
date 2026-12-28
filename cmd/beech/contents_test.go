package main

import (
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
)

// A person approves the resources and prompts of a server together with its read-only tools.
func TestApproveResourcesAndPrompts(t *testing.T) {
	beech, dir := bare(t)
	folder := t.TempDir()
	addStandIn(t, folder, "shed", "content")
	configure(t, beech, func(c *config.Config) {
		c.Rules = []config.Rule{{Name: "r", Directory: dir, Items: []string{"server/shed"}}}
		c.Roles = map[string]config.Role{"reader": {All: true}}
	})
	t.Chdir(dir)
	load := func(role string) (string, string, int) {
		return fromShell(t, "", "load", "shed__plan", "--kind", "prompt", "--role", role, "--", `{"bed":"north"}`)
	}
	if out, problems, code := load("default"); code != 0 || !strings.Contains(out, "plan for north") {
		t.Errorf("%d %s%s", code, out, problems)
	}
	if _, problems, code := load("reader"); code != 1 || !strings.Contains(problems, "beech server approve shed") {
		t.Errorf("before the approval: %d %s", code, problems)
	}
	if shown := yes(t, "server", "approve", "shed"); !strings.Contains(shown, "New read-only marks: (resources and prompts), report") {
		t.Errorf("%s", shown)
	}
	if out, problems, code := load("reader"); code != 0 || !strings.Contains(out, "plan for north") {
		t.Errorf("after the approval: %d %s%s", code, out, problems)
	}
}
