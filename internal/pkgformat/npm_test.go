package pkgformat

import (
	"encoding/json/jsontext"
	"strings"
	"testing"
)

func TestOriginOfADownload(t *testing.T) {
	sum := strings.Repeat("Ab", 32)
	const registry = "https://registry.npmjs.org/"
	for text, want := range map[string]Origin{
		`{"source":"archive","url":"https://garden.invalid/a.zip","sha256":"` + sum + `"}`: {
			Kind: KindArchive, Address: "https://garden.invalid/a.zip", SHA: strings.ToLower(sum)},
		`{"source":"npm","package":"beds"}`:                                {Kind: KindNPM, Address: registry + "beds", Ref: "latest"},
		`{"source":"npm","package":"@garden/beds@2.0.0","version":"1"}`:    {Kind: KindNPM, Address: registry + "@garden/beds", Ref: "2.0.0"},
		`{"source":"npm","package":"@garden/beds","version":">=1.2 <3"}`:   {Kind: KindNPM, Address: registry + "@garden/beds", Ref: ">=1.2 <3"},
		`{"source":"npm","package":"b","registry":"https://n.invalid/r/"}`: {Kind: KindNPM, Address: "https://n.invalid/r/b", Ref: "latest"},
		`{"source":"npm","package":"https://n.invalid/b-1.tgz"}`:           {Kind: KindNPM, Address: "https://n.invalid/b-1.tgz"},
		`{"source":"npm","package":"https://gitlab.com/api/v4/x.tgz"}`:     {Kind: KindNPM, Address: "https://gitlab.com/api/v4/x.tgz"},
	} {
		got, err := readOrigin(jsontext.Value(text))
		if err != nil || got == nil || *got != want {
			t.Errorf("%s: %+v %v", text, got, err)
		}
	}
	for _, bad := range []string{
		`{"source":"archive"}`, `{"source":"archive","url":"http://garden.invalid/a.zip"}`, `{"source":"archive","url":7}`,
		`{"source":"archive","url":"https://garden.invalid/a.zip","sha256":"abc"}`,
		`{"source":"npm"}`, `{"source":"npm","package":"../beds"}`, `{"source":"npm","package":"git+https://x.invalid/a"}`,
		`{"source":"npm","package":"beds@npm:other"}`, `{"source":"npm","package":"beds@file:../x"}`,
		`{"source":"npm","package":"@garden/.."}`, `{"source":"npm","package":"http://n.invalid/b.tgz"}`,
		`{"source":"npm","package":"https://github.com/a/b/releases/download/v1/b.tgz"}`,
		`{"source":"npm","package":"https://www.gitlab.com/a/b.tgz"}`,
		`{"source":"npm","package":"b","registry":"http://n.invalid"}`, `{"source":"npm","package":"b","version":"--x"}`,
	} {
		if got, err := readOrigin(jsontext.Value(bad)); got != nil || err == nil {
			t.Errorf("%s: %+v %v", bad, got, err)
		}
	}
}
