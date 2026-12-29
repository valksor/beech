package pkgformat

import (
	"os"
	"strings"
	"testing"
)

// opened is a package with one bundle, whose files the store has put into place.
func opened(t *testing.T, manifest string) Package {
	t.Helper()
	return only(t, map[string]string{
		".claude-plugin/marketplace.json":                  `{"name":"m","plugins":[{"name":"a","source":"./"}]}`,
		".claude-plugin/plugin.json":                       `{"name":"a","mcpServers":["./beds.mcpb"]}`,
		BundleFolder("./beds.mcpb") + "/" + BundleManifest: manifest,
	})
}

func TestBundleServer(t *testing.T) {
	pkg := opened(t, `{"manifest_version":"0.3","name":"soil-beds","server":{"type":"node","entry_point":"x.js","mcp_config":{
		"command":"node","args":["${__dirname}${/}x.js","${user_config.api-key}"],"env":{"A":"1","KEEP":"${DOCUMENTS}"},
		"platform_overrides":{"`+bundlePlatform()+`":{"env":{"A":"2"}},"other":{"command":"no"}}}},
		"user_config":{"api-key":{"type":"string","sensitive":true,"required":true}},"tools":[{"name":"dig"}]}`)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	folder := BundleFolder("./beds.mcpb")
	var server, option Component
	for _, component := range pkg.Components {
		switch component.Kind {
		case KindServer:
			server = component
		case KindOption:
			option = component
		default:
			t.Errorf("%+v", component)
		}
	}
	want := `{"args":["${CLAUDE_PLUGIN_ROOT}/` + folder + `/x.js","${user_config.soil_beds__api_key}"],"command":"node",` +
		`"env":{"A":"2","KEEP":"` + home + `/Documents"},"type":"stdio"}`
	if string(server.Declaration) != want || server.Name != "soil-beds" || server.File != folder+"/"+BundleManifest {
		t.Errorf("%+v\n%s", server, server.Declaration)
	}
	options := Options(pkg)
	if option.Name != "soil_beds__api_key" || len(options) != 1 || !options[0].Sensitive || options[0].Broken != "" {
		t.Errorf("%+v %+v", option, options)
	}

	market := Marketplace{Name: "m", Packages: []Package{pkg}}
	for support, waits := range map[int]bool{Since[bundles] - 1: true, Since[bundles]: false} {
		market.Approve(support)
		for _, component := range pkg.Components {
			if component.Waits != (waits && component.Kind == KindServer) {
				t.Errorf("support %d: %+v", support, component)
			}
		}
	}
}

func TestBundleWithADigitInFront(t *testing.T) {
	options := Options(opened(t, `{"name":"1soil","server":{"type":"node","mcp_config":{"command":"node","args":["${user_config.key}"]}},
		"user_config":{"key":{"type":"string"}}}`))
	if len(options) != 1 || options[0].Key != "_1soil__key" || options[0].Broken != "" {
		t.Errorf("%+v", options)
	}
}

func TestProgramOfABundle(t *testing.T) {
	for entry, want := range map[string]string{"bin/x": "bin/x", "./x": "x", "../other/x": "", "/bin/sh": "", "a/../../x": ""} {
		if got := BundleProgram([]byte(`{"server":{"type":"binary","entry_point":"` + entry + `"}}`)); got != want {
			t.Errorf("%s: %q", entry, got)
		}
	}
}

func TestLanguageServersNeedAnApproval(t *testing.T) {
	market := Marketplace{Name: "m", Packages: []Package{{Components: []Component{{Kind: KindLanguage, Name: "soil"}}}}}
	for support, waits := range map[int]bool{Since[languages] - 1: true, Since[languages]: false} {
		market.Approve(support)
		if got := market.Packages[0].Components[0].Waits; got != waits {
			t.Errorf("support %d: %t", support, got)
		}
	}
}

func TestBundlesThatGiveNoServer(t *testing.T) {
	config := `"server":{"type":"node","mcp_config":{"command":"node"}}`
	for name, test := range map[string]struct{ manifest, want string }{
		"no JSON":        {`{`, BundleManifest},
		"a bad name":     {`{"name":"../x",` + config + `}`, "no server can have"},
		"other platform": {`{"name":"x",` + config + `,"compatibility":{"platforms":["beos"]}}`, "only for beos"},
		"no config":      {`{"name":"x","server":{"type":"uv"}}`, `type "uv"`},
		"no command":     {`{"name":"x","server":{"type":"node","mcp_config":{}}}`, "no command"},
		"a bad config":   {`{"name":"x","server":{"mcp_config":{"args":"y"}}}`, "manifest of the bundle"},
	} {
		pkg := opened(t, test.manifest)
		if len(pkg.Components) != 1 || pkg.Components[0].Kind != KindBundle || pkg.Components[0].UntriedBundle() ||
			!strings.Contains(string(pkg.Components[0].Declaration), strings.ReplaceAll(test.want, `"`, `\"`)) {
			t.Errorf("%s: %+v", name, pkg.Components)
		}
	}
	closed := only(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"m","plugins":[{"name":"a","source":"./"}]}`,
		".claude-plugin/plugin.json":      `{"name":"a","mcpServers":"./beds.dxt"}`,
	})
	if len(closed.Components) != 1 || !closed.Components[0].UntriedBundle() {
		t.Errorf("without the files: %+v", closed.Components)
	}
}
