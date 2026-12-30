package main

import (
	"encoding/json/v2"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/testrepo"
)

func TestConnectOpenCode(t *testing.T) {
	beech, home := isolate(t)
	dir := folder(t, filepath.Join(home, ".config", "opencode"))
	output, err := inTerminal(t, "yes\n", "connect", "opencode")
	if err != nil || !strings.Contains(output, `"codemode": false`) || !strings.Contains(output, `"plugins": [`) {
		t.Fatalf("%v: %s", err, output)
	}
	if got := testrepo.Read(t, filepath.Join(beech, "bin", "opencode", "index.js")); !strings.Contains(got, `id: "beech"`) {
		t.Errorf("no bridge: %q", got)
	}
	if output, err = plain(t, "", "show"); err != nil || !strings.Contains(output, profileID("opencode", dir)) {
		t.Errorf("%v: %s", err, output)
	}
	if output, err = plain(t, "", "connect", "opencode", "--ask"); err == nil || !strings.Contains(output, "cannot make OpenCode ask") {
		t.Errorf("--ask: %v: %s", err, output)
	}
	if output, err = inTerminal(t, "yes\n", "disconnect", "opencode"); err != nil || !strings.Contains(output, `Delete "beech" under`) {
		t.Errorf("%v: %s", err, output)
	}
}

func TestConnectOther(t *testing.T) {
	beech, _ := isolate(t)
	const settings = `{"version":1,"roles":{"limited":{}}}`
	testrepo.Write(t, beech, map[string]string{"config.json": settings})
	// Nothing is remembered, so it needs no terminal.
	output, err := plain(t, "", "connect", "other", "--role", "limited", "--tools", "direct")
	if err != nil || !strings.Contains(output, "required hooks do not block") {
		t.Fatalf("%v: %s", err, output)
	}
	got, _ := printedClaude(t, output)
	if strings.Join(got.Args, " ") != "mcp --role limited --tools direct" {
		t.Errorf("%+v", got)
	}
	if output, err = plain(t, "", "connect", "other", "--role", "weeding"); err == nil {
		t.Errorf("a role that is not there: %s", output)
	}
	if got := testrepo.Read(t, filepath.Join(beech, "config.json")); got != settings {
		t.Errorf("changed: %s", got)
	}
}

func TestShowOpenCodeProjectOverride(t *testing.T) {
	_, home := isolate(t)
	profileDir := folder(t, filepath.Join(home, ".config", "opencode"))
	yes(t, "connect", "opencode")
	profile := config.Profile{Client: config.ClientOpenCode, Directory: profileDir}
	entry, err := connect.Prepare(profile)
	if err != nil {
		t.Fatal(err)
	}
	hook, err := connect.PrepareHooks(profile)
	if err != nil {
		t.Fatal(err)
	}
	strip := func(s string) string { return strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(s), "{"), "}") }
	testrepo.Write(t, profileDir, map[string]string{
		"opencode.json": fmt.Sprintf("{%s,%s}", strip(entry.Entry), strip(hook.Entry)),
	})
	project := testrepo.Dir(t)
	nested := filepath.Join(project, "nested")
	testrepo.Write(t, project, map[string]string{"nested/opencode.jsonc": `{"plugins":["-beech"]}`})
	check := func(dir, file, want string) {
		t.Helper()
		view := showJSON(t, dir)
		if len(view.Profiles) != 1 || view.Profiles[0].HookStatus != want || view.Profiles[0].HookFile != file {
			t.Fatalf("%s: %+v", dir, view.Profiles)
		}
	}
	check(project, filepath.Join(profileDir, "opencode.json"), connect.Present)
	check(nested, filepath.Join(nested, "opencode.jsonc"), connect.Different)
	output, err := plain(t, "", "doctor", nested, "--json")
	var report doctorReport
	if err != nil || json.Unmarshal([]byte(output), &report) != nil {
		t.Fatalf("doctor: %v, %s", err, output)
	}
	for _, check := range report.Checks {
		if check.ID == "client.hooks" && check.Status == connect.Different &&
			check.File == filepath.Join(nested, "opencode.jsonc") {
			return
		}
	}
	t.Error("doctor did not report the project hook override")
}
