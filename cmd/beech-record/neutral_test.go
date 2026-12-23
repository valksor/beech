package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNeutral(t *testing.T) {
	const a, b = "0190d1b2-aaaa-4bbb-8ccc-0123456789ab", "0190d1b2-aaaa-4bbb-8ccc-0123456789ac"
	log := filepath.Join(t.TempDir(), "log")
	text := `{"at":1,"kind":"hook","value":{"env":{"PATH":"/secret/bin","HOME":"/private/me"},"id":"` + a + `"}}
{"at":2,"kind":"model","value":{"input":"private text"}}
{"at":3,"kind":"call","value":"` + b + `"}
{"at":4,"kind":"call","value":"` + a + `"}
{"at":5,"kind":"call","value":"` + a + `"}
`
	if err := os.WriteFile(log, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := neutral(&out, recorder(log), []string{"/private/me=/home/user"}); err != nil {
		t.Fatal(err)
	}
	want := `{"kind":"hook","value":{"env":{"HOME":"/home/user"},"id":"00000000-0000-4000-8000-000000000001"}}
{"kind":"call","value":"00000000-0000-4000-8000-000000000002"}
{"kind":"call","value":"00000000-0000-4000-8000-000000000001"}
`
	if out.String() != want {
		t.Errorf("got\n%s\nwant\n%s", out.String(), want)
	}
	if err := neutral(&out, recorder(log), []string{"no pair"}); err == nil {
		t.Error("a pair without = must be refused")
	}
}
