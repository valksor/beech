package pkgformat

import (
	"slices"
	"strings"
	"testing"
)

func declaredAs(text string) Option {
	return readOption(Component{Kind: KindOption, Name: "o", Declaration: []byte(text)})
}

func TestLimitsOfOptions(t *testing.T) {
	for name, test := range map[string]struct {
		declaration string
		good, bad   []string
	}{
		"a list to choose from": {`{"type":"string","options":["neutral","warm"],"default":"warm"}`,
			[]string{"neutral", "warm", ""}, []string{"Warm", "cold", "neutral,warm"}},
		"a range":     {`{"type":"number","min":1,"max":2.5}`, []string{"1", "2.5", ""}, []string{"0.9", "3", "NaN", "x"}},
		"only a min":  {`{"type":"number","min":0}`, []string{"0", "1e9"}, []string{"-1"}},
		"several":     {`{"type":"string","multiple":true,"required":true}`, []string{"a,b", `["a,b"]`}, []string{"", ",", "[]", `[""]`, "a\x00"}},
		"directories": {`{"type":"directory","multiple":true}`, []string{"/a, /b", ""}, []string{"/a,b", `["/a","b"]`}},
	} {
		option := declaredAs(test.declaration)
		if option.Broken != "" {
			t.Errorf("%s: %s", name, option.Broken)
		}
		for _, value := range test.good {
			if err := option.Check(value); err != nil {
				t.Errorf("%s: %q: %v", name, value, err)
			}
		}
		for _, value := range test.bad {
			if err := option.Check(value); err == nil {
				t.Errorf("%s: %q must be refused", name, value)
			}
		}
	}
	for _, broken := range []string{
		`{"type":"string","options":["a"],"default":"b"}`, `{"type":"string","options":["a"],"sensitive":true}`,
		`{"type":"string","options":["a"],"multiple":true}`, `{"type":"number","options":["1"]}`,
		`{"type":"boolean","multiple":true}`, `{"type":"string","default":["a"]}`,
		`{"type":"string","multiple":true,"default":[1]}`,
	} {
		if declaredAs(broken).Broken == "" {
			t.Errorf("%s must be broken", broken)
		}
	}
}

func TestSeveralValues(t *testing.T) {
	option := declaredAs(`{"type":"string","multiple":true,"default":["a b","c,d"]}`)
	for text, want := range map[string][]string{
		option.Default: {"a b", "c,d"}, " a , b,": {"a", "b"}, `["x,y"]`: {"x,y"}, "": nil, "[]": {}, "[a": {"[a"},
	} {
		if got := option.List(text); !slices.Equal(got, want) {
			t.Errorf("%q: %q", text, got)
		}
	}
	// As Claude Code 2.1.358 fills it.
	if got := option.Joined(option.Default); got != "a b,c,d" {
		t.Errorf("%q", got)
	}
	if got := option.Each("a,b", strings.ToUpper); got != `["A","B"]` {
		t.Errorf("%q", got)
	}
	single := declaredAs(`{"type":"string"}`)
	if single.Joined("a, b") != "a, b" || single.Each("a, b", strings.ToUpper) != "A, B" {
		t.Error("one value stays as it is")
	}
}

// What needs several values was off before, so it stays off until a person approves the source again.
func TestSeveralValuesWaitForAnApproval(t *testing.T) {
	market := Marketplace{Packages: []Package{{Name: "a", Components: []Component{
		{Kind: KindOption, Name: "many", Declaration: []byte(`{"type":"string","multiple":true,"default":["a"],"required":true}`)},
		{Kind: KindOption, Name: "one", Declaration: []byte(`{"type":"string","default":"a"}`)},
	}}}}
	for support, broken := range map[int]bool{Since[multiple] - 1: true, Since[multiple]: false} {
		market.Approve(support)
		options := Options(market.Packages[0])
		if (options[0].Broken != "") != broken || options[1].Broken != "" {
			t.Errorf("%d: %+v", support, options)
		}
	}
}
