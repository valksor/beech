package hooks

import (
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/selfupdate"
)

func TestDetachedHookKeepsBundleLock(t *testing.T) {
	later := with(command("later"), map[string]any{"async": true})
	w := newWorld(t, map[string]plugin{"a": hooked(t, map[string][]group{
		"PreToolUse": {{Hooks: []map[string]any{later}}},
	})})
	w.does("later", `while [ ! -f "$HOME/finish" ]; do sleep 0.02; done
echo done >"$HOME/finished"`)
	finish := func() {
		if err := os.WriteFile(filepath.Join(w.home, "finish"), nil, 0o600); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(finish)
	input, err := json.Marshal(w.event("PreToolUse", bash("ls")))
	if err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(executable)
	parent, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(parent.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		t.Fatal(errors.Join(err, parent.Close()))
	}
	ctx := selfupdate.WithLock(t.Context(), parent)
	_, err = Run(ctx, Request{
		Client: ClaudeCode, Input: input, Env: w.env, Clean: func(text string) string { return text },
		Caller: catalog.Caller{Dir: w.dir, Role: scope.DefaultRole},
	})
	if err := errors.Join(err, parent.Close()); err != nil {
		t.Fatal(err)
	}

	updater, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = updater.Close() }()
	exclusive := func() error { return syscall.Flock(int(updater.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) }
	if err := exclusive(); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatalf("the detached hook did not keep the bundle locked: %v", err)
	}
	finish()
	w.settle()
	if got := w.read("finished"); got != "done" {
		t.Fatalf("hook did not finish: %q", got)
	}
	wait := time.Now().Add(5 * time.Second)
	for {
		err := exclusive()
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(wait) {
			t.Fatalf("the bundle remained locked after the hook: %v", err)
		}
		time.Sleep(time.Millisecond)
	}
}
