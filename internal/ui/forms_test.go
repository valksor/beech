package ui

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dop251/goja"

	"github.com/valksor/beech/internal/config"
)

// formImports are the helpers that the scripts of the forms import, as far as a save needs them.
const formImports = `
const h = () => null;
const badge = h, facts = h, fold = h, list = h;
const packageKeys = () => [];
`

// formOfTheTest sends what a person sends who changes nothing: each field that the form declares takes its value
// from the entry, and gives it back as in the page.
const formOfTheTest = `
form = (fields, button, submit, start = {}) => submit(Object.fromEntries(fields.map((field) => {
  // A field of a page holds text, whatever it got.
  const text = String(asText(field.kind, start[field.name]));
  return [field.name, readers[field.kind ?? 'text']({ value: text, checked: Boolean(start[field.name]) }, text)];
})));
let sent;
const context = { state: {}, act: (change) => { sent = change; } };
`

// pageForms runs the scripts of the forms without a document.
func pageForms(t *testing.T) *goja.Runtime {
	t.Helper()
	files := pageFiles(t)
	module := regexp.MustCompile(`(?m)^import [^;]*;$|^export `)
	code := formImports
	for _, part := range []string{files["forms.js"], formOfTheTest, files["rules.js"], files["roles.js"]} {
		code += module.ReplaceAllString(part, "") + "\n"
	}
	vm := goja.New()
	if _, err := vm.RunString(code); err != nil {
		t.Fatal(err)
	}
	return vm
}

func asJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// save runs the change form that call opens on the entry, and reads what it sends as the server does.
func save(t *testing.T, call, action string, entry, into any) {
	t.Helper()
	vm := pageForms(t)
	if err := vm.Set("entry", asJSON(t, entry)); err != nil {
		t.Fatal(err)
	}
	body, err := vm.RunString(call + "; if (sent?.action !== '" + action + "') throw new Error('no save'); " +
		"JSON.stringify(sent.body)")
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body.String()))
	if err := decode(request, into); err != nil {
		t.Fatalf("%s: %v: %s", action, err, body)
	}
}

// every fails for a field without a value, so that a new field comes into this test, and with it into its form.
// The server fills the fields of filled itself.
func every(t *testing.T, entry any, filled ...string) {
	t.Helper()
	value := reflect.ValueOf(entry)
	for i := range value.NumField() {
		name := value.Type().Field(i).Name
		if value.Field(i).IsZero() && !slices.Contains(filled, name) {
			t.Errorf("give %s.%s a value in this test", value.Type().Name(), name)
		}
	}
}

func unchanged(t *testing.T, sent, kept any) {
	t.Helper()
	if got, want := asJSON(t, sent), asJSON(t, kept); got != want {
		t.Errorf("a save with no change sends\n%s\nfor\n%s", got, want)
	}
}

func fullGrant(network config.Network) config.Grant {
	return config.Grant{
		Source: "https://example.invalid/garden", Git: true, Read: []string{"~/seeds "}, Write: []string{"/tmp/bed"},
		Programs: []string{"git"}, Network: network, Decide: true, HereDocuments: true,
	}
}

// A save of a form replaces the whole entry, so what the form does not send back is lost.
func TestASaveOfARuleKeepsEveryField(t *testing.T) {
	required := config.Required{
		Hook: "seeds@garden/hook/PreToolUse:guard.sh", Programs: []string{"sh", "git"},
		Answer: config.AnswerExplicit, Events: []config.HookEvent{{Event: "PreToolUse"}},
	}
	mirror := config.Mirror{Link: []string{"commands", "agents"}}
	kept := config.Rule{
		Name: "plot", Directory: "/work/plot ", Global: true, Packages: []string{"seeds@garden"},
		Items: []string{"server/shed"}, Off: []string{"seeds@garden/skill/sow"}, Env: map[string]string{"BED": "  a=b "},
		Required: []config.Required{required}, Sandbox: []string{config.EachPackage},
		Home: map[string]config.Mirror{"seeds@garden": mirror, "tools@garden": {}},
	}
	every(t, kept)
	every(t, required)
	every(t, mirror)
	var sent rule
	save(t, "ruleForm(context, JSON.parse(entry))", "rule-set", kept, &sent)
	// The page says what is required as the flags of the command do, and the server makes the entries of them.
	for _, hook := range sent.Required {
		built := config.Required{Hook: hook}
		for _, text := range sent.RequiredPrograms {
			if program, ok := strings.CutPrefix(text, hook+"="); ok {
				built.Programs = append(built.Programs, program)
			}
		}
		if slices.Contains(sent.RequiredExplicit, hook) {
			built.Answer = config.AnswerExplicit
		}
		sent.Rule.Required = append(sent.Rule.Required, built)
	}
	required.Events = nil
	kept.Required = []config.Required{required}
	unchanged(t, sent.Rule, kept)
}

func TestASaveOfARoleKeepsEveryField(t *testing.T) {
	kept := config.Role{
		All: true, Packages: []string{"seeds@garden"}, Items: []string{"seeds@garden/skill/sow"}, Write: true,
	}
	every(t, kept)
	var sent role
	save(t, "roleForm(context, 'viewer', JSON.parse(entry))", "role-set", kept, &sent)
	unchanged(t, sent, role{Name: "viewer", Role: kept})
}

func TestASaveOfAProjectKeepsEveryField(t *testing.T) {
	granted := fullGrant(config.Network{Origins: []string{"https://example.invalid"}})
	kept := config.Project{
		Directory: "/work/plot", Hooks: config.HooksPinned, Home: &config.Mirror{Link: []string{"commands"}},
		Sandbox: true, Grant: &granted,
	}
	every(t, kept, "Pinned")
	every(t, granted)
	var sent projectSet
	save(t, "projectForm(context, JSON.parse(entry))", "project-set", kept, &sent)
	granted.Source = ""
	unchanged(t, config.Project{
		Directory: sent.Directory, Hooks: sent.Hooks, Home: sent.Home, Sandbox: sent.Sandbox, Grant: &sent.Grant,
	}, kept)
}

func TestASaveOfAGrantKeepsEveryField(t *testing.T) {
	for _, network := range []config.Network{{Origins: []string{"https://example.invalid"}}, {All: true}} {
		kept := fullGrant(network)
		every(t, kept)
		var sent grant
		save(t, "grantForm(context, 'seeds@garden', JSON.parse(entry))", "grant-set", kept, &sent)
		kept.Source = ""
		unchanged(t, sent, grant{Package: "seeds@garden", Grant: kept})
	}
}
