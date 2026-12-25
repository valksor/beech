package ui

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
)

// section is the part of a script from one mark to the next.
func section(t *testing.T, script, from, to string) string {
	t.Helper()
	_, rest, found := strings.Cut(script, from)
	part, _, ended := strings.Cut(rest, to)
	if !found || !ended {
		t.Fatalf("no part from %q to %q", from, to)
	}
	return part
}

// A save of a form replaces the whole entry, so a field that the form does not have would be lost.
func TestEachFormKeepsEveryField(t *testing.T) {
	scripts := pageFiles(t)
	rules := scripts["rules.js"]
	rule := section(t, rules, "function ruleForm(", "function ruleRow(")
	declared := []string{`name: '%s'`, `names\('[^']*', '%s'`}
	for _, form := range []struct {
		entry any
		part  string
		// Each is a way in which the part takes the field, with "%s" for its name.
		ways []string
	}{
		{config.Rule{}, rule, declared},
		{config.Role{}, section(t, scripts["roles.js"], "function roleForm(", "function row("), declared},
		{config.Project{}, section(t, rules, "function projectForm(", "function projectRow("),
			append([]string{`[{ ]%s: `}, declared...)},
		{config.Grant{}, section(t, rules, "const grantFields", "function grantOf("), declared},
		{config.Grant{}, section(t, rules, "function grantOf(", "const grantStart"), []string{`\b%s\b`}},
		{config.Required{}, rule, []string{`entry\.%s\b`}},
	} {
		// The server fills these itself.
		filled := map[string]bool{"source": true, "pinned": true, "events": true}
		kind := reflect.TypeOf(form.entry)
		for i := range kind.NumField() {
			name, _, _ := strings.Cut(kind.Field(i).Tag.Get("json"), ",")
			if filled[name] {
				continue
			}
			taken := false
			for _, way := range form.ways {
				taken = taken || regexp.MustCompile(strings.Replace(way, "%s", name, 1)).MatchString(form.part)
			}
			if !taken {
				t.Errorf("the form of %s has no %q", kind.Name(), name)
			}
		}
	}
}
