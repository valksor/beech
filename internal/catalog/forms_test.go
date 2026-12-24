package catalog

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/testrepo"
)

func textOf(t *testing.T, view View, name, arguments string) string {
	t.Helper()
	item, err := view.Find(name, "")
	if err != nil {
		t.Fatal(err)
	}
	text, err := view.Text(item, arguments)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func TestTextOfTheNewForms(t *testing.T) {
	beech := testrepo.Isolate(t)
	counter := filepath.Join(t.TempDir(), "counter")
	shell := "`echo x >> " + counter + "`"
	install(t, testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"m","plugins":[{"name":"a","source":"./a","commands":{
			"plain":{"content":"Plan $ARGUMENTS in ${CLAUDE_SKILL_DIR}."},
			"line":{"content":"---\ndescription: d\n---\nSee !` + shell + `."},
			"block":{"content":"` + "```" + `!\necho x >> ` + counter + `\n` + "```" + `"}}}]}`,
		"a/agents/pruner.toml": "name = \"pruner\"\ndescription = \"Prunes\"\ndeveloper_instructions = \"Cut.\"\n" +
			"[mcp_servers.weather]\ncommand = \"weather\"\n",
	}))
	dir := testrepo.Dir(t)
	configure(t, beech, []config.Rule{{Name: "r", Directory: dir, Packages: []string{"a@m"}}}, nil)
	view := resolve(dir, scope.DefaultRole)

	const header = "run each command that it marks"
	for _, name := range []string{"a:line", "a:block"} {
		if text := textOf(t, view, name, ""); !strings.Contains(text, header) || !strings.Contains(text, counter) {
			t.Errorf("%s: %q", name, text)
		}
	}
	if _, err := os.Stat(counter); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Beech ran the inline shell: %v", err)
	}
	item, err := view.Find("a:plain", "")
	if err != nil {
		t.Fatal(err)
	}
	// An inline text has the package folder as its own.
	text := textOf(t, view, "a:plain", "beds")
	if strings.Contains(text, header) || !strings.HasSuffix(text, "\n\nPlan beds in "+item.Root+".") {
		t.Errorf("%q", text)
	}
	text = textOf(t, view, "a:pruner", "")
	if !strings.Contains(text, "MCP servers of this agent, which Beech does not start: weather\n") ||
		!strings.HasSuffix(text, "\n\nCut.") || strings.Contains(text, "developer_instructions") {
		t.Errorf("%q", text)
	}
}
