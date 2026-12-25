package catalog

import (
	"encoding/json/v2"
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

// A command gives one text, from a file and written into the marketplace, with each form of an argument.
func TestSameTextFromAFileAndInline(t *testing.T) {
	beech := testrepo.Isolate(t)
	bodies := map[string]string{
		"all":   "Plan $ARGUMENTS in ${CLAUDE_PLUGIN_ROOT}.",
		"index": "Plan $ARGUMENTS[1], then $ARGUMENTS[0].",
		"short": "Plan $1, then $0.",
		"named": "---\narguments: bed season\n---\nPlan $bed in $season.",
		"none":  "Plan the beds.",
	}
	files := map[string]string{}
	var commands []string
	for name, body := range bodies {
		// At the root of the package, which is also the folder of an inline text.
		files["a/"+name+".md"] = body
		content, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		commands = append(commands,
			`"file-`+name+`":{"source":"./`+name+`.md"},"inline-`+name+`":{"content":`+string(content)+`}`)
	}
	files[".claude-plugin/marketplace.json"] = `{"name":"m","plugins":[{"name":"a","source":"./a","commands":{` +
		strings.Join(commands, ",") + `}}]}`
	install(t, testrepo.New(t, files))
	dir := testrepo.Dir(t)
	configure(t, beech, []config.Rule{{Name: "r", Directory: dir, Packages: []string{"a@m"}}}, nil)
	view := resolve(dir, scope.DefaultRole)

	for name := range bodies {
		for _, arguments := range []string{"", `"north bed" spring`} {
			file, inline := textOf(t, view, "a:file-"+name, arguments), textOf(t, view, "a:inline-"+name, arguments)
			if file != inline || !strings.Contains(file, "Plan ") ||
				(arguments != "" && !strings.Contains(file, "north bed")) {
				t.Errorf("%s with %q: a file gives %q, inline %q", name, arguments, file, inline)
			}
		}
	}
}
