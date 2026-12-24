package config

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

func TestProgramReferences(t *testing.T) {
	const ref = "a@m/program/report"
	if got, err := ParseRef(ref); err != nil || got.Kind != KindProgram || got.Name != "report" || got.Own() {
		t.Errorf("%v %+v", err, got)
	}
	for _, text := range []string{"a@m/program/", "a@m/program/a__b", "a@m/program/a.b", "a@m/program/a:b", "program/report"} {
		if _, err := ParseRef(text); err == nil {
			t.Errorf("%q must be refused", text)
		}
	}
	valid := Config{
		Version: 1,
		Rules:   []Rule{{Name: "r", Global: true, Items: []string{ref}, Off: []string{ref}}},
		Roles:   map[string]Role{"x": {Items: []string{ref}}},
		Programs: map[string]Program{
			"report": {Source: "s", Package: "a@m", Command: []string{"report"}},
			"other":  {Source: "s", Package: "b@m", Command: []string{"other"}},
		},
	}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (Config{Version: 1, Rules: []Rule{{Name: "r", Global: true, Packages: []string{ref}}}}).Validate(); err == nil {
		t.Error("a program as a package must be refused")
	}
	// A removed package takes its programs with it, and the given configuration stays as it is.
	next := valid.Without(func(r Ref) bool { return r.PackageRef() == "a@m" })
	if _, kept := next.Programs["other"]; !kept || len(next.Programs) != 1 || len(next.Rules[0].Items) != 0 ||
		len(next.Roles["x"].Items) != 0 {
		t.Errorf("%+v", next)
	}
	if len(valid.Programs) != 2 || !slices.Equal(valid.Rules[0].Items, []string{ref}) {
		t.Errorf("%+v", valid)
	}
}

func TestMalformedPrograms(t *testing.T) {
	_, beech := open(t)
	file := filepath.Join(beech, "config.json")
	const whole = `"source":"s","package":"a@m","command":["x"]`
	for name, test := range map[string]struct{ programs, key string }{
		"a name with two underlines": {`"a__b":{` + whole + `}`, "programs.a__b"},
		"a name with a dot":          {`"a.b":{` + whole + `}`, "programs.a.b"},
		"two letter cases":           {`"x":{` + whole + `},"X":{` + whole + `}`, "programs.x"},
		"no source":                  {`"x":{"package":"a@m","command":["x"]}`, "programs.x.source"},
		"no package":                 {`"x":{"source":"s","command":["x"]}`, "programs.x.package"},
		"a package without market":   {`"x":{"source":"s","package":"a","command":["x"]}`, "programs.x.package"},
		"an item as the package":     {`"x":{"source":"s","package":"a@m/skill/s","command":["x"]}`, "programs.x.package"},
		"no command":                 {`"x":{"source":"s","package":"a@m"}`, "programs.x.command"},
		"an empty command":           {`"x":{"source":"s","package":"a@m","command":[]}`, "programs.x.command"},
		"an empty program":           {`"x":{"source":"s","package":"a@m","command":[""]}`, "programs.x.command"},
		"a text as the command":      {`"x":{"source":"s","package":"a@m","command":"x"}`, "programs/x/command"},
		"a text as the arguments":    {`"x":{` + whole + `,"arguments":"yes"}`, "programs/x/arguments"},
		"an unknown key":             {`"x":{` + whole + `,"env":{}}`, "env"},
		"a list as a program":        {`"x":[]`, "programs/x"},
	} {
		testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"programs":{` + test.programs + `}}`})
		_, _, err := Read(beech)
		if err == nil || !strings.Contains(err.Error(), file) || !strings.Contains(err.Error(), test.key) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
