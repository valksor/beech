package server

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/lsp/lsptest"
	"github.com/valksor/beech/internal/testrepo"
)

// languages gives a guard two packages with a language server each, for the same files. That of "hoses" cannot start.
func languages(t *testing.T) (g *guard, log string) {
	t.Helper()
	g = guarded(t)
	log = filepath.Join(t.TempDir(), "log")
	g.files["beds/.lsp.json"] = fmt.Sprintf(`{"soil":{"command":%q,"args":[%q,"push"],"env":{"LSP_LOG":%q},`+
		`"extensionToLanguage":{".gd":"garden"}}}`, os.Args[0], lsptest.Marker, log)
	g.files["hoses/.lsp.json"] = `{"drip":{"command":"absent-drip-server","extensionToLanguage":{".gd":"garden",".hose":"hose"}}}`
	g.publish()
	testrepo.Write(t, g.caller.Dir, map[string]string{"a.gd": "let bed\nweed\n", "b.hose": "hose\n", "c.txt": "text\n"})
	return g, log
}

func TestLSP(t *testing.T) {
	g, log := languages(t)
	c := connect(t, g.caller)
	listed := c.toolList()["lsp"]
	if listed == nil || listed.Annotations.ReadOnlyHint || !strings.Contains(listed.Description, "soil (.gd)") {
		t.Fatalf("%+v", listed)
	}

	g.does("pre", `echo "no weeding" >&2; exit 2`)
	ask := map[string]any{"action": "definition", "file": "a.gd", "line": 1, "symbol": "bed"}
	if result := c.with(inCodex, "lsp", ask); !result.IsError || !strings.Contains(textOf(result.Content), "no weeding") {
		t.Errorf("%s", textOf(result.Content))
	}
	if _, err := os.Stat(log); err == nil {
		t.Error("a hook denied the call, and the server started")
	}
	if seen := testrepo.Read(t, filepath.Join(g.home, "pre.log")); !strings.Contains(seen, `"tool_name":"LSP"`) ||
		!strings.Contains(seen, `"operation":"goToDefinition"`) || !strings.Contains(seen, `a.gd"`) {
		t.Errorf("%s", seen)
	}
	g.does("pre", "")

	if result := c.with(inCodex, "lsp", ask); result.IsError || !strings.Contains(textOf(result.Content), "a.gd:1:5: let bed") {
		t.Errorf("%s", textOf(result.Content))
	}
	result := c.with(inCodex, "lsp", map[string]any{"action": "diagnostics", "file": "a.gd"})
	for _, part := range []string{"soil:\na.gd:2:1: warning", `needs the program "absent-drip-server"`} {
		if text := textOf(result.Content); result.IsError || !strings.Contains(text, part) {
			t.Errorf("%q is not in %s", part, text)
		}
	}
	for _, wrong := range []struct {
		part  string
		input map[string]any
	}{
		{`use definition, diagnostics, hover, references, symbols`, map[string]any{"action": "rename", "file": "a.gd"}},
		{`no language server is for files as "c.txt"`, map[string]any{"action": "symbols", "file": "c.txt"}},
		{"is not in the project directory", map[string]any{"action": "symbols", "file": "/etc/hosts"}},
		{"absent-drip-server", map[string]any{"action": "symbols", "file": "b.hose"}},
	} {
		if result := c.with(inCodex, "lsp", wrong.input); !result.IsError || !strings.Contains(textOf(result.Content), wrong.part) {
			t.Errorf("%v: %s", wrong.input, textOf(result.Content))
		}
	}
}

// Without the sandbox, a language server is a program as each other. With it, it changes nothing.
func TestWhoGetsLSP(t *testing.T) {
	g, log := languages(t)
	names := func(caller catalog.Caller) (found []string) {
		for _, server := range catalog.Resolve(caller).LanguageServers() {
			found = append(found, server.Name)
		}
		return found
	}
	g.roles = `"reader":{"all":true},"skills":{"write":true,"items":["beds@shed/skill/s"]}`
	reader, skills := g.caller, g.caller
	reader.Role, skills.Role = "reader", "skills"
	child := g.caller
	child.Session = func() catalog.Session { return catalog.Session{Off: []string{"beds@shed"}} }
	failed := g.caller
	failed.Session = func() catalog.Session { return catalog.Session{Err: fmt.Errorf("gone")} }

	g.rule = `"packages":["beds@shed","hoses@shed"]`
	g.configure()
	for _, c := range []struct {
		caller catalog.Caller
		want   []string
	}{{g.caller, []string{"soil", "drip"}}, {reader, nil}, {skills, nil}, {child, []string{"drip"}}, {failed, nil}} {
		if got := names(c.caller); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, and not %q", c.caller.Role, got, c.want)
		}
	}

	g.rule = `"packages":["beds@shed","hoses@shed"],"sandbox":["beds@shed"]`
	g.configure()
	if got := names(reader); !slices.Equal(got, []string{"soil"}) {
		t.Errorf("%q", got)
	}
	if listed := connect(t, reader).toolList()["lsp"]; listed == nil || !listed.Annotations.ReadOnlyHint {
		t.Errorf("%+v", listed)
	}
	if listed := connect(t, g.caller).toolList()["lsp"]; listed == nil || listed.Annotations.ReadOnlyHint {
		t.Errorf("one of the two is not confined: %+v", listed)
	}
	// A client that has the tool as read-only does not ask, so the server does not start when the sandbox is gone.
	g.rule = `"packages":["beds@shed"],"sandbox":["beds@shed"]`
	g.configure()
	c := connect(t, g.caller)
	if listed := c.toolList()["lsp"]; listed == nil || !listed.Annotations.ReadOnlyHint {
		t.Fatalf("%+v", listed)
	}
	g.rule = `"packages":["beds@shed"]`
	g.configure()
	ask := map[string]any{"action": "symbols", "file": "a.gd"}
	if result := c.invoke("lsp", ask); !result.IsError || !strings.Contains(textOf(result.Content), "can change something now") {
		t.Errorf("%s", textOf(result.Content))
	}
	if _, err := os.Stat(log); err == nil {
		t.Error("the server started")
	}
	c.toolList()
	if result := c.invoke("lsp", ask); result.IsError {
		t.Errorf("%s", textOf(result.Content))
	}
	g.rule = `"items":["beds@shed/skill/s"]`
	g.configure()
	if listed := connect(t, g.caller).toolList()["lsp"]; listed != nil {
		t.Errorf("%+v", listed)
	}
}
