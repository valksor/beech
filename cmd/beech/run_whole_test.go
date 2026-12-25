package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sessions "github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// A package that has only hooks or programs runs when the rules turn it on and the role allows all of it.
func TestRunAPackageWithoutItems(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	source := t.TempDir()
	testrepo.Write(t, source, map[string]string{
		".claude-plugin/marketplace.json": `{"name": "garden", "plugins": [{"name": "rake", "source": "./rake"},` +
			`{"name": "seeds", "source": "./seeds"}]}`,
		"rake/bin/leaves":           "#!/bin/sh\necho raked\n",
		"rake/hooks/hooks.json":     `{"hooks":{}}`,
		"seeds/skills/sow/SKILL.md": "---\ndescription: sow\n---\nText.\n",
	})
	if err := os.Chmod(filepath.Join(source, "rake", "bin", "leaves"), 0o755); err != nil {
		t.Fatal(err)
	}
	testrepo.Commit(t, source)
	install(t, source)
	dir := testrepo.Dir(t)
	run := func(rule, roles, role string, more ...string) string {
		t.Helper()
		testrepo.Write(t, beech, map[string]string{"config.json": fmt.Sprintf(
			`{"version":1,"rules":[{"name":"g","directory":%q,%s}],"roles":{%s}}`, dir, rule, roles)})
		args := append([]string{"run"}, more...)
		if role != "" {
			args = append(args, "--role", role)
		}
		stdout, stderr, err := beechIn(t, dir, append(args, "rake", "--", "leaves")...)
		if err == nil {
			return stdout
		}
		if stdout != "" || !strings.Contains(stderr, "is not available") {
			t.Fatalf("%v: %q %q", err, stdout, stderr)
		}
		return ""
	}
	const on = `"packages":["rake@garden"]`
	const roles = `"whole":{"packages":["rake@garden"],"write":true},` +
		`"other":{"packages":["seeds@garden"],"write":true},` +
		`"item":{"items":["seeds@garden/skill/sow"],"write":true}`
	if got := run(on, "", ""); got != "raked\n" {
		t.Errorf("on: %q", got)
	}
	if got := run(on, roles, "whole"); got != "raked\n" {
		t.Errorf("a role with the package: %q", got)
	}
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	handle, _, _, err := sessions.New(home, sessions.Session{Directory: dir, Off: []string{"rake@garden"}})
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]string{
		"off by the session":      run(on, "", "", "--session", handle),
		"off by a rule":           run(on+`,"off":["rake@garden"]`, "", ""),
		"not turned on":           run(`"packages":["seeds@garden"]`, "", ""),
		"a role without it":       run(on, roles, "other"),
		"a role with one item of": run(on+`,"items":["seeds@garden/skill/sow"]`, roles, "item"),
	} {
		if got != "" {
			t.Errorf("%s: %q", name, got)
		}
	}
}
