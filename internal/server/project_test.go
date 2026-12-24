package server

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// named connects a client that says its name, as each client of MCP does.
func named(t *testing.T, caller catalog.Caller, name string) *mcp.ClientSession {
	t.Helper()
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = Run(ctx, caller, inRead, outWrite) // reason: the end of the test cancels it
		_ = outWrite.Close()                   // reason: a pipe never fails to close
	}()
	client := mcp.NewClient(&mcp.Implementation{Name: name, Version: "1"}, nil)
	session, err := client.Connect(context.Background(), &mcp.IOTransport{Reader: outRead, Writer: inWrite}, nil)
	if err != nil {
		stop()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stop()
		<-done
		_ = session.Close() // reason: the server is gone already
	})
	return session
}

// A client that is not Claude Code gets the hooks of the project around the tools of Beech.
func TestHooksOfTheProjectAroundToolsOfBeech(t *testing.T) {
	g := guarded(t)
	dir := g.caller.Dir
	testrepo.Write(t, dir, map[string]string{
		".claude/settings.json": `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[` +
			`{"type":"command","command":"sh \"$CLAUDE_PROJECT_DIR/.claude/deny.sh\""}]}]}}`,
		".claude/deny.sh": "echo 'not in this garden' >&2\nexit 2\n",
	})
	settings, _, err := config.Read(g.beech)
	if err != nil {
		t.Fatal(err)
	}
	settings.Projects = []config.Project{{Directory: dir, Hooks: config.HooksOn}}
	if err := store.WriteJSON(filepath.Join(g.beech, "config.json"), settings); err != nil {
		t.Fatal(err)
	}

	caller := g.caller
	caller.RunTool = true
	run := func(client, profile string) string {
		t.Helper()
		with := caller
		with.Profile = profile
		result, err := named(t, with, client).CallTool(context.Background(), &mcp.CallToolParams{
			Meta: inCodex, Name: "run", Arguments: map[string]any{"package": "beds@shed", "command": []string{"hello"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return said(result)
	}
	if got := run("codex-mcp-client", ""); !strings.Contains(got, "not in this garden") {
		t.Errorf("another client: %q", got)
	}
	if got := run("claude-code", ""); strings.Contains(got, "not in this garden") {
		t.Errorf("Claude Code runs them itself: %q", got)
	}
	if got := run("other", "claude-code-0a1b2c3d"); strings.Contains(got, "not in this garden") {
		t.Errorf("a profile of Claude Code: %q", got)
	}
}
