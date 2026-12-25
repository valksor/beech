package main

import (
	"encoding/json/jsontext"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	sessions "github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/testrepo"
)

// Each way that Beech starts a program for a session that requires the sandbox is confined, also without a rule, and
// none starts when the grant is above what the host accepts. The same session without the option reaches all.
func TestSessionThatRequiresTheSandbox(t *testing.T) {
	beech, dir, all := attempting(t)
	data := filepath.Join(beech, "data", "garden", "seeds")
	own := filepath.Join(beech, "servers", "shed", "own")
	source := sourceOf(t, "garden").Address
	key := filepath.Join(os.Getenv("HOME"), "key")
	settings := config.Config{
		Version: 1, SecretStore: "file",
		Rules: []config.Rule{{Name: "beds", Directory: dir, Packages: []string{"seeds@garden"},
			Items: []string{"server/shed"}}},
		OwnServers: map[string]jsontext.Value{"shed": jsontext.Value(`{"command":"sh","args":["-c",` +
			`"if cat '` + key + `' >/dev/null 2>&1; then printf open; else printf closed; fi >own"]}`)},
		Programs: map[string]config.Program{"try": {
			Source: source, Package: "seeds@garden", Command: []string{"sh", "scripts/try.sh", "declared"},
		}},
	}
	script := func() string { return filepath.Join(seeds(t, dir).Root, "scripts", "try.sh") }
	ways := []struct {
		name  string
		files []string
		start func() string
	}{
		{"a hook and an async hook", []string{filepath.Join(data, "hook"), filepath.Join(data, "async")}, func() string {
			run := command(t, "hook", "claude-code")
			run.Dir, run.Stdin = dir, strings.NewReader(hookEvent(dir))
			output, _ := run.CombinedOutput() // reason: the files say what happened
			return string(output)
		}},
		{"a stdio server", []string{filepath.Join(data, "server")}, func() string {
			return called(t, dir, "load", map[string]any{"name": "almanac"})
		}},
		{"headersHelper", []string{filepath.Join(data, "helper")}, func() string {
			return called(t, dir, "load", map[string]any{"name": "weather"})
		}},
		{"beech run", []string{filepath.Join(data, "run")}, func() string {
			stdout, stderr, _ := beechIn(t, dir, "run", "seeds", "--", "sh", script(), "run") // reason: as above
			return stdout + stderr
		}},
		{"the run tool", []string{filepath.Join(data, "tool")}, func() string {
			return called(t, dir, "run", map[string]any{
				"package": "seeds", "command": []string{"sh", script(), "tool"},
			}, "--run-tool")
		}},
		{"a declared program", []string{filepath.Join(data, "declared")}, func() string {
			return called(t, dir, catalog.ProgramPrefix+"try", map[string]any{}, "--tools", "direct")
		}},
		{"a server that a person added", []string{own}, func() string {
			return called(t, dir, "load", map[string]any{"name": "shed"})
		}},
	}
	for _, test := range []struct {
		name    string
		session sessions.Session
		grant   *config.Grant
		// want is what each program of the package reaches, or empty when it does not start.
		want string
	}{
		{name: "without the option", want: all},
		{name: "required", session: sessions.Session{Sandbox: sessions.Required}, want: " nothing"},
		{name: "above the maximum", session: sessions.Session{Sandbox: sessions.Required}, grant: &config.Grant{Git: true}},
		{name: "within the maximum", want: " git", grant: &config.Grant{Git: true},
			session: sessions.Session{Sandbox: sessions.Required, MaxGrants: config.Grant{Git: true}}},
	} {
		settings.Grants = nil
		if test.grant != nil {
			test.grant.Source = source
			settings.Grants = map[string]config.Grant{"seeds@garden": *test.grant}
		}
		writeConfig(t, beech, settings)
		test.session.Directory = dir
		handle, _ := madeSession(t, test.session)
		t.Setenv(sessions.Env, handle)
		for _, way := range ways {
			want := test.want
			// The server of a person only tries the key, and the grant of a package does not reach it.
			if way.files[0] == own {
				want = "closed"
				if test.session.Sandbox != sessions.Required {
					want = "open"
				}
			}
			for _, file := range way.files {
				if err := os.RemoveAll(file); err != nil {
					t.Fatal(err)
				}
			}
			output := way.start()
			if want != "" {
				for _, file := range way.files {
					if got := outcome(t, file, output); got != want {
						t.Errorf("%s, %s: %s is %s", test.name, way.name, filepath.Base(file), got)
					}
				}
				continue
			}
			noWorker(t, beech)
			for _, file := range way.files {
				if got := testrepo.Read(t, file); got != "" {
					t.Errorf("%s, %s: it ran and said %s", test.name, way.name, got)
				}
			}
			// The hook is not required, so only its failure says why.
			if !strings.Contains(output, "needs more than the host of the session accepts: --git") {
				t.Errorf("%s, %s: %s", test.name, way.name, output)
			}
		}
		noWorker(t, beech)
	}
}

// noWorker waits until each worker has removed its queue, which it does at its end.
func noWorker(t *testing.T, beech string) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		queues, err := filepath.Glob(filepath.Join(beech, "queue", strings.Repeat("?", 32)))
		if err != nil {
			t.Fatal(err)
		}
		if len(queues) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("a worker is left: %v", queues)
		}
	}
}
