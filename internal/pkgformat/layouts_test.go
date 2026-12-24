package pkgformat

import (
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

const (
	schema10    = `"$schema":"https://agent-plugins.org/schemas/1.0.0/plugin.schema.json"`
	schema11    = `"$schema":"https://agent-plugins.org/schemas/1.1.0/plugin.schema.json"`
	portable10  = `{` + schema10 + `,"name":"a"}`
	portable11  = `{` + schema11 + `,"name":"a"}`
	oneHook     = `{"hooks":{"Stop":[{"hooks":[]}]}}`
	otherHook   = `{"hooks":{"SessionStart":[{"hooks":[]}]}}`
	thirdHook   = `{"hooks":{"PreToolUse":[{"hooks":[]}]}}`
	portableTop = `{"name":"m","plugins":[{"name":"a","source":"./a"}]}`
)

// one parses a marketplace with the package "a", which has these files.
func one(t *testing.T, files map[string]string) Package {
	t.Helper()
	all := map[string]string{marketplaceFile: portableTop, "a/x": ""}
	for name, content := range files {
		all["a/"+name] = content
	}
	market, err := parseFiles(t, all)
	if err != nil {
		t.Fatal(err)
	}
	return market.Packages[0]
}

func declarationOf(pkg Package, kind, name string) string {
	for _, component := range pkg.Components {
		if component.Kind == kind && component.Name == name {
			return string(component.Declaration)
		}
	}
	return ""
}

// exampleWithout is testdata/example without the manifests and the marketplace file of Claude Code.
func exampleWithout(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := fs.WalkDir(os.DirFS(example), ".", func(name string, found fs.DirEntry, err error) error {
		if err != nil || found.IsDir() || strings.Contains(name, ".claude-plugin/") {
			return err
		}
		files[name] = testrepo.Read(t, example+"/"+name)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestSameItemsInEachLayout(t *testing.T) {
	testrepo.Isolate(t)
	claude, err := Parse(example)
	if err != nil {
		t.Fatal(err)
	}
	const (
		tools = `"version":"1.2.0","description":"Watering, pruning and frost care",` +
			`"author":{"name":"Garden Example"},"license":"MIT"`
		market = `{"name":"garden","interface":{"displayName":"Garden"},` +
			`"metadata":{"description":"Help with a small vegetable garden"},"owner":"Garden Example","plugins":[
			{"name":"tools","source":{"source":"local","path":"./plugins/tools"},"description":"Care for the beds"},
			{"name":"seeds","source":"./plugins/seeds","description":"Sow and harvest"%s}]}`
	)
	// The executable bit is part of an item, so the copies keep it.
	executables := []string{"plugins/tools/bin/rows", "plugins/tools/skills/pruning/scripts/count.sh"}
	for layout, manifests := range map[string]map[string]string{
		layoutCodex: {
			codexMarketplaceFile:                      strings.Replace(market, "%s", "", 1),
			"plugins/tools/.codex-plugin/plugin.json": `{"name":"tools",` + tools + `}`,
			"plugins/seeds/.codex-plugin/plugin.json": `{"name":"seeds","description":"Sow, grow and harvest",` +
				`"dependencies":["tools"]}`,
		},
		LayoutAgentPlugins: {
			// The format has no dependencies, so the marketplace entry gives them.
			codexMarketplaceFile:        strings.Replace(market, "%s", `,"dependencies":["tools"]`, 1),
			"plugins/tools/plugin.json": `{` + schema11 + `,"name":"tools",` + tools + `}`,
			"plugins/seeds/plugin.json": `{` + schema11 + `,"name":"seeds","description":"Sow, grow and harvest"}`,
			"plugins/seeds/mcp.json": `{"$schema":"https://agent-plugins.org/schemas/1.1.0/mcp.schema.json",` +
				`"mcpServers":{"almanac":{"type":"stdio","command":"garden-almanac","args":["--data","${PLUGIN_DATA}"]}}}`,
		},
	} {
		files := exampleWithout(t)
		maps.Copy(files, manifests)
		dir := t.TempDir()
		testrepo.Write(t, dir, files)
		for _, name := range executables {
			if err := os.Chmod(dir+"/"+name, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		got, err := Parse(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got.Name != claude.Name || got.Owner != claude.Owner || got.Description != claude.Description ||
			len(got.Unsupported) != 0 {
			t.Errorf("%s: marketplace %+v", layout, got)
		}
		for i, want := range claude.Packages {
			pkg := got.Packages[i]
			if pkg.Layout != layout || pkg.Unavailable != "" {
				t.Errorf("%s: %s has the layout %q: %s", layout, pkg.Name, pkg.Layout, pkg.Unavailable)
			}
			// The text of the YAML error belongs to the YAML library.
			if g, w := asJSON(t, pkg.Items), asJSON(t, want.Items); g != w {
				t.Errorf("%s: items of %s:\n%s\nwant:\n%s", layout, pkg.Name, g, w)
			}
			want.Items, want.Components, pkg.Items, pkg.Components, pkg.Layout = nil, nil, nil, nil, ""
			if g, w := asJSON(t, pkg), asJSON(t, want); g != w {
				t.Errorf("%s: metadata:\n%s\nwant:\n%s", layout, g, w)
			}
		}
		listed := append(componentNames(got.Packages[0]), componentNames(got.Packages[1])...)
		for _, component := range []string{"program rows", "mcp-server almanac", "hook PreToolUse Bash"} {
			if !slices.Contains(listed, component) {
				t.Errorf("%s: %q is not listed: %q", layout, component, listed)
			}
		}
	}
}

func TestCodexMarketplace(t *testing.T) {
	entries := `{"name":"m","interface":{},"plugins":[
		{"name":"text","source":"./a","category":"c","interface":{},"policy":{"authentication":"ON_USE"}},
		{"name":"local","source":{"source":"local","path":"./a"}},
		{"name":"bare","source":{"source":"local","path":"a"}},
		{"name":"nowhere","source":{"source":"local"}},
		{"name":"url","source":{"source":"url","url":"https://example.invalid/x.git"}},
		{"name":"npm","source":{"source":"npm","package":"x"}},
		{"name":"up","source":{"source":"local","path":"./../a"}},
		{"name":"available","source":"./a","policy":{"installation":"AVAILABLE"}},
		{"name":"default","source":"./a","policy":{"installation":"INSTALLED_BY_DEFAULT"}},
		{"name":"not","source":"./a","policy":{"installation":"NOT_AVAILABLE"}},
		{"name":"odd","source":"./a","policy":"NOT_AVAILABLE"}]}`
	reasons := map[string]string{
		"text": "", "local": "", "available": "", "default": "", "bare": `must start with "./"`,
		"nowhere": `must start with "./"`, "url": `"url" is not supported`, "npm": `"npm" is not supported`,
		"up": "leaves the marketplace", "not": "NOT_AVAILABLE", "odd": "marketplace entry",
	}
	for _, file := range []string{codexMarketplaceFile, marketplaceFile} {
		market, err := parseFiles(t, map[string]string{file: entries, "a/x": ""})
		if err != nil {
			t.Fatal(err)
		}
		if len(market.Packages) != len(reasons) || len(market.Unsupported) != 0 {
			t.Fatalf("%s: %+v", file, market)
		}
		for _, pkg := range market.Packages {
			want := reasons[pkg.Name]
			if (want == "") != (pkg.Unavailable == "") || !strings.Contains(pkg.Unavailable, want) {
				t.Errorf("%s: %s: unavailable %q, want %q", file, pkg.Name, pkg.Unavailable, want)
			}
			if len(pkg.Components) != 0 {
				t.Errorf("%s: %s: %q", file, pkg.Name, componentNames(pkg))
			}
		}
	}

	both, err := parseFiles(t, map[string]string{
		marketplaceFile:      `{"name":"first","plugins":[]}`,
		codexMarketplaceFile: `{"name":"second","plugins":[]}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if both.Name != "first" || len(both.Unsupported) != 1 || both.Unsupported[0].Kind != "unread-file" ||
		both.Unsupported[0].File != codexMarketplaceFile {
		t.Errorf("both files: %+v", both)
	}
	// A file named as the folder of the other marketplace is not a reason to fail.
	if _, err := parseFiles(t, map[string]string{marketplaceFile: `{"name":"m","plugins":[]}`, ".agents": ""}); err != nil {
		t.Error(err)
	}
	if _, err := parseFiles(t, map[string]string{"x": ""}); err == nil || !strings.Contains(err.Error(), marketplaceFile) {
		t.Errorf("no marketplace file: %v", err)
	}
}

func TestWhichFileCounts(t *testing.T) {
	const claude, codex, bare = `{"name":"a"}`, `{"name":"a"}`, `{"name":"a"}`
	for name, test := range map[string]struct {
		files  map[string]string
		layout string
		unread []string
	}{
		"nothing": {nil, layoutClaude, nil},
		"all": {map[string]string{manifestFile: claude, portableFile: portable11, codexManifest: codex},
			layoutClaude, []string{portableFile, codexManifest}},
		"portable and codex": {map[string]string{portableFile: portable11, codexManifest: `{"hooks":[]}`},
			LayoutAgentPlugins, nil},
		"codex": {map[string]string{codexManifest: codex}, layoutCodex, nil},
		"no schema and codex": {map[string]string{portableFile: bare, codexManifest: codex},
			layoutCodex, []string{portableFile}},
		"no schema":     {map[string]string{portableFile: bare}, layoutClaude, []string{portableFile}},
		"other schema":  {map[string]string{portableFile: `{"$schema":"x"}`}, layoutClaude, []string{portableFile}},
		"broken root":   {map[string]string{portableFile: `{`}, layoutClaude, []string{portableFile}},
		"claude, hooks": {map[string]string{rootHooksFile: oneHook}, layoutClaude, []string{rootHooksFile}},
		"claude, hooks named": {map[string]string{manifestFile: `{"hooks":"./hooks.json"}`, rootHooksFile: oneHook},
			layoutClaude, nil},
		"codex, hooks": {map[string]string{codexManifest: codex, rootHooksFile: oneHook},
			layoutCodex, []string{rootHooksFile}},
		"codex, hooks named": {map[string]string{codexManifest: `{"hooks":"./hooks.json"}`, rootHooksFile: oneHook},
			layoutCodex, nil},
		"servers of Claude": {map[string]string{portableFile: portable11, ".mcp.json": `{}`},
			LayoutAgentPlugins, []string{".mcp.json"}},
	} {
		pkg := one(t, test.files)
		var unread []string
		for _, component := range pkg.Components {
			if component.Kind == "unread-file" {
				unread = append(unread, component.File)
			}
		}
		if pkg.Unavailable != "" || pkg.Layout != test.layout || !slices.Equal(unread, test.unread) {
			t.Errorf("%s: layout %q, unread %q, %s", name, pkg.Layout, unread, pkg.Unavailable)
		}
	}
	for _, broken := range []string{manifestFile, codexManifest} {
		if pkg := one(t, map[string]string{broken: `{`}); pkg.Unavailable == "" {
			t.Errorf("a broken %s must make the package unavailable", broken)
		}
	}
}

func TestCodexHooks(t *testing.T) {
	for _, test := range []struct {
		hooks         string // the value of "hooks", or nothing when the manifest has no such key
		codex, claude []string
	}{
		{``, []string{"hook Stop"}, []string{"hook Stop"}},
		{`"./one.json"`, []string{"hook SessionStart"}, []string{"hook Stop", "hook SessionStart"}},
		{`["./one.json","./two.json"]`, []string{"hook SessionStart", "hook PreToolUse"},
			[]string{"hook Stop", "hook SessionStart", "hook PreToolUse"}},
		{`{"PostToolUse":[{}]}`, []string{"hook PostToolUse"}, []string{"hook Stop", "hook PostToolUse"}},
		{`{"description":"d","hooks":{"PostToolUse":[{}]}}`, []string{"hook PostToolUse"},
			[]string{"hook Stop", "hook PostToolUse"}},
		{`[{"hooks":{"PostToolUse":[{}]}},{"UserPromptSubmit":[{}]}]`,
			[]string{"hook PostToolUse", "hook UserPromptSubmit"},
			[]string{"hook Stop", "hook PostToolUse", "hook UserPromptSubmit"}},
		{`[]`, nil, []string{"hook Stop"}},
		{`"./hooks/hooks.json"`, []string{"hook Stop"}, []string{"hook Stop"}},
	} {
		manifest := `{"name":"a"}`
		if test.hooks != "" {
			manifest = `{"name":"a","hooks":` + test.hooks + `}`
		}
		for file, want := range map[string][]string{codexManifest: test.codex, manifestFile: test.claude} {
			got := componentNames(one(t, map[string]string{
				file: manifest, hooksFile: oneHook, "one.json": otherHook, "two.json": thirdHook,
			}))
			if !slices.Equal(got, want) {
				t.Errorf("%s with %q: %q, want %q", file, test.hooks, got, want)
			}
		}
	}
}

func TestCodexSettings(t *testing.T) {
	files := map[string]string{
		"SKILL.md": "root", ".app.json": `{}`, "setup.md": "",
		codexManifest: `{"name":"a","apps":"./.app.json","onboardingSkill":"./setup.md","interface":{},"odd":1}`,
	}
	pkg := one(t, files)
	want := []string{"unknown-key odd", "app apps", "onboarding-skill onboardingSkill"}
	if got := componentNames(pkg); !slices.Equal(got, want) || pkg.Components[1].File != ".app.json" ||
		pkg.Components[1].Digest == "" {
		t.Errorf("%q %+v", got, pkg.Components)
	}
	if len(pkg.Items) != 1 || !slices.Equal(pkg.Items[0].SupportingFiles, []string{".app.json", "setup.md", "x"}) {
		t.Errorf("the manifest of Codex is no supporting file: %+v", pkg.Items)
	}
	// Claude Code does not know these keys.
	files[manifestFile] = files[codexManifest]
	want = []string{"unknown-key apps", "unknown-key interface", "unknown-key odd", "unknown-key onboardingSkill",
		"unread-file " + codexManifest}
	if got := componentNames(one(t, files)); !slices.Equal(got, want) {
		t.Errorf("claude: %q, want %q", got, want)
	}
	bad := one(t, map[string]string{codexManifest: `{"name":"a","apps":"./missing.json"}`})
	if got := componentNames(bad); !slices.Equal(got, []string{`bad-path "./missing.json"`}) {
		t.Errorf("%q", got)
	}
}

func TestPortableManifest(t *testing.T) {
	parsed := func(schema, fields string) Package {
		t.Helper()
		return one(t, map[string]string{portableFile: `{` + schema + `,"name":"a"` + fields + `}`})
	}
	allowed := func(schema, fields string, want bool) {
		t.Helper()
		pkg := one(t, map[string]string{portableFile: `{` + schema + fields + `}`})
		if (pkg.Unavailable == "") != want {
			t.Errorf("%s %s: unavailable %q, want permitted %v", schema, fields, pkg.Unavailable, want)
		}
	}
	texts := []string{"version", "description", "homepage", "repository", "license"}
	later := []string{"displayName", "privacyPolicyUrl", "termsOfServiceUrl"}
	for _, key := range append(slices.Clone(texts), later...) {
		allowed(schema11, `,"name":"a","`+key+`":"v"`, true)
		allowed(schema11, `,"name":"a","`+key+`":1`, false)
		allowed(schema11, `,"name":"a","`+key+`":null`, false)
	}
	for _, key := range texts {
		allowed(schema10, `,"name":"a","`+key+`":"v"`, true)
		allowed(schema10, `,"name":"a","`+key+`":1`, false)
		allowed(schema10, `,"name":"a","`+key+`":null`, false)
	}
	// Version 1.0.0 does not know the later keys, so their type does not count.
	for _, key := range later {
		pkg := parsed(schema10, `,"`+key+`":1`)
		if !slices.Equal(componentNames(pkg), []string{"unknown-key " + key}) || pkg.Unavailable != "" {
			t.Errorf("%s with 1.0.0: %q %s", key, componentNames(pkg), pkg.Unavailable)
		}
	}
	for _, schema := range []string{schema10, schema11} {
		for fields, want := range map[string]bool{
			`,"name":"a","author":{"name":"n","email":"e","url":"u"}`: true,
			`,"name":"a","author":{}`:                                 true,
			`,"name":"a","author":"n"`:                                false,
			`,"name":"a","author":null`:                               false,
			`,"name":"a","author":{"name":1}`:                         false,
			`,"name":"a","author":{"phone":"1"}`:                      false,
			`,"name":"a","keywords":["k"]`:                            true,
			`,"name":"a","keywords":[]`:                               true,
			`,"name":"a","keywords":"k"`:                              false,
			`,"name":"a","keywords":[1]`:                              false,
			`,"name":"a","keywords":null`:                             false,
			`,"name":"a.b-c.9"`:                                       true,
			`,"name":"9"`:                                             true,
			`,"name":"` + strings.Repeat("a", 64) + `"`:               true,
			`,"name":"` + strings.Repeat("a", 65) + `"`:               false,
			`,"name":""`:                                              false,
			`,"name":"A"`:                                             false,
			`,"name":"a_b"`:                                           false,
			`,"name":"-a"`:                                            false,
			`,"name":"a."`:                                            false,
			`,"name":"a--b"`:                                          false,
			`,"name":"a..b"`:                                          false,
			`,"name":"../a"`:                                          false,
			`,"name":1`:                                               false,
			`,"name":null`:                                            false,
			``:                                                        false,
		} {
			allowed(schema, fields, want)
		}
		pkg := parsed(schema, `,"odd":1,"skills":"./other","hooks":"./h.json","mcpServers":{},"dependencies":["b"]`)
		want := []string{"unknown-key dependencies", "unknown-key hooks", "unknown-key mcpServers", "unknown-key odd",
			"unknown-key skills"}
		if !slices.Equal(componentNames(pkg), want) || pkg.Dependencies != nil || pkg.Unavailable != "" {
			t.Errorf("unknown keys: %q %+v %s", componentNames(pkg), pkg.Dependencies, pkg.Unavailable)
		}
	}
	for schema, want := range map[string]string{
		`"$schema":"https://agent-plugins.org/schemas/2.0.0/plugin.schema.json"`: `"2.0.0" is not supported`,
		`"$schema":"https://agent-plugins.org/schemas/"`:                         `"" is not supported`,
		`"$schema":"https://agent-plugins.org/schemas/1.1.0/mcp.schema.json"`:    "not the schema of a manifest",
	} {
		if got := parsed(schema, "").Unavailable; !strings.Contains(got, want) {
			t.Errorf("%s: %q, want %q", schema, got, want)
		}
	}
	for _, extensions := range []string{`1`, `null`, `[]`} {
		old := parsed(schema10, `,"extensions":`+extensions)
		if old.Unavailable != "" || !slices.Equal(componentNames(old), []string{"ignored-key extensions"}) {
			t.Errorf("1.0.0 with %s: %q %s", extensions, componentNames(old), old.Unavailable)
		}
		allowed(schema11, `,"name":"a","extensions":`+extensions, false)
	}
}

func TestOpenAISettings(t *testing.T) {
	const overlay = `{"name":"other","version":"9","description":"o","hooks":"./two.json","apps":"./.app.json",` +
		`"skills":"./more","mcpServers":{},"dependencies":["b"],"odd":1,"keywords":[]}`
	files := func(extensions string, withOverlay bool) map[string]string {
		manifest := portable11
		if extensions != "" {
			manifest = `{` + schema11 + `,"name":"a","extensions":` + extensions + `}`
		}
		result := map[string]string{
			portableFile: manifest, "one.json": otherHook, "two.json": thirdHook, hooksFile: oneHook,
			".app.json": `{}`, "more/s/SKILL.md": "more",
		}
		if withOverlay {
			result[codexManifest] = overlay
		}
		return result
	}
	const openai = `{"com.openai":{"hooks":"./one.json","onboardingSkill":"./SKILL.md","interface":{},"odd":1}}`
	ignored := []string{"ignored-key dependencies", "ignored-key mcpServers", "unknown-key odd", "ignored-key skills",
		"hook PreToolUse", "app apps"}
	for name, test := range map[string]struct {
		extensions string
		overlay    bool
		want       []string
	}{
		"neither": {"", false, []string{"hook Stop"}},
		"inline":  {openai, false, []string{"unknown-key odd", "hook SessionStart", "onboarding-skill onboardingSkill"}},
		"overlay": {"", true, ignored},
		"both": {openai, true, []string{"unknown-key odd", "unread-file " + codexManifest, "hook SessionStart",
			"onboarding-skill onboardingSkill"}},
		"other namespaces": {`{"com.example":{"x":1},"com.openai":{}}`, false,
			[]string{"extension com.example", "hook Stop"}},
		"no object": {`{"com.openai":true}`, true, append([]string{"extension com.openai"}, ignored...)},
	} {
		pkg := one(t, files(test.extensions, test.overlay))
		if got := componentNames(pkg); !slices.Equal(got, test.want) {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
		if len(pkg.Items) != 0 || pkg.Version == "9" || pkg.Description != "" || pkg.Dependencies != nil {
			t.Errorf("%s: the overlay must give no metadata and no items: %+v", name, pkg)
		}
	}
	// The file of a declaration is the one that holds it.
	for extensions, want := range map[string]string{
		`{"com.openai":{"onboardingSkill":"./SKILL.md"}}`: portableFile,
		"": codexManifest,
	} {
		found := files(extensions, false)
		if extensions == "" {
			found[codexManifest] = `{"onboardingSkill":"./SKILL.md"}`
		}
		for _, component := range one(t, found).Components {
			if component.Kind == "onboarding-skill" && component.File != want {
				t.Errorf("%q: %q", want, component.File)
			}
		}
	}
	broken := files("", false)
	broken[codexManifest] = `{`
	pkg := one(t, broken)
	if pkg.Unavailable != "" || !slices.Equal(componentNames(pkg), []string{"broken-file " + codexManifest, "hook Stop"}) {
		t.Errorf("broken overlay: %q %s", componentNames(pkg), pkg.Unavailable)
	}

	market, err := parseFiles(t, map[string]string{
		marketplaceFile: `{"name":"m","plugins":[{"name":"a","source":"./a","version":"2","description":"d",` +
			`"dependencies":["b"],"skills":"./more","commands":[],"agents":[],"hooks":{},"mcpServers":{},"odd":1}]}`,
		"a/plugin.json": portable11, "a/more/s/SKILL.md": "more", "a/commands/c.md": "command",
	})
	if err != nil {
		t.Fatal(err)
	}
	pkg = market.Packages[0]
	want := []string{"ignored-key agents", "ignored-key commands", "ignored-key hooks", "ignored-key mcpServers",
		"unknown-key odd", "ignored-key skills"}
	if !slices.Equal(componentNames(pkg), want) || !slices.Equal(itemNames(pkg), []string{"command c"}) ||
		pkg.Version != "2" || pkg.Description != "d" || len(pkg.Dependencies) != 1 {
		t.Errorf("entry: %q %q %+v", componentNames(pkg), itemNames(pkg), pkg)
	}
}

func servers(version, list string) string {
	return `{"$schema":"https://agent-plugins.org/schemas/` + version + `/mcp.schema.json","mcpServers":` + list + `}`
}

func TestPortableServerFile(t *testing.T) {
	parsed := func(manifest, file string) Package {
		t.Helper()
		return one(t, map[string]string{portableFile: manifest, serversFile: file})
	}
	const list = `{"s":{"type":"stdio","command":"c"}}`
	good := parsed(portable11, servers("1.1.0", list))
	if !slices.Equal(componentNames(good), []string{"mcp-server s"}) || good.Components[0].File != serversFile {
		t.Errorf("%+v", good.Components)
	}
	if empty := parsed(portable10, servers("1.0.0", `{}`)); len(empty.Components) != 0 {
		t.Errorf("an empty list is permitted: %q", componentNames(empty))
	}
	for name, file := range map[string]string{
		"another version": servers("1.0.0", list),
		"an extra key":    strings.Replace(servers("1.1.0", list), `{"$schema"`, `{"x":1,"$schema"`, 1),
		"no schema":       `{"mcpServers":` + list + `}`,
		"no servers":      `{"$schema":"https://agent-plugins.org/schemas/1.1.0/mcp.schema.json"}`,
		"a list":          servers("1.1.0", `[]`),
		"broken JSON":     `{`,
	} {
		pkg := parsed(portable11, file)
		if !slices.Equal(componentNames(pkg), []string{"broken-file " + serversFile}) || pkg.Unavailable != "" ||
			declarationOf(pkg, "broken-file", serversFile) == "" {
			t.Errorf("%s: %q %s", name, componentNames(pkg), pkg.Unavailable)
		}
	}
	folder := one(t, map[string]string{portableFile: portable11, serversFile + "/x": ""})
	if !slices.Equal(componentNames(folder), []string{"broken-file " + serversFile}) {
		t.Errorf("a folder: %q", componentNames(folder))
	}
}

func TestPortableServers(t *testing.T) {
	stdio := func(fields string) string { return `{"type":"stdio",` + fields + `}` }
	command := func(value string) string { return stdio(`"command":` + value) }
	with := func(fields string) string { return stdio(`"command":"c",` + fields) }
	remote := func(fields string) string { return `{"type":"streamable-http",` + fields + `}` }
	url := func(value string) string { return remote(`"url":"` + value + `"`) }
	headers := func(value string) string { return remote(`"url":"https://example.invalid","headers":` + value) }
	for _, test := range []struct{ version, good, bad string }{
		{"1.1.0", command(`"node"`), `[]`},
		{"1.1.0", command(`"node"`), `{"command":"node"}`},
		{"1.1.0", command(`"node"`), `{"type":"http","url":"https://example.invalid"}`},
		{"1.1.0", command(`"node"`), `{"type":"stdio"}`},
		{"1.1.0", command(`"node"`), with(`"url":"https://example.invalid"`)},
		{"1.1.0", command(`"node"`), with(`"odd":1`)},
		{"1.1.0", command(`"./bin/x y"`), command(`"bin/x"`)},
		{"1.1.0", command(`"./bin/x"`), command(`"/usr/bin/x"`)},
		{"1.1.0", command(`"./bin/x"`), command(`"./../x"`)},
		{"1.1.0", command(`"./bin/x"`), command(`"./bin/../../x"`)},
		{"1.1.0", command(`"x"`), command(`"a b"`)},
		{"1.1.0", command(`"x"`), command(`"a\\b"`)},
		{"1.1.0", command(`"x"`), command(`".."`)},
		{"1.1.0", command(`"x"`), command(`""`)},
		{"1.1.0", command(`"x"`), command(`null`)},
		{"1.1.0", with(`"args":["a"]`), with(`"args":"a"`)},
		{"1.1.0", with(`"args":[]`), with(`"args":[1]`)},
		{"1.1.0", with(`"env":{"A":"b"}`), with(`"env":{"A":1}`)},
		{"1.1.0", with(`"env":{"plugin_root":"b"}`), with(`"env":{"PLUGIN_ROOT":"b"}`)},
		{"1.1.0", with(`"env":{}`), with(`"env":{"PLUGIN_DATA":"b"}`)},
		{"1.1.0", with(`"env":{}`), with(`"env":null`)},
		{"1.1.0", with(`"cwd":"./"`), with(`"cwd":"data"`)},
		{"1.1.0", with(`"cwd":"./data"`), with(`"cwd":"./../data"`)},
		{"1.1.0", with(`"cwd":"${PLUGIN_ROOT}"`), with(`"cwd":"${PLUGIN_ROOT}x"`)},
		{"1.1.0", with(`"cwd":"${PLUGIN_ROOT}/a"`), with(`"cwd":"${PLUGIN_ROOT}/../a"`)},
		{"1.1.0", with(`"cwd":"${PLUGIN_DATA}"`), with(`"cwd":"${PLUGIN_DATA}x"`)},
		{"1.1.0", with(`"cwd":"${PLUGIN_DATA}/a"`), with(`"cwd":"${PLUGIN_DATA}/a/../.."`)},
		{"1.1.0", with(`"cwd":"./a"`), with(`"cwd":"${HOME}"`)},
		{"1.1.0", with(`"extensions":{"com.example":{}}`), with(`"extensions":{"com.example":1}`)},
		{"1.0.0", with(`"extensions":{"com.example":{}}`), with(`"extensions":{"com.example":1}`)},
		{"1.1.0", url("https://example.invalid/v1?a=b"), url("http://example.invalid")},
		{"1.1.0", url("http://localhost:8000/x"), url("http://localhost.example.invalid")},
		{"1.1.0", url("http://127.0.0.2"), url("http://10.0.0.1")},
		{"1.1.0", url("http://[::1]:1"), url("ftp://localhost")},
		{"1.1.0", url("https://example.invalid"), url("https://user@example.invalid")},
		{"1.1.0", url("https://example.invalid"), url("https://example.invalid/#")},
		{"1.1.0", url("https://example.invalid"), url("/v1")},
		{"1.1.0", url("https://example.invalid"), url("https://")},
		{"1.1.0", url("https://example.invalid"), url("https:example.invalid")},
		{"1.1.0", url("https://example.invalid"), `{"type":"sse"}`},
		{"1.1.0", url("https://example.invalid"), remote(`"url":"https://example.invalid","command":"c"`)},
		{"1.1.0", headers(`{"X-Bed":"a b\tc"}`), headers(`{"X Bed":"a"}`)},
		{"1.1.0", headers(`{}`), headers(`{"":"a"}`)},
		{"1.1.0", headers(`{"X-Bed":""}`), headers(`{"X-Bed":"a\r\nb"}`)},
		{"1.1.0", headers(`{"X-Bed":"a"}`), headers(`{"X-Bed":1}`)},
		{"1.1.0", headers(`{"X-Bed":"a","X-Row":"b"}`), headers(`{"X-Bed":"a","x-bed":"b"}`)},
	} {
		manifest := portable11
		if test.version == "1.0.0" {
			manifest = portable10
		}
		pkg := one(t, map[string]string{
			portableFile: manifest, serversFile: servers(test.version, `{"bad":`+test.bad+`,"good":`+test.good+`}`),
		})
		want := []string{"broken-server bad", "mcp-server good"}
		if got := componentNames(pkg); !slices.Equal(got, want) || declarationOf(pkg, "broken-server", "bad") == "" {
			t.Errorf("good %s, bad %s: %q %s %s", test.good, test.bad, got,
				declarationOf(pkg, "broken-server", "good"), declarationOf(pkg, "broken-server", "bad"))
		}
	}
	secret := one(t, map[string]string{
		portableFile: portable11,
		serversFile:  servers("1.1.0", `{"s":`+url("https://user:hunter2@example.invalid")+`}`),
	})
	if reason := declarationOf(secret, "broken-server", "s"); reason == "" || strings.Contains(reason, "hunter2") {
		t.Errorf("the reason must not repeat a password: %q", reason)
	}
}

// A link that leaves the package is refused by the store, and the parser refuses a path through one too.
func TestPortablePathThroughALink(t *testing.T) {
	testrepo.Isolate(t)
	dir := t.TempDir()
	testrepo.Write(t, dir, map[string]string{
		marketplaceFile: portableTop, "a/plugin.json": portable11, "a/bin/x": "", "outside": "",
		"a/mcp.json": servers("1.1.0", `{"out":{"type":"stdio","command":"./out"},`+
			`"in":{"type":"stdio","command":"./in"}}`),
	})
	for link, target := range map[string]string{"a/out": "../outside", "a/in": "bin/x"} {
		if err := os.Symlink(target, dir+"/"+link); err != nil {
			t.Fatal(err)
		}
	}
	market, err := Parse(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"mcp-server in", "broken-server out", "program x"}
	if got := componentNames(market.Packages[0]); !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestPortableHooks(t *testing.T) {
	hooks := func(version, list string) string {
		return `{"$schema":"https://agent-plugins.org/schemas/` + version + `/hooks.schema.json","hooks":` + list + `}`
	}
	parsed := func(manifest, file string) Package {
		t.Helper()
		return one(t, map[string]string{portableFile: manifest, rootHooksFile: file})
	}
	const good = `{"command":"./x","args":["${PLUGIN_ROOT}"],"extensions":{"com.example":{}}}`
	all := `{"SessionStart":[` + good + `],"UserPromptSubmit":[{"command":"c"}],"PreToolUse":[` + good + `],` +
		`"PostToolUse":[` + good + `],"Stop":[` + good + `,{"command":"c"}]}`
	want := []string{"portable-hook PostToolUse", "portable-hook PreToolUse", "portable-hook SessionStart",
		"portable-hook Stop", "portable-hook Stop", "portable-hook UserPromptSubmit"}
	if pkg := parsed(portable11, hooks("1.1.0", all)); !slices.Equal(componentNames(pkg), want) {
		t.Errorf("%q", componentNames(pkg))
	}
	if pkg := parsed(portable11, hooks("1.1.0", `{}`)); len(pkg.Components) != 0 {
		t.Errorf("an empty object is permitted: %q", componentNames(pkg))
	}
	for name, file := range map[string]string{
		"another version": hooks("1.0.0", `{}`),
		"an extra key":    strings.Replace(hooks("1.1.0", `{}`), `{"$schema"`, `{"x":1,"$schema"`, 1),
		"no hooks":        `{"$schema":"https://agent-plugins.org/schemas/1.1.0/hooks.schema.json"}`,
		"broken JSON":     `{`,
		"a Claude file":   oneHook,
	} {
		pkg := parsed(portable11, file)
		if !slices.Equal(componentNames(pkg), []string{"broken-file " + rootHooksFile}) || pkg.Unavailable != "" {
			t.Errorf("%s: %q %s", name, componentNames(pkg), pkg.Unavailable)
		}
	}
	for _, bad := range []string{
		`"Stop":[]`, `"Stop":{}`, `"Stop":null`, `"Notification":[{"command":"c"}]`,
		`"Stop":[{}]`, `"Stop":["c"]`, `"Stop":[{"command":"a b"}]`, `"Stop":[{"command":"./../x"}]`,
		`"Stop":[{"command":"c","args":"a"}]`, `"Stop":[{"command":"c","env":{}}]`,
		`"Stop":[{"command":"c","extensions":[]}]`,
	} {
		pkg := parsed(portable11, hooks("1.1.0", `{`+bad+`,"SessionStart":[{"command":"c"}]}`))
		got := componentNames(pkg)
		slices.Sort(got)
		if len(got) != 2 || !strings.HasPrefix(got[0], "broken-hook ") || got[1] != "portable-hook SessionStart" {
			t.Errorf("%s: %q", bad, got)
		}
	}
	// Version 1.0.0 has no hooks, so only OpenAI settings can name the file, as a file of Codex.
	old := parsed(portable10, hooks("1.0.0", `{}`))
	if !slices.Equal(componentNames(old), []string{"unread-file " + rootHooksFile}) {
		t.Errorf("1.0.0: %q", componentNames(old))
	}
	for version, want := range map[string][]string{
		"1.0.0": {"hook Stop"},
		"1.1.0": {"broken-file " + rootHooksFile},
	} {
		manifest := `{"$schema":"https://agent-plugins.org/schemas/` + version + `/plugin.schema.json","name":"a",` +
			`"extensions":{"com.openai":{"hooks":"./hooks.json"}}}`
		if got := componentNames(parsed(manifest, oneHook)); !slices.Equal(got, want) {
			t.Errorf("%s with a named root file: %q, want %q", version, got, want)
		}
	}
}
