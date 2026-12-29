package servers

import (
	"encoding/json/jsontext"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/pkgformat"
)

func languageOf(declaration string) (Language, error) {
	return ReadLanguage(pkgformat.Component{
		Kind: pkgformat.KindLanguage, Name: "soil", Declaration: jsontext.Value(declaration),
	})
}

func TestReadLanguage(t *testing.T) {
	const files = `"extensionToLanguage":{".gd":"garden"}`
	found, err := languageOf(`{"command":"${CLAUDE_PLUGIN_ROOT}/soil","args":["--key=${user_config.key}","${CLAUDE_PROJECT_DIR}"],` +
		files + `,"transport":"socket","env":{"A":"${B}","C":"${D:-d}"},"workspaceFolder":"${CLAUDE_PROJECT_DIR}/${user_config.bed}",` +
		`"settings":{"a":1},"startupTimeout":1500,"requestTimeout":20,"shutdownTimeout":30,` +
		`"restartOnCrash":false,"maxRestarts":3,"diagnostics":false}`)
	if err != nil {
		t.Fatal(err)
	}
	if found.Startup != 1500*time.Millisecond || found.Request != 20*time.Millisecond || found.Shutdown != 30*time.Millisecond ||
		string(found.Settings) != `{"a":1}` || !slices.Equal(found.UserOptions(), []string{"bed", "key"}) {
		t.Errorf("%+v", found)
	}
	folders := Folders{Root: "/r", Data: "/d", Project: "/p"}
	values := map[string]string{"user_config.key": "k", "user_config.bed": "b", "B": "2"}
	stored := func(name string) (string, bool) { value, ok := values[name]; return value, ok }
	filled, err := found.Fill(folders, stored)
	if err != nil || filled.Program.Command != "/r/soil" || !slices.Equal(filled.Program.Args, []string{"--key=k", "/p"}) ||
		filled.Program.Env["A"] != "2" || filled.Program.Env["C"] != "d" || filled.Folder != "/p/b" {
		t.Errorf("%+v, %v", filled, err)
	}
	delete(values, "B")
	if _, err := found.Fill(folders, stored); err == nil || !strings.Contains(err.Error(), "for B") {
		t.Error(err)
	}
	plain, err := languageOf(`{"command":"soil",` + files + `}`)
	if err != nil {
		t.Fatal(err)
	}
	if filled, err := plain.Fill(folders, stored); err != nil || filled.Folder != "/p" {
		t.Errorf("%+v, %v", filled, err)
	}

	plain.Folder = "backend"
	if filled, err := plain.Fill(folders, stored); err != nil || filled.Folder != "/p/backend" {
		t.Errorf("%+v, %v", filled, err)
	}

	for declaration, part := range map[string]string{
		`{` + files + `}`:                                                    `"command" is empty`,
		`{"command":"soil --stdio",` + files + `}`:                           "has a space",
		`{"command":"soil"}`:                                                 `"extensionToLanguage" is empty`,
		`{"command":"soil","extensionToLanguage":{"gd":"garden"}}`:           "an extension with its dot",
		`{"command":"soil","extensionToLanguage":{".gd":""}}`:                "the ID of a language",
		`{"command":"soil","transport":"pipe",` + files + `}`:                `"transport" is "pipe"`,
		`{"command":"soil","startupTimeout":0,` + files + `}`:                "not a number of milliseconds",
		`{"command":"soil","requestTimeout":9000000000000000,` + files + `}`: "not a number of milliseconds",
		`{"command":"soil","surprise":1,` + files + `}`:                      "surprise",
		`["soil"]`: "the declaration",
	} {
		if _, err := languageOf(declaration); err == nil || !strings.Contains(err.Error(), part) {
			t.Errorf("%s: %v", declaration, err)
		}
	}
	if _, err := ReadLanguage(pkgformat.Component{Name: "soil", Waits: true}); err == nil ||
		!strings.Contains(err.Error(), "beech source update") {
		t.Error(err)
	}
}
