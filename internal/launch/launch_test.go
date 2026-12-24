package launch

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

func pathOf(t *testing.T, client []string, paths Paths) string {
	t.Helper()
	env, err := Environment(client, paths)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range env {
		if path, ok := strings.CutPrefix(entry, "PATH="); ok {
			return path
		}
	}
	t.Fatal("no PATH")
	return ""
}

func TestPath(t *testing.T) {
	paths := Paths{Runtimes: "/h/runtimes", Root: "/p/a", Requires: []string{"/p/b", "/p/c"}}
	own := "/h/runtimes:/p/a/bin:/p/b/bin:/p/c/bin"
	system := ":/usr/bin:/bin:/usr/sbin:/sbin"
	for name, test := range map[string]struct {
		client []string
		want   string
	}{
		"no PATH":                    {nil, own + system},
		"an empty PATH":              {[]string{"PATH="}, own + system},
		"the order stays":            {[]string{"PATH=/z:/a"}, own + ":/z:/a" + system},
		"relative and empty entries": {[]string{"PATH=:.:bin:/a::../x:"}, own + ":/a" + system},
		"all system folders":         {[]string{"PATH=/sbin:/usr/sbin:/bin/:/usr/bin"}, own + ":/sbin:/usr/sbin:/bin/:/usr/bin"},
		"one system folder is there": {[]string{"PATH=/bin"}, own + ":/bin:/usr/bin:/usr/sbin:/sbin"},
		"the first PATH counts":      {[]string{"PATH=/a", "PATH=/b"}, own + ":/a" + system},
	} {
		if got := pathOf(t, test.client, paths); got != test.want {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
	for _, bad := range []Paths{
		{Runtimes: "/h:x/runtimes", Root: "/p/a"}, {Runtimes: "/h", Root: "/p:a"},
		{Runtimes: "/h", Root: "/p", Requires: []string{"/q:r"}},
	} {
		if _, err := Environment(nil, bad); err == nil {
			t.Errorf("%+v: a folder that splits PATH must be refused", bad)
		}
	}
}

func script(t *testing.T, content string) string {
	t.Helper()
	dir := testrepo.Dir(t)
	file := filepath.Join(dir, "program")
	if err := os.WriteFile(file, []byte("#!/bin/sh\n"+content+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestVersion(t *testing.T) {
	for name, test := range map[string]struct{ program, content, want string }{
		"with a v":           {"node", `echo v22.1.0`, "22.1.0"},
		"after the name":     {"python3", `echo "Python 3.12.1"`, "3.12.1"},
		"on standard error":  {"python", `echo "Python 2.7.18" >&2`, "2.7.18"},
		"with control codes": {"ruby", `printf '\033[31mruby\007 3.3.0\033[0m\n'`, "3.3.0"},
		"Go":                 {"go", `[ "$1" = version ] && echo "go version go1.27.5 x/y"`, "1.27.5"},
		"not Go":             {"jq", `[ "$1" = --version ] && echo jq-1.7.1`, "1.7.1"},
		"no number":          {"bun", `echo unknown`, ""},
		"it fails":           {"deno", `echo 1.2.3; exit 1`, ""},
	} {
		got, err := Version(context.Background(), test.program, script(t, test.content))
		if got != test.want || (err == nil) != (test.want != "") {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
}

func TestVersionOfAProgramThatHangs(t *testing.T) {
	old := versionLimit
	versionLimit = time.Second
	defer func() { versionLimit = old }()

	child := filepath.Join(testrepo.Dir(t), "child")
	program := script(t, `sleep 30 & echo $! > "`+child+`"; wait`)
	start := time.Now()
	if _, err := Version(context.Background(), "node", program); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("%v", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("it took %v", took)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(testrepo.Read(t, child)))
	if err != nil {
		t.Fatal(err)
	}
	// The killed process stays a moment until the system takes it over.
	for deadline := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the process %d that the program started still runs", pid)
		}
	}
}

func TestInterpreter(t *testing.T) {
	for first, want := range map[string]string{
		"#!/bin/sh":                          "/bin/sh",
		"#!/usr/bin/env node":                "node",
		"#!/usr/bin/env -S bun run":          "bun",
		"#! /usr/bin/env A=1 python3 -u":     "python3",
		"#!/usr/bin/env":                     "",
		"#!":                                 "",
		"# node":                             "",
		"#!" + strings.Repeat(" ", 600) + "": "",
	} {
		file := filepath.Join(t.TempDir(), "f")
		if err := os.WriteFile(file, []byte(first+"\nrest\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := interpreter(file); got != want || err != nil {
			t.Errorf("%q: %q %v, want %q", first, got, err, want)
		}
	}
}

func TestHookCommands(t *testing.T) {
	var found []string
	hookCommands(map[string]any{"PreToolUse": []any{map[string]any{"matcher": "x", "hooks": []any{
		map[string]any{"command": `"node" a.js`}, map[string]any{"command": "uv", "args": []any{"run"}},
		map[string]any{"command": "  "}, map[string]any{"command": 1},
	}}}}, func(name string) { found = append(found, name) })
	slices.Sort(found)
	if !slices.Equal(found, []string{"node", "uv"}) {
		t.Errorf("%v", found)
	}
}

// A portable hook names one program, and a server of another layout names it as before.
func TestNeedsOfPortablePackages(t *testing.T) {
	testrepo.Isolate(t)
	dir := testrepo.Dir(t)
	testrepo.Write(t, store.PackageDir(dir, "m", "a", "1"), map[string]string{"plugin.json": "{}"})
	component := func(kind, declaration string) pkgformat.Component {
		return pkgformat.Component{Kind: kind, Declaration: jsontext.Value(declaration)}
	}
	needs, err := Needs(store.Snapshot{Dir: dir, Marketplace: pkgformat.Marketplace{
		Name: "m",
		Packages: []pkgformat.Package{{Name: "a", Version: "1", Components: []pkgformat.Component{
			component("portable-hook", `{"command":"deno"}`),
			component("mcp-server", `{"type":"stdio","command":"uvx"}`),
			component("broken-server", `"node"`),
		}}},
	}})
	if err != nil || !slices.Equal(needs, []string{"uvx", "deno"}) {
		t.Errorf("%v %v", needs, err)
	}
}
