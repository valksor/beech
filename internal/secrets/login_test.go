package secrets

import (
	"encoding/json/v2"
	"os"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

var barn = Binding{
	Source: bound.Source, Package: bound.Package, Server: bound.Server, Origin: bound.Origin, Login: true,
}

// The encryption covers the binding, so the one of a value must stay as it was.
func TestTheBindingOfAValueIsAsBefore(t *testing.T) {
	data, err := json.Marshal(bound, json.Deterministic(true))
	want := `{"source":"https://git.example.invalid/garden","package":"beds","server":"weather",` +
		`"origin":"https://weather.example.invalid","variable":"TOKEN"}`
	if err != nil || string(data) != want {
		t.Errorf("%v %s", err, data)
	}
}

func logins(t *testing.T, s Store) {
	t.Helper()
	set(t, s, bound, odd)
	if _, _, found, err := s.Login(ctx, bound); found || err != nil {
		t.Fatalf("before a login: %v %v", found, err)
	}
	if err := s.SetLogin(ctx, bound, "https://login.example", "planted-login"); err != nil {
		t.Fatal(err)
	}
	entry, value, found, err := s.Login(ctx, bound)
	if err != nil || !found || value != "planted-login" || entry.Service != "https://login.example" || entry.Binding != barn {
		t.Fatalf("%v %v %+v", found, err, entry)
	}
	// It is no value, and the value stays beside it.
	if values := got(t, s, bound); len(values) != 1 || values["TOKEN"] != odd {
		t.Errorf("values: %q", values)
	}
	if !s.Plain() && strings.Contains(testrepo.Read(t, s.file()), "planted-login") {
		t.Error("the login is plain in the file")
	}
	other := bound
	other.Origin = "https://weather.example.net"
	if _, _, found, err := s.Login(ctx, other); found || err != nil {
		t.Errorf("another origin: %v %v", found, err)
	}

	if err := s.Renew(ctx, entry, "planted-next"); err != nil {
		t.Fatal(err)
	}
	renewed, value, _, err := s.Login(ctx, bound)
	if err != nil || value != "planted-next" || !renewed.Set.Equal(entry.Set) || renewed.Service != entry.Service {
		t.Fatalf("%v %q %+v", err, value, renewed)
	}
	// An ended login has a date that is over, until a refresh works again.
	if err := s.End(ctx, renewed); err != nil {
		t.Fatal(err)
	}
	if ended, _, _, err := s.Login(ctx, bound); err != nil || !ended.Expired() {
		t.Errorf("after the end: %v %+v", err, ended)
	}
	if err := s.Renew(ctx, renewed, "planted-next"); err != nil {
		t.Fatal(err)
	}
	if back, _, _, err := s.Login(ctx, bound); err != nil || back.Expired() {
		t.Errorf("after a refresh: %v %+v", err, back)
	}
	// A login that was made again has another date, and a removed one stays removed.
	if err := s.SetLogin(ctx, bound, "https://login.example", "planted-again"); err != nil {
		t.Fatal(err)
	}
	if err := s.Renew(ctx, entry, "planted-old"); err != nil {
		t.Fatal(err)
	}
	again, value, _, err := s.Login(ctx, bound)
	if err != nil || value != "planted-again" || again.Set.Equal(entry.Set) {
		t.Errorf("%v %q", err, value)
	}
	if err := s.End(ctx, entry); err != nil {
		t.Fatal(err)
	}
	if other, _, _, err := s.Login(ctx, bound); err != nil || other.Expired() {
		t.Errorf("the end of an earlier login: %v %+v", err, other)
	}
	if err := s.Remove(ctx, func(b Binding) bool { return b.Login }); err != nil {
		t.Fatal(err)
	}
	if err := s.Renew(ctx, again, "planted-back"); err != nil {
		t.Fatal(err)
	}
	if _, _, found, err := s.Login(ctx, bound); found || err != nil {
		t.Errorf("after the removal: %v %v", found, err)
	}
}

func TestLoginsInTheFile(t *testing.T) {
	s := opened(t, "file")
	// A file of before has no logins.
	if err := os.MkdirAll(s.home.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"version":1,"values":[{"source":"` + bound.Source + `","package":"beds","server":"weather",` +
		`"origin":"` + bound.Origin + `","variable":"TOKEN","set":"2026-01-02T03:04:05Z","value":"seed"}]}`
	if err := os.WriteFile(s.file(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if values := got(t, s, bound); values["TOKEN"] != "seed" {
		t.Fatalf("%q", values)
	}
	logins(t, s)
}

func TestAnIncompleteLoginIsRefused(t *testing.T) {
	s := opened(t, "file")
	if err := os.MkdirAll(s.home.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, entry := range map[string]string{
		"with a variable":  `"source":"s","package":"p","server":"a","origin":"o","login":true,"variable":"TOKEN"`,
		"without a server": `"source":"s","package":"p","origin":"o","login":true`,
		"without origin":   `"source":"s","package":"p","server":"a","login":true`,
		"no variable":      `"source":"s","package":"p","server":"a","origin":"o"`,
	} {
		text := `{"version":1,"values":[{` + entry + `,"set":"2026-01-02T03:04:05Z","value":"x"}]}`
		if err := os.WriteFile(s.file(), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Entries(); err == nil {
			t.Errorf("%s: read", name)
		}
	}
}

func TestLoginsWithTheKeychain(t *testing.T) {
	s := opened(t, "")
	useKeychain(t)
	logins(t, s)

	if err := s.SetLogin(ctx, bound, "https://login.example", "planted-login"); err != nil {
		t.Fatal(err)
	}
	entries, err := s.Entries()
	if err != nil {
		t.Fatal(err)
	}
	// Moved to another server, a login cannot be opened.
	text := testrepo.Read(t, s.file())
	moved := strings.ReplaceAll(text, `"server": "weather"`, `"server": "almanac"`)
	if len(entries) != 2 || moved == text {
		t.Fatalf("%d entries: %s", len(entries), text)
	}
	if err := os.WriteFile(s.file(), []byte(moved), 0o600); err != nil {
		t.Fatal(err)
	}
	other := bound
	other.Server = "almanac"
	_, value, found, err := s.Login(ctx, other)
	if err == nil || found || value != "" || !strings.Contains(err.Error(), "beech server logout") {
		t.Errorf("%v %v", found, err)
	}
}
