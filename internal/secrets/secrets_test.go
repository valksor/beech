package secrets

import (
	"context"
	"encoding/base64"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

var (
	ctx   = context.Background()
	bound = Binding{
		Source: "https://git.example.invalid/garden", Package: "beds", Server: "weather",
		Origin: "https://weather.example.invalid", Variable: "TOKEN",
	}
)

// odd has what a shell, a keychain line and a JSON text treat specially.
const odd = ` 'a' "b" \c \n ${D} ā 🌱 `

func opened(t *testing.T, setting string) Store {
	t.Helper()
	testrepo.Isolate(t)
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	return Open(home, setting)
}

func set(t *testing.T, s Store, binding Binding, value string) {
	t.Helper()
	if err := s.Set(ctx, binding, value, ""); err != nil {
		t.Fatal(err)
	}
}

func got(t *testing.T, s Store, of Binding) map[string]string {
	t.Helper()
	values, err := s.Values(ctx, of)
	if err != nil {
		t.Fatal(err)
	}
	return values
}

func private(t *testing.T, s Store) {
	t.Helper()
	info, err := os.Stat(s.file())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", info, err)
	}
}

// onlyItsBinding checks that nothing but the binding of the value gets it.
func onlyItsBinding(t *testing.T, s Store) {
	t.Helper()
	set(t, s, bound, odd)
	private(t, s)
	if values := got(t, s, bound); !maps.Equal(values, map[string]string{"TOKEN": odd}) {
		t.Fatalf("the right one: %q", values)
	}
	for name, change := range map[string]func(*Binding){
		"another source":  func(b *Binding) { b.Source += "-fork" },
		"another package": func(b *Binding) { b.Package = "pots" },
		"another server":  func(b *Binding) { b.Server = "almanac" },
		"the scripts":     func(b *Binding) { b.Server, b.Origin = "", "" },
		"another origin":  func(b *Binding) { b.Origin = "https://weather.example.net" },
		"no origin":       func(b *Binding) { b.Origin = "" },
	} {
		other := bound
		change(&other)
		if values := got(t, s, other); len(values) != 0 {
			t.Errorf("%s gets %d values", name, len(values))
		}
	}
	other := bound
	other.Variable = "OTHER"
	set(t, s, other, "two")
	if values := got(t, s, bound); values["TOKEN"] != odd || values["OTHER"] != "two" || len(values) != 2 {
		t.Errorf("another variable: %q", values)
	}
}

func TestFileStore(t *testing.T) {
	s := opened(t, "file")
	if !s.Plain() {
		t.Fatal("not the file store")
	}
	if values := got(t, s, bound); values != nil {
		t.Fatalf("without a file: %q", values)
	}
	if _, err := os.Lstat(s.home.Dir()); !os.IsNotExist(err) {
		t.Fatalf("reading made the home folder: %v", err)
	}
	onlyItsBinding(t, s)

	// A second value of a binding replaces the first one.
	if err := s.Set(ctx, bound, "new", "2000-01-02"); err != nil {
		t.Fatal(err)
	}
	private(t, s)
	entries, err := s.Entries()
	if err != nil || len(entries) != 2 || entries[0].Expires != "2000-01-02" || !entries[0].Expired() || entries[1].Expired() ||
		time.Since(entries[0].Set) > time.Minute {
		t.Fatalf("%v %+v", err, entries)
	}
	later := Entry{Expires: time.Now().AddDate(0, 0, 1).Format(time.DateOnly)}
	today := Entry{Expires: time.Now().Format(time.DateOnly)}
	if later.Expired() || today.Expired() {
		t.Error("the last day of a value is not expired")
	}
	set(t, s, bound, "")
	if values := got(t, s, bound); values["TOKEN"] != "" || len(values) != 2 {
		t.Errorf("an empty value: %q", values)
	}

	if err := s.Remove(ctx, func(b Binding) bool { return b.Variable == "OTHER" }); err != nil {
		t.Fatal(err)
	}
	private(t, s)
	if values := got(t, s, bound); len(values) != 1 {
		t.Errorf("after a removal: %q", values)
	}

	for _, name := range []string{
		"", "A=B", "A\nB", "PATH", "HOME", "CLAUDE_X", "PLUGIN_ROOT", "BEECH_HOME", "LD_PRELOAD", "DYLD_X",
	} {
		refused := bound
		refused.Variable = name
		if err := s.Set(ctx, refused, "v", ""); err == nil {
			t.Errorf("%q must be refused", name)
		}
	}
	for _, name := range []string{"PATHS", "MY_HOME", "CLAUDE", "a.b"} {
		if err := CheckName(name); err != nil {
			t.Error(err)
		}
	}
}

func TestRefusesABrokenFile(t *testing.T) {
	s := opened(t, "file")
	const entry = `{"source":"s","package":"p","variable":"V","set":"2026-01-02T03:04:05Z","value":"secret-value"}`
	for name, content := range map[string]string{
		"cut":             `{"version":1,"values":[` + entry,
		"a wrong type":    `{"version":1,"values":[{"source":"s","package":"p","variable":"V","value":987654321}]}`,
		"a wrong date":    `{"version":1,"values":[{"source":"s","package":"p","variable":"V","set":"secret-value","value":""}]}`,
		"a value as key":  `{"version":1,"values":[{"secret-value":1}]}`,
		"an unknown key":  `{"version":1,"values":[],"more":"secret-value"}`,
		"another version": `{"version":2,"values":[` + entry + `]}`,
		"twice":           `{"version":1,"values":[` + entry + `,` + entry + `]}`,
		"no value":        `{"version":1,"values":[{"source":"s","package":"p","variable":"V"}]}`,
		"no source":       `{"version":1,"values":[{"package":"p","variable":"V","value":"secret-value"}]}`,
		"a refused name":  `{"version":1,"values":[{"source":"s","package":"p","variable":"PATH","value":"secret-value"}]}`,
		"not an object":   `"secret-value"`,
	} {
		testrepo.Write(t, s.home.Dir(), map[string]string{fileName: content})
		_, err := s.Values(ctx, bound)
		if err == nil || strings.Contains(err.Error(), "secret-value") || strings.Contains(err.Error(), "987654321") ||
			!strings.Contains(err.Error(), fileName) {
			t.Errorf("%s: %v", name, err)
		}
		// A change must not drop what cannot be read.
		if err := s.Set(ctx, bound, "v", ""); err == nil || testrepo.Read(t, s.file()) != content {
			t.Errorf("%s: set %v", name, err)
		}
		if err := s.Remove(ctx, func(Binding) bool { return true }); err == nil || testrepo.Read(t, s.file()) != content {
			t.Errorf("%s: remove %v", name, err)
		}
	}
}

func TestSetAtTheSameTime(t *testing.T) {
	s := opened(t, "file")
	var running sync.WaitGroup
	for i := range 20 {
		running.Go(func() {
			binding := bound
			binding.Variable = "V" + strconv.Itoa(i)
			if err := s.Set(ctx, binding, "v", ""); err != nil {
				t.Error(err)
			}
		})
	}
	running.Wait()
	if values := got(t, s, bound); len(values) != 20 {
		t.Errorf("%d values", len(values))
	}
}

// useKeychain makes a keychain for the test, so that no call reaches one of the person.
func useKeychain(t *testing.T) (file string) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("the keychain is of macOS")
	}
	file = filepath.Join(t.TempDir(), "test.keychain-db")
	securityTool(t, "create-keychain", "-p", "garden", file)
	old := keychainFile
	keychainFile = file
	t.Cleanup(func() {
		keychainFile = old
		securityTool(t, "delete-keychain", file)
	})
	return file
}

func securityTool(t *testing.T, args ...string) string {
	t.Helper()
	output, err := exec.Command("/usr/bin/security", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("security %s: %v: %s", args[0], err, output)
	}
	return strings.TrimSpace(string(output))
}

// planted replaces security with a script.
func planted(t *testing.T, script string) {
	t.Helper()
	name := filepath.Join(t.TempDir(), "security")
	if err := os.WriteFile(name, []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := securityProgram
	securityProgram = name
	t.Cleanup(func() { securityProgram = old })
}

func TestKeychain(t *testing.T) {
	// A home folder that the line for security must quote.
	testrepo.Isolate(t)
	t.Setenv("BEECH_HOME", filepath.Join(testrepo.Dir(t), `a "garden" \ ā`))
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	s := Open(home, "")
	keychain := useKeychain(t)
	log := filepath.Join(t.TempDir(), "arguments")
	planted(t, "printf '%s\\n' \"$@\" >> '"+log+"'\nexec /usr/bin/security \"$@\"")
	if s.Plain() {
		t.Fatal("macOS has a keychain")
	}
	onlyItsBinding(t, s)

	large := bound
	large.Variable = "LARGE"
	set(t, s, large, strings.Repeat("abcdefghij", 2000))
	if values := got(t, s, bound); values["LARGE"] != strings.Repeat("abcdefghij", 2000) || values["TOKEN"] != odd {
		t.Errorf("a large value: %d bytes", len(values["LARGE"]))
	}
	private(t, s)
	content := testrepo.Read(t, s.file())
	for _, plain := range []string{"abcdefghij", "ā", `"value"`, `"two"`} {
		if strings.Contains(content, plain) {
			t.Errorf("the file holds %q", plain)
		}
	}

	key := securityTool(t, "find-generic-password", "-s", "beech", "-a", s.account(), "-w", keychain)
	if raw, err := base64.StdEncoding.DecodeString(key); err != nil || len(raw) != 32 {
		t.Fatalf("the item is not a key: %v", err)
	}
	arguments := testrepo.Read(t, log)
	if !strings.Contains(arguments, "find-generic-password") || !strings.Contains(arguments, "-i\n") {
		t.Fatalf("the planted program did not run: %q", arguments)
	}
	for _, secret := range []string{key, "abcdefghij", "🌱", "add-generic-password"} {
		if strings.Contains(arguments, secret) {
			t.Errorf("an argument of security has %q", secret)
		}
	}

	// An entry that is moved to another binding cannot be read there.
	for name, change := range map[string]func(*Binding){
		"source":   func(b *Binding) { b.Source = "https://git.example.invalid/other" },
		"package":  func(b *Binding) { b.Package = "pots" },
		"server":   func(b *Binding) { b.Server = "almanac" },
		"origin":   func(b *Binding) { b.Origin = "https://weather.example.net" },
		"variable": func(b *Binding) { b.Variable = "MOVED" },
	} {
		entries, err := s.Entries()
		if err != nil {
			t.Fatal(err)
		}
		change(&entries[0].Binding)
		moved := entries[0].Binding
		if err := store.WriteJSON(s.file(), struct {
			Version int     `json:"version"`
			Values  []Entry `json:"values"`
		}{1, entries[:1]}); err != nil {
			t.Fatal(err)
		}
		values, err := s.Values(ctx, moved)
		if err == nil || values != nil || !strings.Contains(err.Error(), "cannot be decrypted") {
			t.Errorf("a moved %s: %v %q", name, err, values)
		}
		testrepo.Write(t, s.home.Dir(), map[string]string{fileName: content})
	}
	if values := got(t, s, bound); values["TOKEN"] != odd {
		t.Error("the entry that stayed must still open")
	}

	// Without its key, nothing is read, and no new key is made while the file has values of the old one.
	securityTool(t, "delete-generic-password", "-s", "beech", "-a", s.account(), keychain)
	for name, try := range map[string]func() error{
		"read": func() error { _, err := s.Values(ctx, bound); return err },
		"set":  func() error { return s.Set(ctx, bound, "v", "") },
	} {
		if err := try(); err == nil || !strings.Contains(err.Error(), "is not in the keychain") {
			t.Errorf("%s without a key: %v", name, err)
		}
	}
	if testrepo.Read(t, s.file()) != content {
		t.Error("the file changed")
	}
	// A package without a value needs no key.
	other := bound
	other.Package = "pots"
	if values := got(t, s, other); values != nil {
		t.Errorf("%q", values)
	}
	if err := s.Remove(ctx, func(Binding) bool { return true }); err != nil {
		t.Fatal(err)
	}
	set(t, s, bound, "after")
	if values := got(t, s, bound); values["TOKEN"] != "after" {
		t.Errorf("a new key: %q", values)
	}
}

func TestStoreMismatch(t *testing.T) {
	s := opened(t, "")
	useKeychain(t)
	set(t, s, bound, "secret-value")
	other := bound
	other.Package = "pots"

	// No call of security is needed to see that the store is the wrong one.
	planted(t, "exit 99")
	// In this order, because the second one replaces the file.
	for _, test := range []struct {
		name   string
		wrong  Store
		reason string
	}{
		{"file for encrypted", Open(s.home, "file"), "holds encrypted values"},
		{"keychain for plain", s, "holds plain values"},
	} {
		name := test.name
		if name == "keychain for plain" {
			testrepo.Write(t, s.home.Dir(), map[string]string{fileName: `{"version":1,"values":[{"source":"` + bound.Source +
				`","package":"beds","server":"weather","origin":"https://weather.example.invalid","variable":"TOKEN",` +
				`"set":"2026-01-02T03:04:05Z","value":"secret-value"}]}`})
		}
		before := testrepo.Read(t, s.file())
		_, readErr := test.wrong.Values(ctx, bound)
		for _, err := range []error{readErr, test.wrong.Set(ctx, other, "v", "")} {
			if err == nil || !strings.Contains(err.Error(), test.reason) || !strings.Contains(err.Error(), "secret remove") ||
				strings.Contains(err.Error(), "secret-value") {
				t.Errorf("%s: %v", name, err)
			}
		}
		if testrepo.Read(t, s.file()) != before {
			t.Errorf("%s: the file changed", name)
		}
		if values := got(t, test.wrong, other); values != nil {
			t.Errorf("%s: a package without a value: %q", name, values)
		}
		// The way out works with the wrong store.
		if err := test.wrong.Remove(ctx, func(b Binding) bool { return b == bound }); err != nil {
			t.Fatal(err)
		}
	}
}

// The statuses are those of a locked keychain and of a refused access. TestLockedKeychain sees a real one.
func TestKeychainRefusals(t *testing.T) {
	s := opened(t, "")
	useKeychain(t)
	set(t, s, bound, "secret-value")
	read := func() error { _, err := s.Values(ctx, bound); return err }
	for script, reason := range map[string]string{
		"exit 36":                      "locked, or the access to it was refused",
		"exit 51":                      "locked, or the access to it was refused",
		"exit 128":                     "locked, or the access to it was refused",
		"echo broken >&2; exit 7":      "security ended with 7): broken",
		"echo not-base64-secret-value": "is not a key of Beech",
		"echo c2VjcmV0LXZhbHVl":        "is not a key of Beech",
		"kill -9 $$":                   "security ended with -1",
	} {
		planted(t, script)
		if err := read(); err == nil || !strings.Contains(err.Error(), reason) || strings.Contains(err.Error(), "secret-value") {
			t.Errorf("%s: %v, want %q", script, err, reason)
		}
	}
	// What security says about a line of its input can repeat the line, which has the key.
	planted(t, `if [ "$1" = -i ]; then cat >&2; exit 1; fi; exit 44`)
	if err := s.Remove(ctx, func(Binding) bool { return true }); err != nil {
		t.Fatal(err)
	}
	err := s.Set(ctx, bound, "secret-value", "")
	if err == nil || strings.Contains(err.Error(), "add-generic-password") {
		t.Errorf("%v", err)
	}

	planted(t, "exec sleep 60")
	limit := securityLimit
	securityLimit = 100 * time.Millisecond
	defer func() { securityLimit = limit }()
	if err := s.Set(ctx, bound, "secret-value", ""); err == nil || !strings.Contains(err.Error(), "did not answer in 0.1 seconds") {
		t.Errorf("%v", err)
	}
}

// macOS asks on the screen for the password of a locked keychain, so this runs only when a person wants that.
func TestLockedKeychain(t *testing.T) {
	if os.Getenv("BEECH_TEST_KEYCHAIN_DIALOG") == "" {
		t.Skip("it shows a dialog on the screen: set BEECH_TEST_KEYCHAIN_DIALOG=1 to run it")
	}
	s := opened(t, "")
	file := useKeychain(t)
	set(t, s, bound, "secret-value")
	securityTool(t, "lock-keychain", file)
	limit := securityLimit
	securityLimit = 2 * time.Second
	defer func() { securityLimit = limit }()

	values, err := s.Values(ctx, bound)
	if err == nil || values != nil || !strings.Contains(err.Error(), "locked") || strings.Contains(err.Error(), "secret-value") {
		t.Errorf("%v %d", err, len(values))
	}
	other := bound
	other.Package = "pots"
	if values := got(t, s, other); values != nil {
		t.Errorf("%q", values)
	}
}
