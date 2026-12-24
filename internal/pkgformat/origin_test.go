package pkgformat

import (
	"encoding/json/jsontext"
	"strings"
	"testing"
)

func TestReadOrigin(t *testing.T) {
	sha := strings.Repeat("a", 40)
	github := "https://github.com/garden/tools.git"
	for text, want := range map[string]Origin{
		`{"source":"github","repo":"garden/tools","ref":"v1","sha":"` + sha + `"}`: {
			Address: github, GitHub: "garden/tools", Ref: "v1", SHA: sha},
		`{"source":"url","url":"https://garden.invalid/x.git"}`: {Address: "https://garden.invalid/x.git"},
		`{"source":"url","url":"garden/tools"}`:                 {Address: "garden/tools"}, // refused as an address later
		`{"source":"git-subdir","url":"garden/tools","path":"a/./b/"}`: {
			Address: github, GitHub: "garden/tools", Path: "a/b"},
		`{"source":"git-subdir","url":"https://garden.invalid/x.git","path":"."}`: {
			Address: "https://garden.invalid/x.git"},
	} {
		got, err := readOrigin(jsontext.Value(text))
		if err != nil || got == nil || *got != want {
			t.Errorf("%s: %+v %v", text, got, err)
		}
	}
	for _, other := range []string{`"./a"`, `{"source":"local","path":"./a"}`, `{"source":"npm"}`, `{}`, `7`} {
		if got, err := readOrigin(jsontext.Value(other)); got != nil || err != nil {
			t.Errorf("%s: %+v %v", other, got, err)
		}
	}
	for _, bad := range []string{
		`{"source":"github","repo":"garden/.."}`, `{"source":"github","repo":"a/b/c"}`, `{"source":"github"}`,
		`{"source":"url"}`, `{"source":"url","url":7}`, `{"source":"url","url":"x","sha":"abc123"}`,
		`{"source":"git-subdir","url":"garden/tools","path":"a\\b"}`,
		`{"source":"git-subdir","url":"garden/tools","path":"a\nb"}`,
	} {
		if got, err := readOrigin(jsontext.Value(bad)); got != nil || err == nil {
			t.Errorf("%s: %+v %v", bad, got, err)
		}
	}
}
