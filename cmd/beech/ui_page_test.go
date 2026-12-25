package main

import (
	"encoding/json/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

// at follows "a.0.b" into a decoded answer.
func at(value any, path string) (any, bool) {
	for name := range strings.SplitSeq(path, ".") {
		switch node := value.(type) {
		case map[string]any:
			found, ok := node[name]
			if !ok {
				return nil, false
			}
			value = found
		case []any:
			i, err := strconv.Atoi(name)
			if err != nil || i >= len(node) {
				return nil, false
			}
			value = node[i]
		default:
			return nil, false
		}
	}
	return value, true
}

// Each view of the page gets the data that it reads.
func TestUIViewsGetTheirData(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	repo, dir := choiceMarket(t)
	t.Chdir(dir)
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"secret_store":"file"}`})
	install(t, repo)
	client := filepath.Join(os.Getenv("HOME"), ".claude")
	testrepo.Write(t, client, map[string]string{"settings.json": `{}`})
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"secret_store":"file",` +
		`"profiles":[{"client":"claude-code","directory":` + quoted(t, client) + `}],` +
		`"rules":[{"name":"beds","directory":` + quoted(t, dir) + `,"packages":["seeds@garden"],` +
		`"items":["server/shed"],"env":{"BED":"north"}}],` +
		`"roles":{"viewer":{"packages":["seeds@garden"]}},` +
		`"projects":[{"directory":` + quoted(t, dir) + `,"hooks":"pinned"}],` +
		`"grants":{"seeds@garden":{"source":"/nowhere","git":true}},` +
		`"own_servers":{"shed":{"type":"stdio","command":"/bin/cat"}}}`})
	said(t, []string{"(the input is hidden): ", "value"}, "secret", "set", "--scripts", "seeds", "KEY")
	p := openPage(t)
	read := func(path string) (result any) {
		t.Helper()
		status, text := p.do(http.MethodGet, path, "")
		if status != http.StatusOK || json.Unmarshal([]byte(text), &result) != nil {
			t.Fatalf("%s: %d %s", path, status, text)
		}
		return result
	}
	state := read("/api/state")
	seen := read("/api/directory?role=viewer&dir=" + url.QueryEscape(dir))
	p.end()

	for view, paths := range map[string][]string{
		"sources": {"sources.0.source", "sources.0.commits.0.commit", "sources.0.marketplace.name"},
		"packages": {
			"sources.0.marketplace.packages.0.name", "sources.0.marketplace.packages.0.version",
			"sources.0.marketplace.packages.0.items.0.kind", "sources.0.marketplace.packages.0.items.0.name",
			"sources.0.marketplace.packages.0.items.0.description",
			"sources.0.marketplace.packages.0.items.0.person_only",
			"sources.0.marketplace.packages.0.components.0.kind", "sources.0.marketplace.packages.0.components.0.file",
			"servers.servers.0.name", "servers.servers.0.package", "servers.servers.0.server", "servers.servers.0.missing",
			"servers.servers.0.waiting_marks", "programs.programs", "options.options", "secrets.values.0.variable",
			"secrets.values.0.package", "secrets.values.0.marketplaces", "secrets.values.0.set",
			"secrets.values.0.expired", "secrets.values.0.used", "secrets.missing",
		},
		"rules": {
			"rules.0.name", "rules.0.directory", "rules.0.packages", "rules.0.env.BED", "rules.0.hook_lines.0",
			"projects.0.directory", "projects.0.hooks", "projects.0.waiting.0", "grants.seeds@garden.other_source",
			"grants.seeds@garden.git",
		},
		"roles": {"roles.viewer.packages"},
		"waiting": {
			"problems", "servers.problems", "secrets.problems", "options.problems", "programs.problems",
		},
	} {
		for _, path := range paths {
			if _, ok := at(state, "state."+path); !ok {
				t.Errorf("%s: the state has no %s", view, path)
			}
		}
	}
	for _, path := range []string{
		"rules.0", "problems", "offered.0.name", "offered.0.kind", "offered.0.package", "offered.0.description",
		"not_offered", "not_run", "not_chosen", "hooks.0.name", "hooks.0.package", "hooks.0.event", "hooks.0.state",
		"project_hooks.0.event", "project_hooks.0.file", "project_hooks.0.state", "servers.0.name", "servers.0.package",
		"servers.0.missing", "programs", "sandbox", "values.0.name", "values.0.value", "values.0.rule",
		"profiles.0.id", "profiles.0.status", "profiles.0.hook_status", "profiles.0.wrapper_status", "can_send_data",
		"fixed_paths",
	} {
		if _, ok := at(seen, path); !ok {
			t.Errorf("the directory answer has no %s", path)
		}
	}
}

// The preview of a marketplace names first what it newly lets run or reach, and nothing for a change of text.
func TestUIShowsAccessFirst(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	t.Chdir(testrepo.Dir(t))
	server := func(variables string) string {
		return `{"mcpServers":{"almanac":{"type":"http","url":"https://almanac.example.invalid/mcp",` +
			`"headers":{` + variables + `}}}}`
	}
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"seeds","source":"./seeds"}]}`,
		"seeds/skills/sow/SKILL.md":       "---\ndescription: sow\n---\nText.\n",
		"seeds/skills/sow/dig.sh":         "#!/bin/sh\necho dig\n",
		"seeds/.mcp.json":                 server(`"Authorization":"${ALMANAC_TOKEN}"`),
	})
	if err := os.Chmod(filepath.Join(repo, "seeds", "skills", "sow", "dig.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	testrepo.Commit(t, repo)
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1}`})
	p := openPage(t)
	var seen []string
	has := func(action string, access []string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if !slices.ContainsFunc(access, func(text string) bool { return strings.Contains(text, want) }) {
				t.Errorf("%s: no %q in %q", action, want, access)
			}
		}
	}
	added := p.preview(&seen, "source-add", `{"address":`+quoted(t, repo)+`}`)
	has("add", added.Preview.Access, "executable file", "mcp-server almanac", "new origin", "ALMANAC_TOKEN")
	if status, text := p.apply(&seen, added.ID, "", false); status != http.StatusOK {
		t.Fatalf("%d %s", status, text)
	}
	update := func() previewed {
		testrepo.Commit(t, repo)
		found := p.preview(&seen, "source-update", `{"source":"garden"}`)
		if status, text := p.apply(&seen, found.ID, "", false); status != http.StatusOK {
			t.Fatalf("%d %s", status, text)
		}
		return found
	}
	testrepo.Write(t, repo, map[string]string{"seeds/skills/sow/SKILL.md": "---\ndescription: sows\n---\nMore.\n"})
	// The package can run a program, so a changed file of it is listed, and nothing else.
	text := []string{"seeds: changed file: skills/sow/SKILL.md (content)"}
	if found := update(); !slices.Equal(found.Preview.Access, text) {
		t.Errorf("a change of text: %q", found.Preview.Access)
	}
	testrepo.Write(t, repo, map[string]string{"seeds/.mcp.json": server(`"X-Key":"${SECOND_KEY}"`)})
	has("update", update().Preview.Access, "names a new variable: SECOND_KEY", "mcp-server almanac")
	// The way back gives the server its variable of before again.
	back := p.preview(&seen, "source-rollback", `{"source":"garden"}`)
	has("rollback", back.Preview.Access, "ALMANAC_TOKEN")
	p.end()
}
