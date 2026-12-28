package main

import (
	"path/filepath"
	"strings"
	"testing"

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
