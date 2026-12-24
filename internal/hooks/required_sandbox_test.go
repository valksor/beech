package hooks

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// The queue runs a hook after the end of its session, and "beech hook" can hold an ended or a broken handle. Each
// stays in the sandbox that the session requires.
func TestRequiredSandboxAfterTheSession(t *testing.T) {
	if err := sandbox.Available(); err != nil {
		t.Skip(err)
	}
	later := map[string]any{"async": true}
	bed := hooked(t, map[string][]group{
		"PreToolUse":  {on("", "probe")},
		"PostToolUse": {{Hooks: []map[string]any{with(command("wait"), later), with(command("probe"), later)}}},
	})
	bed["h/wait.sh"] = "cat >/dev/null\nwhile [ ! -f \"$CLAUDE_PLUGIN_DATA/release\" ]; do sleep 0.01; done\n"
	bed["h/probe.sh"] = `cat >/dev/null
if cat "$(cat "$CLAUDE_PLUGIN_DATA/key")" >/dev/null 2>&1; then got=open; else got=closed; fi
printf %s $got >"$CLAUDE_PLUGIN_DATA/said.part"
mv "$CLAUDE_PLUGIN_DATA/said.part" "$CLAUDE_PLUGIN_DATA/said"
`
	w := newWorld(t, map[string]plugin{"bed": bed})
	data := filepath.Join(w.beech, "data", "garden", "bed")
	said, release := filepath.Join(data, "said"), filepath.Join(data, "release")
	planted := filepath.Join(w.home, "planted")
	testrepo.Write(t, w.home, map[string]string{"planted": "planted"})
	testrepo.Write(t, data, map[string]string{"key": planted})
	// A failed test must not leave a hook that waits.
	t.Cleanup(func() { testrepo.Write(t, data, map[string]string{"release": ""}) })

	answered := func(how, want string) {
		t.Helper()
		for deadline := time.Now().Add(30 * time.Second); testrepo.Read(t, said) == ""; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: the hook did not answer", how)
			}
		}
		if got := testrepo.Read(t, said); got != want {
			t.Errorf("%s: %q, want %q", how, got, want)
		}
		for _, file := range []string{said, release} {
			if err := os.RemoveAll(file); err != nil {
				t.Fatal(err)
			}
		}
	}
	end := func(folder string) {
		if err := session.End(context.Background(), folder); err != nil {
			t.Fatal(err)
		}
	}
	spoil := func(folder string) {
		testrepo.Write(t, folder, map[string]string{store.SessionFile: "{"})
	}
	required := session.Session{Sandbox: session.Required, MaxGrants: config.Grant{Git: true}}
	for name, test := range map[string]struct {
		content session.Session
		after   func(folder string)
		want    string
		// client is what "beech hook" gets with the handle afterwards.
		client string
	}{
		"without the option":        {after: end, want: "open", client: "open"},
		"ended":                     {content: required, after: end, want: "closed", client: "closed"},
		"a file that is not read":   {content: required, after: spoil, want: "closed", client: "closed"},
		"not strict, and then lost": {after: spoil, want: "open", client: "closed"},
	} {
		// Without an ID, a hook that cannot block does not run.
		test.content.ID = "spring"
		handle, folder := w.stored(test.content)
		w.host(handle, "PostToolUse", bash("ls"))
		test.after(folder)
		testrepo.Write(t, data, map[string]string{"release": ""})
		answered(name+", queued", test.want)
		w.settle()

		if _, err := w.client(context.Background(), handle, "PreToolUse", bash("ls")); err != nil {
			t.Fatal(err)
		}
		answered(name+", beech hook", test.client)
	}
	// A handle that no session has is as none.
	if _, err := w.client(context.Background(), "bs_nothing", "PreToolUse", bash("ls")); err != nil {
		t.Fatal(err)
	}
	answered("unknown", "open")
}
