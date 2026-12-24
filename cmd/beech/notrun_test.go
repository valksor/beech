package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// Each component that Beech does not run is listed, and a value in a declaration shows as on the terminal.
func TestComponentsThatDoNotRun(t *testing.T) {
	testrepo.Isolate(t)
	noRole(t)
	const env = `"env":{"ALMANAC_TOKEN":"seedling-value"}`
	install(t, testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"shed","extra":{"oauth":{"clientSecret":"compost-value"}},` +
			`"plugins":[{"name":"beds","source":"./beds"}]}`,
		"beds/.claude-plugin/plugin.json": `{"name":"beds","mcpServers":"./bundle.mcpb","surprise":{` + env + `}}`,
		"beds/.mcp.json": `{"mcpServers":{"almanac":{"command":"absent-almanac",` + env + `},` +
			`"socket":{"type":"ws","url":"wss://socket.example.invalid","oauth":{"clientSecret":"compost-value"},` + env + `}}}`,
		"beds/.lsp.json": `{"soil":{"command":"soil-server",` + env + `}}`,
		"beds/hooks/hooks.json": `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"true"}]}],` +
			`"Harvest":[{"hooks":[{"type":"command","command":"true"}]}]}}`,
		"beds/skills/s/SKILL.md": "Beds.\n",
	}))

	output, err := plain(t, "", "show", testrepo.Dir(t), "--json")
	var parsed shown
	if err != nil || json.Unmarshal([]byte(output), &parsed) != nil {
		t.Fatalf("%v: %s", err, output)
	}
	var listed []string
	for _, component := range parsed.NotRun {
		listed = append(listed, component.Kind+" "+component.Name)
		if component.Digest == "" || component.File == "" && component.Kind != "mcp-bundle" {
			t.Errorf("%+v", component)
		}
	}
	slices.Sort(listed)
	want := []string{
		"hook Harvest", "lsp-server soil", "mcp-bundle ./bundle.mcpb", "mcp-server socket", "unknown-key extra",
		"unknown-key surprise",
	}
	if !slices.Equal(listed, want) {
		t.Errorf("%q, and not %q", listed, want)
	}
	// The package declares the token itself, so the terminal shows it too.
	contains(t, output, "seedling-value", "[redacted]")
	lacks(t, output, "compost-value")

	source, err := plain(t, "", "source", "show", "shed", "--json")
	var whole store.Snapshot
	if err != nil || json.Unmarshal([]byte(source), &whole) != nil {
		t.Fatalf("%v: %s", err, source)
	}
	all := slices.Clone(whole.Marketplace.Unsupported)
	for _, pkg := range whole.Marketplace.Packages {
		all = append(all, pkg.Components...)
	}
	for _, component := range parsed.NotRun {
		found := slices.IndexFunc(all, func(c pkgformat.Component) bool {
			return c.Kind == component.Kind && c.Name == component.Name
		})
		if found < 0 || all[found].Digest != component.Digest || all[found].File != component.File ||
			compacted(all[found].Declaration) != compacted(component.Declaration) {
			t.Errorf("source show has not the same %s %s: %s", component.Kind, component.Name, source)
		}
	}
	lacks(t, source, "compost-value")
}

func compacted(value jsontext.Value) string { return strings.Join(strings.Fields(string(value)), "") }
