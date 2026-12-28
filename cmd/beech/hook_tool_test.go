package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

// "beech hook" starts the server of a hook that calls a tool, and ends it before it answers.
func TestHookCommandCallsATool(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	dir, folder := testrepo.Dir(t), t.TempDir()
	install(t, testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"bed","source":"./bed"}]}`,
		"bed/.mcp.json":                   `{"mcpServers":{"shed":` + standIn(t, folder, "shed", "") + `}}`,
		"bed/hooks/hooks.json": `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"mcp_tool",` +
			`"server":"plugin:bed:shed","tool":"report","onFailure":"block"}]}]}}`,
	}))
	testrepo.Write(t, beech, map[string]string{"config.json": fmt.Sprintf(
		`{"version":1,"secret_store":"file","rules":[{"name":"beds","directory":%q,"packages":["bed@garden"]}]}`, dir)})
	// The tool answers with a text that is no decision, which a hook that has to block must not pass.
	output, err := plain(t, hookEvent(dir), "hook", "claude-code")
	if err != nil || !strings.Contains(output, `"permissionDecision":"deny"`) ||
		!strings.Contains(output, "PreToolUse:report") || !strings.Contains(output, "not a valid answer") {
		t.Errorf("%v: %s", err, output)
	}
	if _, err := os.Stat(filepath.Join(folder, "shed")); err != nil {
		t.Errorf("the server did not start: %v", err)
	}
}
