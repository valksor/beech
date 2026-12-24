package servers

import (
	"encoding/json/jsontext"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/testrepo"
)

const (
	claude = ""
	codex  = "codex"
	agent  = pkgformat.LayoutAgentPlugins
)

func declare(name, declaration string) pkgformat.Component {
	return pkgformat.Component{Kind: "mcp-server", Name: name, Declaration: jsontext.Value(declaration)}
}

func definition(t *testing.T, layout, declaration string) Definition {
	t.Helper()
	d, err := Read(declare("weather", declaration), layout)
	if err != nil {
		t.Fatalf("%s: %v", declaration, err)
	}
	return d
}

func values(known map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, ok := known[name]
		return value, ok
	}
}

func folders(t *testing.T) Folders {
	t.Helper()
	dir := testrepo.Dir(t)
	result := Folders{
		Root: filepath.Join(dir, "package"), Data: filepath.Join(dir, "data"), Project: filepath.Join(dir, "project"),
	}
	for _, folder := range []string{result.Root, result.Project} {
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return result
}

func TestTransport(t *testing.T) {
	for declaration, want := range map[string]string{
		`{"command":"almanac"}`:                                           Stdio,
		`{"type":"stdio","command":"almanac"}`:                            Stdio,
		`{"url":"https://weather.example.invalid"}`:                       HTTP,
		`{"type":"http","url":"https://weather.example.invalid"}`:         HTTP,
		`{"type":"streamable-http","url":"https://w.example.invalid"}`:    HTTP,
		`{"type":"sse","url":"https://weather.example.invalid/messages"}`: SSE,
	} {
		for _, layout := range []string{claude, codex, agent} {
			if d := definition(t, layout, declaration); d.Transport != want || len(d.Unread) != 0 {
				t.Errorf("%q %s: %+v", layout, declaration, d)
			}
		}
	}
	for declaration, reason := range map[string]string{
		`{}`:                                `no "command" and no "url"`,
		`{"args":[]}`:                       `no "command" and no "url"`,
		`{"command":"a","url":"https://b"}`: `both "command" and "url"`,
		`{"type":"stdio","command":"a","url":"https://b"}`: `both "command" and "url"`,
		`{"type":"stdio","url":"https://b"}`:               `needs a "command"`,
		`{"type":"http","command":"a"}`:                    `needs a "url"`,
		`{"type":"sse"}`:                                   `needs a "url"`,
		`{"type":"ws","url":"wss://b"}`:                    `"ws" is not supported`,
		`{"type":"","command":"a"}`:                        `"" is not supported`,
		`{"type":7,"command":"a"}`:                         `"type"`,
		`{"command":""}`:                                   `"command" is empty`,
		`{"command":null}`:                                 `"command" is null`,
		`{"url":""}`:                                       `"url" is empty`,
		`{"command":"a","args":"b"}`:                       `"args"`,
		`{"command":"a","env":{"B":1}}`:                    `"env"`,
		`[]`:                                               "not an object",
		`null`:                                             "not an object",
	} {
		_, err := Read(declare("weather", declaration), claude)
		if err == nil || !strings.Contains(err.Error(), reason) || !strings.Contains(err.Error(), `"weather"`) {
			t.Errorf("%s: %v, want %q", declaration, err, reason)
		}
	}
	if _, err := Read(declare("", `{"command":"a"}`), claude); err == nil {
		t.Error("a server without a name must be refused")
	}
}

func TestCodexKeys(t *testing.T) {
	const stdio = `{"command":"almanac","env":{"ZONE":"6"},"env_vars":["SOIL",{"name":"RAIN"},"ZONE"],
		"startup_timeout_sec":2.5,"tool_timeout_sec":30,"enabled_tools":["sow"],"disabled_tools":["burn"]}`
	const remote = `{"url":"https://w.example.invalid","headers":{"X-Bed":"one"},"http_headers":{"X-Row":"${ROW}"},
		"bearer_token_env_var":"TOKEN","env_http_headers":{"X-Key":"KEY"},"headersHelper":"./headers.sh"}`
	for _, layout := range []string{claude, codex} {
		d := definition(t, layout, stdio)
		if !slices.Equal(d.EnvVariables, []string{"SOIL", "RAIN", "ZONE"}) || d.StartupTimeout != 2500*time.Millisecond ||
			d.ToolTimeout != 30*time.Second || !slices.Equal(d.EnabledTools, []string{"sow"}) ||
			!slices.Equal(d.DisabledTools, []string{"burn"}) || len(d.Unread) != 0 {
			t.Errorf("%q: %+v", layout, d)
		}
		// "ZONE" has a declared value, so no one has to store it.
		if !slices.Equal(d.Variables, []string{"RAIN", "SOIL"}) {
			t.Errorf("%q: variables %q", layout, d.Variables)
		}
		filled, err := d.Fill(folders(t), values(map[string]string{"SOIL": "loam", "RAIN": "wet", "ZONE": "9"}))
		want := map[string]string{"ZONE": "6", "SOIL": "loam", "RAIN": "wet"}
		if err != nil || !reflect.DeepEqual(filled.Env, want) {
			t.Errorf("%q: %v %v", layout, err, filled.Env)
		}
		filled, err = d.Fill(folders(t), values(map[string]string{"SOIL": ""}))
		if want = map[string]string{"ZONE": "6", "SOIL": ""}; err != nil || !reflect.DeepEqual(filled.Env, want) {
			t.Errorf("%q: %v %v", layout, err, filled.Env)
		}

		d = definition(t, layout, remote)
		if !slices.Equal(d.Variables, []string{"KEY", "ROW", "TOKEN"}) || d.HeadersHelper != "./headers.sh" {
			t.Errorf("%q: %+v", layout, d)
		}
		filled, err = d.Fill(folders(t), values(map[string]string{"KEY": "k", "ROW": "r", "TOKEN": "t"}))
		want = map[string]string{"X-Bed": "one", "X-Row": "r", "X-Key": "k", "Authorization": "Bearer t"}
		if err != nil || !reflect.DeepEqual(filled.Headers, want) {
			t.Errorf("%q: %v %v", layout, err, filled.Headers)
		}
		if _, err := d.Fill(folders(t), values(nil)); err == nil || !strings.HasSuffix(err.Error(), "for ROW, TOKEN") {
			t.Errorf("%q: %v", layout, err)
		}
		// A listed variable without a value is left out.
		filled, err = d.Fill(folders(t), values(map[string]string{"ROW": "r", "TOKEN": "t"}))
		if _, ok := filled.Headers["X-Key"]; err != nil || ok {
			t.Errorf("%q: %v %v", layout, err, filled.Headers)
		}
	}

	// The Agent Plugins format has none of them.
	for declaration, unread := range map[string][]string{
		stdio:  {"disabled_tools", "enabled_tools", "env_vars", "startup_timeout_sec", "tool_timeout_sec"},
		remote: {"bearer_token_env_var", "env_http_headers", "headersHelper", "http_headers"},
	} {
		if d := definition(t, agent, declaration); !slices.Equal(d.Unread, unread) || len(d.Variables) != 0 {
			t.Errorf("%s: %+v", declaration, d)
		}
	}

	for declaration, reason := range map[string]string{
		`{"command":"a","env_vars":[{}]}`:                                        "no name",
		`{"command":"a","env_vars":[""]}`:                                        "no name",
		`{"command":"a","env_vars":[7]}`:                                         `"env_vars"`,
		`{"command":"a","startup_timeout_sec":0}`:                                "above 0",
		`{"command":"a","tool_timeout_sec":-1}`:                                  "above 0",
		`{"command":"a","tool_timeout_sec":1e30}`:                                "above 0",
		`{"command":"a","tool_timeout_sec":"1"}`:                                 `"tool_timeout_sec"`,
		`{"url":"u","headers":{"A":"1"},"http_headers":{"a":"2"}}`:               "set twice",
		`{"url":"u","headers":{"authorization":"1"},"bearer_token_env_var":"T"}`: "set twice",
		`{"url":"u","http_headers":{"X":"1"},"env_http_headers":{"x":"T"}}`:      "set twice",
	} {
		if _, err := Read(declare("weather", declaration), codex); err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("%s: %v, want %q", declaration, err, reason)
		}
	}
}

func TestUnreadKeys(t *testing.T) {
	d := definition(t, claude, `{"url":"https://w.example.invalid","oauth":{},"scopes":[],"args":["a"],"cwd":"x"}`)
	if !slices.Equal(d.Unread, []string{"args", "cwd"}) || d.Args != nil || d.Dir != "" {
		t.Errorf("%+v", d)
	}
	d = definition(t, claude, `{"command":"a","headers":{},"headersHelper":"h","timeout":5}`)
	if !slices.Equal(d.Unread, []string{"headers", "headersHelper", "timeout"}) || !d.ReadsUndeclared() {
		t.Errorf("%+v", d)
	}
	if definition(t, claude, `{"url":"u"}`).ReadsUndeclared() ||
		!definition(t, claude, `{"url":"u","headersHelper":"h"}`).ReadsUndeclared() {
		t.Error("only a headersHelper lets an http server read other variables")
	}
}

func TestFill(t *testing.T) {
	dirs := folders(t)
	d := definition(t, claude, `{"command":"${TOOL}","args":["${A}","${B:-${C:-${D}-x}}","a${E:-}b","$F ${ ${} ${G:x}",
		"${CLAUDE_PLUGIN_ROOT} ${PLUGIN_ROOT} ${CLAUDE_PLUGIN_DATA} ${PLUGIN_DATA} ${CLAUDE_PROJECT_DIR}"],
		"env":{"H":"${H:-fallback}"}}`)
	if !slices.Equal(d.Variables, []string{"A", "B", "C", "D", "E", "H", "TOOL"}) {
		t.Errorf("variables %q", d.Variables)
	}
	kept := []string{"$F ${ ${} ${G:x}", strings.Join([]string{dirs.Root, dirs.Root, dirs.Data, dirs.Data, dirs.Project}, " ")}
	for _, test := range []struct {
		known map[string]string
		want  []string
		h     string
	}{
		// A value is never read again, also one that looks like a variable.
		{map[string]string{"TOOL": "t", "A": "${D}", "D": "d"}, []string{"${D}", "d-x", "ab"}, "fallback"},
		{map[string]string{"TOOL": "t", "A": "", "B": "b", "E": "e", "H": "h"}, []string{"", "b", "aeb"}, "h"},
		{map[string]string{"TOOL": "t", "A": "1", "C": "c"}, []string{"1", "c", "ab"}, "fallback"},
	} {
		filled, err := d.Fill(dirs, values(test.known))
		if err != nil || filled.Command != "t" || !slices.Equal(filled.Args, append(test.want, kept...)) ||
			filled.Env["H"] != test.h {
			t.Errorf("%v: %v %q %q", test.known, err, filled.Args, filled.Env["H"])
		}
	}
	filled, err := d.Fill(dirs, values(map[string]string{"A": "secret-value"}))
	if err == nil || err.Error() != "no value is stored for D, TOOL" || filled.Command != "" || filled.Args != nil {
		t.Errorf("two missing names, and nothing with a gap: %v %+v", err, filled)
	}
	// The definition stays as declared.
	if d.Command != "${TOOL}" || d.Args[0] != "${A}" || d.Env["H"] != "${H:-fallback}" {
		t.Errorf("%+v", d)
	}
	if got := d.Missing(func(name string) bool { return name == "A" || name == "D" }); !slices.Equal(got, []string{"TOOL"}) {
		t.Errorf("missing %q", got)
	}

	// A userConfig option is not a value that a person stores as a variable.
	option := definition(t, claude, `{"command":"a","env":{"B":"${C:-${user_config.zone}}","D":"${user_config.bed}"}}`)
	if !slices.Equal(option.Options, []string{"bed", "zone"}) || !slices.Equal(option.Variables, []string{"C"}) ||
		len(option.Missing(func(string) bool { return true })) != 0 {
		t.Errorf("%q %q", option.Options, option.Variables)
	}
	filled, err = option.Fill(dirs, values(map[string]string{"user_config.zone": "north", "user_config.bed": ""}))
	if err != nil || filled.Env["B"] != "north" || filled.Env["D"] != "" {
		t.Errorf("%v %+v", err, filled.Env)
	}
	helper := declare("weather", `{"type":"http","url":"https://w.invalid","headersHelper":"echo ${user_config.zone}"}`)
	if _, err := Read(helper, claude); err == nil || !strings.Contains(err.Error(), "CLAUDE_PLUGIN_OPTION_") {
		t.Errorf("%v", err)
	}
}

func TestFillAgentPlugins(t *testing.T) {
	dirs := folders(t)
	d := definition(t, agent, `{"type":"stdio","command":"./run ${PLUGIN_ROOT}","cwd":"${PLUGIN_DATA}/beds",
		"args":["${TOKEN} ${PLUGIN_ROOT}","${CLAUDE_PLUGIN_ROOT} ${PLUGIN_DATA:-x}"],
		"env":{"A":"${PLUGIN_DATA} ${user_config.zone}"}}`)
	if len(d.Variables) != 0 || len(d.Missing(func(string) bool { return false })) != 0 {
		t.Errorf("%q", d.Variables)
	}
	filled, err := d.Fill(dirs, values(map[string]string{"TOKEN": "secret-value"}))
	want := []string{"${TOKEN} " + dirs.Root, "${CLAUDE_PLUGIN_ROOT} ${PLUGIN_DATA:-x}"}
	if err != nil || filled.Command != "./run ${PLUGIN_ROOT}" || !slices.Equal(filled.Args, want) ||
		filled.Env["A"] != dirs.Data+" ${user_config.zone}" || filled.Dir != filepath.Join(dirs.Data, "beds") {
		t.Errorf("%v %+v", err, filled)
	}
	remote := definition(t, agent,
		`{"type":"streamable-http","url":"https://w.example.invalid/${TOKEN}","headers":{"A":"${TOKEN}"}}`)
	got, err := remote.Fill(dirs, values(map[string]string{"TOKEN": "secret-value"}))
	if err != nil || got.URL != remote.URL || got.Headers["A"] != "${TOKEN}" {
		t.Errorf("%v %+v", err, got)
	}
}

func TestFillURL(t *testing.T) {
	dirs := folders(t)
	for _, address := range []string{
		"https://w.example.invalid/mcp", "http://localhost:1/mcp", "http://127.0.0.1/mcp", "http://[::1]:2/mcp",
	} {
		d := definition(t, claude, `{"url":"${ADDRESS}"}`)
		if got, err := d.Fill(dirs, values(map[string]string{"ADDRESS": address})); err != nil || got.URL != address {
			t.Errorf("%s: %v", address, err)
		}
		if _, err := definition(t, claude, `{"url":"`+address+`"}`).Fill(dirs, values(nil)); err != nil {
			t.Errorf("%s: %v", address, err)
		}
	}
	for _, address := range []string{
		"http://w.example.invalid/mcp", "https://me@w.example.invalid", "https://w.example.invalid/#part",
		"ftp://w.example.invalid", "/mcp", "https://", "https://%zz",
	} {
		for _, declaration := range []string{`{"url":"` + address + `"}`, `{"url":"${ADDRESS}"}`} {
			_, err := definition(t, claude, declaration).Fill(dirs, values(map[string]string{"ADDRESS": address}))
			if err == nil || !strings.Contains(err.Error(), "the URL of the server must be") ||
				strings.Contains(err.Error(), address) {
				t.Errorf("%s with %s: %v", declaration, address, err)
			}
		}
	}
	// A value can make the URL bad, and the error does not repeat it.
	d := definition(t, claude, `{"url":"https://${HOST}/mcp"}`)
	_, err := d.Fill(dirs, values(map[string]string{"HOST": "me:secret-value@w.example.invalid"}))
	if err == nil || strings.Contains(err.Error(), "secret-value") {
		t.Errorf("%v", err)
	}
}

func TestWorkingDir(t *testing.T) {
	dirs := folders(t)
	outside := testrepo.Dir(t)
	testrepo.Write(t, dirs.Root, map[string]string{"sub/deep/file": "x"})
	if err := os.Mkdir(dirs.Data, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{
		filepath.Join(dirs.Root, "out"):      outside,
		filepath.Join(dirs.Root, "gone"):     filepath.Join(outside, "missing"),
		filepath.Join(dirs.Root, "deeplink"): filepath.Join(dirs.Root, "sub", "deep"),
		filepath.Join(dirs.Data, "out"):      outside,
	} {
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	at := func(layout, cwd string) (string, error) {
		t.Helper()
		declaration := `{"command":"a"}`
		if cwd != "" {
			declaration = `{"command":"a","cwd":"` + cwd + `"}`
		}
		filled, err := definition(t, layout, declaration).Fill(dirs, values(nil))
		return filled.Dir, err
	}
	for _, test := range []struct{ layout, cwd, want string }{
		{claude, "", ""},
		{codex, "", ""},
		{agent, "", dirs.Root},
		{claude, ".", dirs.Root},
		{claude, "sub", filepath.Join(dirs.Root, "sub")},
		{claude, "sub/../sub/deep/", filepath.Join(dirs.Root, "sub", "deep")},
		{claude, "deeplink/..", filepath.Join(dirs.Root, "sub")},
		{claude, dirs.Root, dirs.Root},
		{claude, dirs.Data, dirs.Data},
		{claude, dirs.Data + "/not/yet", filepath.Join(dirs.Data, "not", "yet")},
		{agent, "${PLUGIN_ROOT}/sub", filepath.Join(dirs.Root, "sub")},
		{agent, "${PLUGIN_DATA}", dirs.Data},
		{agent, "./sub", filepath.Join(dirs.Root, "sub")},
		{claude, "${CLAUDE_PLUGIN_ROOT}/sub", filepath.Join(dirs.Root, "sub")},
		{codex, "${PLUGIN_DATA}", dirs.Data},
		{claude, "${CLAUDE_PROJECT_DIR}", dirs.Project},
		// A value of a person is not filled in, because an error would show it.
		{claude, "${TOKEN:-sub}", filepath.Join(dirs.Root, "${TOKEN:-sub}")},
	} {
		if got, err := at(test.layout, test.cwd); err != nil || got != test.want {
			t.Errorf("%q %q: %q %v, want %q", test.layout, test.cwd, got, err, test.want)
		}
	}
	for _, cwd := range []string{
		"..", "sub/../..", outside, dirs.Project, "out", "out/new", "gone", "gone/new", "new/../..", dirs.Data + "/out",
		dirs.Data + "/out/new", dirs.Data + "/..", "sub/deep/file/new",
	} {
		if got, err := at(claude, cwd); err == nil {
			t.Errorf("%q must be refused, not %q", cwd, got)
		}
	}
}

func TestOrigin(t *testing.T) {
	for address, want := range map[string]string{
		"HTTPS://W.Example.Invalid:8/mcp?a=1":     "https://w.example.invalid:8",
		"https://w.example.invalid":               "https://w.example.invalid",
		"https://w.example.invalid?a=/":           "https://w.example.invalid",
		"https://w.example.invalid/${PATH_PART}":  "https://w.example.invalid",
		"https://${HOST}/mcp":                     "https://${HOST}",
		"https://${HOST:-a.example.invalid}/mcp":  "https://${HOST:-a.example.invalid}",
		"https://${H:-a.invalid/}.b.invalid/mcp":  "https://${H:-a.invalid/}.b.invalid",
		"https://W.invalid${SUFFIX}/mcp":          "https://W.invalid${SUFFIX}",
		"${BASE}/mcp":                             "${BASE}",
		"${BASE:-https://a.example.invalid}/mcp":  "${BASE:-https://a.example.invalid}",
		"${BASE}":                                 "${BASE}",
		"${BASE}?a=1":                             "${BASE}",
		"${BASE:-https:}//a.example.invalid/mcp":  "${BASE:-https:}//a.example.invalid/mcp",
		"${BASE}.b.invalid/mcp":                   "${BASE}.b.invalid/mcp",
		"https:/${SLASH:-/}a.example.invalid/mcp": "https:/${SLASH:-/}a.example.invalid/mcp",
		"${SCHEME}://a.example.invalid/mcp":       "${SCHEME}://a.example.invalid/mcp",
	} {
		if got := (Definition{URL: address}).Origin(); got != want {
			t.Errorf("%s: %q, want %q", address, got, want)
		}
	}
	if got := definition(t, claude, `{"command":"a"}`).Origin(); got != "" {
		t.Errorf("stdio: %q", got)
	}
}

func TestOriginOfAnAddress(t *testing.T) {
	const base = "https://almanac.example.invalid"
	for address, same := range map[string]bool{
		base + "/other": true, base + "?q": true, base + "#f": true, "https://ALMANAC.example.invalid/": true,
		"http://almanac.example.invalid/": false, base + ":8443/": false, base + ".evil.invalid/": false,
		"https://user@almanac.example.invalid/": false, base + `\@evil.invalid`: false, "almanac.example.invalid": false,
	} {
		if got := Origin(address) == Origin(base+"/v1"); got != same {
			t.Errorf("%q: same origin is %v, want %v", address, got, same)
		}
	}
	// A variable can hold the whole origin, and its default is a part of it.
	if Origin("${BASE}/v1") != Origin("${BASE}/v2") || Origin("${BASE}/v1") == Origin("${base}/v1") ||
		Origin("${BASE:-https://a.invalid}/v1") == Origin("${BASE:-https://b.invalid}/v1") {
		t.Error("the origin of a URL with a variable")
	}
	if Origin("https://${A:-/}good.invalid/x") == Origin("https://${A:-/}evil.invalid/x") {
		t.Error("a slash in a default does not end the origin")
	}
}
