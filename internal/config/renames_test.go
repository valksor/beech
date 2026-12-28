package config

import (
	"encoding/json/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// each has the package "%" in every place of a configuration that can name one.
const each = `{"version":1,"rules":[{"name":"r","global":true,"packages":["%","tools@m"],"items":["%/skill/s"],` +
	`"off":["%/skill/t"],"sandbox":["%"],"home":{"%":{"link":["agents"]}},` +
	`"required":[{"hook":"%/PreToolUse/1"}]}],` +
	`"roles":{"reader":{"packages":["%"],"items":["%/skill/s"]}},` +
	`"programs":{"dig":{"package":"%","command":["dig"],"description":"d"}},` +
	`"servers":{"%/mcp-server/w":{"source":"s","read_only":["t"]}},` +
	`"grants":{"%":{"source":"s","git":true}},"options":{"%":{"source":"s","values":{"zone":"6"}}}}`

func parsed(t *testing.T, pkg string) Config {
	t.Helper()
	var found Config
	if err := json.Unmarshal([]byte(strings.ReplaceAll(each, "%", pkg)), &found); err != nil {
		t.Fatal(err)
	}
	return found
}

func TestRenamed(t *testing.T) {
	before := parsed(t, "beds@m")
	if got, want := before.Renamed("beds@m", "plots@m"), parsed(t, "plots@m"); !reflect.DeepEqual(got, want) {
		t.Errorf("\n%+v\n%+v", got, want)
	}
	if !reflect.DeepEqual(before, parsed(t, "beds@m")) {
		t.Error("the first configuration changed")
	}
	// A name that only starts like it is another package.
	if got := before.Renamed("bed@m", "x@m").Renamed("beds@", "x@m"); !reflect.DeepEqual(got, before) {
		t.Errorf("%+v", got)
	}
	// A rule that has both names keeps one.
	both := Config{Rules: []Rule{{Packages: []string{"beds@m", "plots@m"}}}}
	if got := both.Renamed("beds@m", "plots@m").Rules[0].Packages; !slices.Equal(got, []string{"plots@m"}) {
		t.Errorf("%q", got)
	}
	if got := len(before.Holds("beds@m")); got != 5 {
		t.Errorf("%d: %q", got, before.Holds("beds@m"))
	}
	if got := before.Holds("bed@m"); len(got) != 0 {
		t.Errorf("%q", got)
	}
}
