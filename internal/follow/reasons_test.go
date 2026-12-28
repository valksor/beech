package follow

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

type files = map[string]string

const (
	marketplaceFile = ".claude-plugin/marketplace.json"
	manifestFile    = "tools/.claude-plugin/plugin.json"
	serversFile     = "tools/.mcp.json"
	pruning         = "tools/skills/pruning/SKILL.md"
	frost           = "tools/skills/frost/SKILL.md"
	personOnly      = "---\ndescription: frost\ndisable-model-invocation: true\n---\nText.\n"
	open            = "---\ndescription: frost\n---\nText.\n"
)

func marketplace(name string, packages ...string) string {
	var entries []string
	for _, pkg := range packages {
		entries = append(entries, `{"name":"`+pkg+`","source":"./`+pkg+`"}`)
	}
	return `{"name":"` + name + `","plugins":[` + strings.Join(entries, ",") + `]}`
}

const hooksFile = "tools/hooks/hooks.json"

// hooksOf is a hooks file with one hook.
func hooksOf(event, matcher, members string) string {
	return `{"hooks":{"` + event + `":[{"matcher":"` + matcher + `","hooks":[{"type":"command",` + members + `}]}]}}`
}

func guard(matcher, members string) string {
	return hooksOf("PreToolUse", matcher, `"command":"sh \"${CLAUDE_PLUGIN_ROOT}/guard.sh\""`+members)
}

// guarded requires the hook of guard for Bash.
func guarded() config.Config {
	return config.Config{Rules: []config.Rule{{Name: "beds", Global: true, Required: []config.Required{{
		Hook: "tools@garden/hook/guard.sh", Events: []config.HookEvent{{Event: "PreToolUse", Matcher: "Bash"}},
	}}}}}
}

// parsed is the snapshot of the small garden with other files on top. An empty content removes a file.
func parsed(t *testing.T, changes files) store.Snapshot {
	t.Helper()
	all := files{
		marketplaceFile:             marketplace("garden", "tools", "seeds"),
		pruning:                     "---\ndescription: cut\n---\nText.\n",
		frost:                       personOnly,
		"seeds/skills/sow/SKILL.md": "---\ndescription: sow\n---\nText.\n",
	}
	maps.Copy(all, changes)
	maps.DeleteFunc(all, func(_, content string) bool { return content == "" })
	dir := t.TempDir()
	testrepo.Write(t, dir, all)
	market, err := pkgformat.Parse(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	return store.Snapshot{Marketplace: market}
}

func declaredServers(declaration string) string {
	return `{"mcpServers":{"almanac":` + declaration + `}}`
}

func options(userConfig string) string { return `{"name":"tools","userConfig":{` + userConfig + `}}` }

func needs(dependencies string) string {
	return `{"name":"tools","dependencies":[` + dependencies + `]}`
}

func rules(refs ...string) config.Config {
	return config.Config{Version: 1, Rules: []config.Rule{{Name: "beds", Global: true, Items: refs}}}
}

func TestReasons(t *testing.T) {
	const (
		stdio  = `{"command":"almanac","env":{"KEY":"${ALMANAC_KEY}"}}`
		remote = `{"type":"http","url":"https://almanac.example.invalid/v1"}`
		hook   = `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo ${GARDEN_TOKEN}"}]}]}}`
		secret = `"key":{"type":"string","sensitive":true}`
		named  = "tools@garden/skill/pruning"
	)
	withoutPruning := files{pruning: ""}
	for name, test := range map[string]struct {
		old, new files
		settings config.Config
		unread   error
		want     []string // one for each reason: nothing means that a check applies the change
	}{
		"a new variable": {
			old:  files{serversFile: declaredServers(stdio)},
			new:  files{serversFile: declaredServers(`{"command":"almanac","args":["--token=${GARDEN_TOKEN}"],"env":{"KEY":"${ALMANAC_KEY}"}}`)},
			want: []string{`the MCP server "almanac" of tools names a new variable: GARDEN_TOKEN`},
		},
		"a new variable with a default, inside another one": {
			old:  files{serversFile: declaredServers(stdio)},
			new:  files{serversFile: declaredServers(`{"command":"almanac","env":{"KEY":"${ALMANAC_KEY:-${OTHER:-x}}"}}`)},
			want: []string{"names a new variable: OTHER"},
		},
		"a new variable as a header name": {
			old:  files{serversFile: declaredServers(remote)},
			new:  files{serversFile: declaredServers(`{"type":"http","url":"https://almanac.example.invalid/v1","headers":{"${HEADER}":"x"}}`)},
			want: []string{"names a new variable: HEADER"},
		},
		"the same variable with a default, and one of Claude": {
			old: files{serversFile: declaredServers(stdio)},
			new: files{serversFile: declaredServers(`{"command":"${CLAUDE_PLUGIN_ROOT}/almanac","env":{"KEY":"${ALMANAC_KEY:-none}"}}`)},
		},
		"a new variable of Codex in a list": {
			old:  files{serversFile: declaredServers(stdio)},
			new:  files{serversFile: declaredServers(`{"command":"almanac","env":{"KEY":"${ALMANAC_KEY}"},"env_vars":["GARDEN_TOKEN"]}`)},
			want: []string{`the MCP server "almanac" of tools names a new variable: GARDEN_TOKEN`},
		},
		"a new variable of Codex in a list of objects": {
			old:  files{serversFile: declaredServers(`{"command":"a","env_vars":["ONE"]}`)},
			new:  files{serversFile: declaredServers(`{"command":"a","env_vars":["ONE",{"name":"TWO","source":"remote"}]}`)},
			want: []string{"names a new variable: TWO"},
		},
		"a new variable as a bearer token": {
			old:  files{serversFile: declaredServers(remote)},
			new:  files{serversFile: declaredServers(`{"url":"https://almanac.example.invalid/v1","bearer_token_env_var":"TOKEN"}`)},
			want: []string{"names a new variable: TOKEN"},
		},
		"a new variable as a header value of Codex": {
			old:  files{serversFile: declaredServers(remote)},
			new:  files{serversFile: declaredServers(`{"url":"https://almanac.example.invalid/v1","env_http_headers":{"X-Bed":"BED"}}`)},
			want: []string{"names a new variable: BED"},
		},
		"the same variables of Codex, and the folders of the package": {
			old: files{serversFile: declaredServers(`{"command":"a","env_vars":["ONE"],"bearer_token_env_var":"TWO",` +
				`"env_http_headers":{"X":"THREE"}}`)},
			new: files{serversFile: declaredServers(`{"command":"a","env_vars":[{"name":"ONE"},"PLUGIN_DATA"],` +
				`"bearer_token_env_var":"TWO","env_http_headers":{"Y":"THREE"},"args":["${PLUGIN_ROOT}","${PLUGIN_DATA}"]}`)},
		},
		"a new variable in a hook": {
			old: files{serversFile: declaredServers(stdio)},
			new: files{serversFile: declaredServers(stdio), "tools/hooks/hooks.json": hook},
		},
		"a new sensitive value": {
			new:  files{manifestFile: options(secret)},
			want: []string{"tools has a new sensitive userConfig value: key"},
		},
		"a value that becomes sensitive": {
			old:  files{manifestFile: options(`"key":{"type":"string"}`)},
			new:  files{manifestFile: options(secret)},
			want: []string{"new sensitive userConfig value: key"},
		},
		"a new value that is not sensitive": {
			old: files{manifestFile: options(secret)},
			new: files{manifestFile: options(secret + `,"rows":{"type":"number","sensitive":false}`)},
		},
		"a new origin": {
			old:  files{serversFile: declaredServers(remote)},
			new:  files{serversFile: declaredServers(`{"type":"http","url":"https://other.example.invalid/v1"}`)},
			want: []string{`the MCP server "almanac" of tools has a URL with a new origin: https://other.example.invalid`},
		},
		"a new server with a URL": {
			new:  files{serversFile: declaredServers(remote)},
			want: []string{"has a URL with a new origin: https://almanac.example.invalid"},
		},
		"a changed path of the same origin": {
			old: files{serversFile: declaredServers(remote)},
			new: files{serversFile: declaredServers(`{"type":"http","url":"HTTPS://Almanac.example.invalid/v2?rows=1"}`)},
		},
		"a lost mark": {
			new:  files{frost: open},
			want: []string{"the skill tools:frost lost the mark that only a person can run it"},
		},
		"an added mark": {old: files{frost: open}, new: files{frost: personOnly}},
		"a person-only item that is gone, with a new open one": {
			new: files{frost: "", "tools/skills/thaw/SKILL.md": open},
			want: []string{"the skill tools:frost that only a person can run is gone, and the package has a new one " +
				"without the mark: skill tools:thaw"},
		},
		"a person-only item that is gone, with a new marked one": {
			new: files{frost: "", "tools/skills/thaw/SKILL.md": personOnly},
		},
		"a person-only item that is gone alone": {new: files{frost: ""}},
		"a person-only item that moves to another package without the mark": {
			new: files{frost: "", "seeds/skills/frost/SKILL.md": open},
			want: []string{"the skill tools:frost that only a person can run is gone, and seeds has a new one of that " +
				"name without the mark"},
		},
		"a person-only item that moves with its mark": {
			new: files{frost: "", "seeds/skills/frost/SKILL.md": personOnly},
		},
		"a person-only item that is gone, while another package had one of that name": {
			old: files{"seeds/skills/frost/SKILL.md": open},
			new: files{frost: "", "seeds/skills/frost/SKILL.md": open},
		},
		"a removed item of a rule": {
			new: withoutPruning, settings: rules(named),
			want: []string{`the rule "beds" names tools@garden/skill/pruning, which the new snapshot does not have or offer`},
		},
		"a removed item that a rule turns off": {
			new:      withoutPruning,
			settings: config.Config{Rules: []config.Rule{{Name: "beds", Global: true, Off: []string{named}}}},
			want:     []string{`the rule "beds" names tools@garden/skill/pruning`},
		},
		"a removed item of a role": {
			new:      withoutPruning,
			settings: config.Config{Roles: map[string]config.Role{"limited": {Items: []string{named}}}},
			want:     []string{`the role "limited" names tools@garden/skill/pruning`},
		},
		"a bundle with a new address": {
			old:  files{manifestFile: `{"name":"tools","mcpServers":"https://bundles.example.invalid/one.mcpb"}`},
			new:  files{manifestFile: `{"name":"tools","mcpServers":"https://bundles.example.invalid/two.mcpb"}`},
			want: []string{"tools has an MCP bundle with a new address: https://bundles.example.invalid/two.mcpb"},
		},
		"a bundle with the same address": {
			old: files{manifestFile: `{"name":"tools","mcpServers":"https://bundles.example.invalid/one.mcpb"}`},
			new: files{manifestFile: `{"name":"tools","mcpServers":"https://bundles.example.invalid/one.mcpb"}`},
		},
		"a removed item that no rule names": {new: withoutPruning, settings: rules("seeds@garden/skill/sow")},
		"a removed server that a rule names": {
			old: files{serversFile: declaredServers(stdio)}, settings: rules("tools@garden/server/almanac"),
			want: []string{`the rule "beds" names tools@garden/server/almanac, which the new snapshot does not have or offer`},
		},
		"a server that a rule names and that uses SSE now": {
			old:      files{serversFile: declaredServers(remote)},
			new:      files{serversFile: declaredServers(`{"type":"sse","url":"https://almanac.example.invalid/v1"}`)},
			settings: rules("tools@garden/server/almanac"),
		},
		"a server that a rule names and that stays": {
			old:      files{serversFile: declaredServers(stdio)},
			new:      files{serversFile: declaredServers(stdio)},
			settings: rules("tools@garden/server/almanac"),
		},
		"an item that no snapshot has":   {new: withoutPruning, settings: rules("tools@garden/skill/never")},
		"an item of another marketplace": {new: withoutPruning, settings: rules("tools@other/skill/pruning")},
		"an item that is broken now": {
			new: files{pruning: "---\n- a list\n---\nText.\n"}, settings: rules(named),
			want: []string{"names tools@garden/skill/pruning"},
		},
		"a removed package of a rule": {
			new:      files{marketplaceFile: marketplace("garden", "seeds")},
			settings: config.Config{Rules: []config.Rule{{Name: "beds", Global: true, Packages: []string{"tools@garden"}}}},
			want:     []string{`the rule "beds" names tools@garden, which the new snapshot does not have or offer`},
		},
		"a package of a rule that loses its dependency": {
			old:      files{manifestFile: needs(`"seeds"`)},
			new:      files{manifestFile: needs(`"seeds"`), marketplaceFile: marketplace("garden", "tools")},
			settings: config.Config{Rules: []config.Rule{{Name: "beds", Global: true, Packages: []string{"tools@garden"}}}},
			want:     []string{`the rule "beds" names tools@garden`},
		},
		"a dependency on another marketplace": {
			new:  files{manifestFile: needs(`"soil@other"`)},
			want: []string{"tools has a new dependency on soil@other"},
		},
		"the same dependency on another marketplace": {
			old: files{manifestFile: needs(`"soil@other"`)},
			new: files{manifestFile: needs(`{"name":"soil","marketplace":"other","version":"2"}`)},
		},
		"a dependency on a package that is not there": {
			new:  files{manifestFile: needs(`"soil"`)},
			want: []string{"tools has a new dependency on soil@garden"},
		},
		"a dependency on a package of the snapshot": {new: files{manifestFile: needs(`"seeds"`)}},
		"another name": {
			new:  files{marketplaceFile: marketplace("orchard", "tools", "seeds")},
			want: []string{`the marketplace is named "orchard" now, and not "garden"`},
		},
		"another description": {
			new: files{marketplaceFile: `{"name":"garden","description":"Beds","plugins":[{"name":"tools","source":"./tools"},` +
				`{"name":"seeds","source":"./seeds"}]}`},
		},
		"a configuration that cannot be read": {
			new: files{}, unread: errors.New("broken"),
			want: []string{"config.json cannot be read, so the rules and roles are not known: broken"},
		},
		"a removed hook that a rule names": {
			old: files{hooksFile: hooksOf("PreToolUse", "Bash", `"command":"sh \"${CLAUDE_PLUGIN_ROOT}/guard.sh\""`)},
			new: files{}, settings: rules("tools@garden/hook/guard.sh"),
			want: []string{`the rule "beds" names tools@garden/hook/guard.sh, which the new snapshot does not have or offer`},
		},
		"a required hook that is gone": {
			old: files{hooksFile: guard("Bash", "")}, new: files{}, settings: guarded(),
			want: []string{`the rule "beds" names tools@garden/hook/guard.sh`},
		},
		"a required hook that lost its stored event": {
			old: files{hooksFile: guard("Bash", "")}, new: files{hooksFile: guard("Write", "")}, settings: guarded(),
			want: []string{`the rule "beds" requires tools@garden/hook/guard.sh, which has no hook for PreToolUse Bash`},
		},
		"a required hook that became async": {
			old: files{hooksFile: guard("Bash", "")}, new: files{hooksFile: guard("Bash", `,"async":true`)},
			settings: guarded(),
			want:     []string{"which Beech cannot require in the new snapshot: it is async"},
		},
		"a required hook of a type that Beech cannot run": {
			old: files{hooksFile: guard("Bash", "")},
			new: files{hooksFile: guard("Bash", `,"shell":"powershell"`)}, settings: guarded(),
			want: []string{`cannot require in the new snapshot: "shell": "powershell" is not supported`},
		},
		"a required hook with only another text": {
			old: files{hooksFile: guard("Bash", `,"timeout":5`)}, new: files{hooksFile: guard("Bash", `,"timeout":9`)},
			settings: guarded(),
		},
		"a required hook with only another command": {
			old:      files{hooksFile: guard("Bash", "")},
			new:      files{hooksFile: hooksOf("PreToolUse", "Bash", `"command":"sh \"${CLAUDE_PLUGIN_ROOT}/guard.sh\" --rows"`)},
			settings: guarded(),
		},
		"a required hook that the old snapshot did not have": {
			new: files{hooksFile: guard("Bash", `,"async":true`)}, settings: guarded(),
		},
		"a hook that no rule requires": {
			old: files{hooksFile: guard("Bash", "")}, new: files{hooksFile: guard("Write", `,"async":true`)},
			settings: rules("tools@garden/hook/guard.sh"),
		},
		"two reasons": {
			new:  files{frost: open, manifestFile: options(secret)},
			want: []string{"lost the mark", "new sensitive userConfig value"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := Reasons(parsed(t, test.old), parsed(t, test.new), test.settings, test.unread)
			all := strings.Join(got, "\n")
			if len(got) != len(test.want) {
				t.Errorf("%d reasons, want %d:\n%s", len(got), len(test.want), all)
			}
			for _, want := range test.want {
				if !strings.Contains(all, want) {
					t.Errorf("no %q in:\n%s", want, all)
				}
			}
		})
	}
}

// A new layout must not hide what the old one showed, and the same content in it needs no approval.
func TestReasonsWhenTheLayoutChanges(t *testing.T) {
	const schema = `"$schema":"https://agent-plugins.org/schemas/1.1.0/`
	const manifest, portableServers = "tools/plugin.json", "tools/mcp.json"
	claude := files{
		manifestFile: `{"name":"tools"}`,
		serversFile:  declaredServers(`{"type":"http","url":"https://almanac.example.invalid/mcp"}`),
	}
	portable := func(url string) files {
		return files{
			manifest: `{` + schema + `plugin.schema.json","name":"tools"}`,
			portableServers: `{` + schema + `mcp.schema.json","mcpServers":{"almanac":{"type":"streamable-http","url":"` +
				url + `"}}}`,
		}
	}
	with := func(base files, more files) files {
		result := maps.Clone(base)
		maps.Copy(result, more)
		return result
	}
	same := portable("https://almanac.example.invalid/mcp")
	for name, test := range map[string]struct {
		old, next files
		want      string
	}{
		"the same server":           {claude, same, ""},
		"back to Claude":            {same, claude, ""},
		"another origin":            {claude, portable("https://other.example.invalid/mcp"), "https://other.example.invalid"},
		"a file that was unread":    {with(portable("https://other.example.invalid/mcp"), files{serversFile: claude[serversFile]}), claude, "https://almanac.example.invalid"},
		"a server that was broken":  {portable("http://other.example.invalid/mcp"), portable("https://other.example.invalid/mcp"), "https://other.example.invalid"},
		"a lost mark":               {claude, with(same, files{frost: open}), "lost the mark"},
		"an item that broke":        {claude, with(same, files{frost: "---\ndescription: frost\n"}), "lost the mark"},
		"a manifest that is broken": {claude, with(same, files{manifest: `{` + schema + `plugin.schema.json","name":"No"}`}), "tools"},
	} {
		got := strings.Join(Reasons(parsed(t, test.old), parsed(t, test.next), rules("tools@garden/skill/frost"), nil), "\n")
		if (got == "") != (test.want == "") || !strings.Contains(got, test.want) {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
}

// Nothing in a marketplace can pin a bundle, so a person approves each new content.
func TestNewContentOfABundle(t *testing.T) {
	of := func(sums ...string) store.Snapshot {
		snapshot := store.Snapshot{Marketplace: pkgformat.Marketplace{Name: "m", Packages: []pkgformat.Package{{Name: "a"}}}}
		for _, sum := range sums {
			snapshot.Commits = append(snapshot.Commits,
				store.Commit{Source: "https://x.example.invalid/a.mcpb", Commit: sum, Package: "a", Bundle: true})
		}
		return snapshot
	}
	if got := Reasons(of("one"), of("one"), config.Config{}, nil); len(got) != 0 {
		t.Errorf("the same content: %q", got)
	}
	got := Reasons(of("one"), of("two"), config.Config{}, nil)
	if len(got) != 1 || !strings.Contains(got[0], "a has new content of the MCP bundle https://x.example.invalid/a.mcpb") {
		t.Errorf("%q", got)
	}
}

// The server of a bundle and a language server are new support, so a source that an older Beech approved waits.
func TestServersWithAnOlderApproval(t *testing.T) {
	server := pkgformat.Component{Kind: pkgformat.KindServer, Name: "soil", File: pkgformat.BundlesFolder + "/x/manifest.json"}
	language := pkgformat.Component{Kind: pkgformat.KindLanguage, Name: "loam", File: ".lsp.json"}
	of := func(support int, components ...pkgformat.Component) store.Snapshot {
		market := pkgformat.Marketplace{Name: "m", Packages: []pkgformat.Package{{Name: "a", Components: components}}}
		market.Approve(support)
		return store.Snapshot{Marketplace: market, Support: support}
	}
	if got := supportReasons(of(1), of(1, server)); len(got) != 1 || !strings.Contains(got[0], "soil from a bundle") {
		t.Errorf("%q", got)
	}
	if got := supportReasons(of(1), of(1, language)); len(got) != 1 || !strings.Contains(got[0], "the language server loam") {
		t.Errorf("%q", got)
	}
	if got := supportReasons(of(1, language), of(1, language)); len(got) != 0 {
		t.Errorf("waited before: %q", got)
	}
	if got := supportReasons(of(pkgformat.Support()), of(pkgformat.Support(), server, language)); len(got) != 0 {
		t.Errorf("%q", got)
	}
}

func TestReasonsOfADownload(t *testing.T) {
	market := func(commit, pin string) store.Snapshot {
		return store.Snapshot{Marketplace: pkgformat.Marketplace{Name: "m", Packages: []pkgformat.Package{{Name: "a",
			Origin: &pkgformat.Origin{Kind: pkgformat.KindArchive, Address: "https://a.invalid/a.zip", Commit: commit, SHA: pin}}}}}
	}
	if got := Reasons(market("1", ""), market("2", ""), config.Config{}, nil); len(got) != 1 || !strings.Contains(got[0], "has new content at https://a.invalid/a.zip") {
		t.Errorf("%q", got)
	}
	if got := Reasons(market("1", "1"), market("2", "2"), config.Config{}, nil); len(got) != 0 {
		t.Errorf("a pinned one needs no approval: %q", got)
	}
}
