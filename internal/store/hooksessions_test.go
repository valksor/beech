package store

import (
	"testing"
	"time"

	"github.com/valksor/beech/internal/testrepo"
)

func TestHookSessions(t *testing.T) {
	testrepo.Isolate(t)
	store := open(t)
	t.Cleanup(func() { now = time.Now })
	one, two := store.HookSession("one"), store.HookSession("two")
	for _, mark := range []string{"a", "b"} {
		if err := one.Mark(mark); err != nil {
			t.Fatal(err)
		}
	}
	if err := one.Unmark("b"); err != nil || one.Unmark("absent") != nil {
		t.Fatal(err)
	}
	if !one.Has("a") || one.Has("b") || two.Has("a") {
		t.Error("the marks are wrong")
	}
	if err := store.KeepCall("call", "one"); err != nil || store.CallSession("call") != "one" || store.CallSession("no") != "" {
		t.Error("the call is wrong", err)
	}
	for _, test := range []struct {
		after        time.Duration
		call, marked bool
	}{{23 * time.Hour, true, true}, {25 * time.Hour, false, true}, {SessionLife + time.Hour, false, false}} {
		now = func() time.Time { return time.Now().Add(test.after) }
		if err := store.Cleanup(t.Context()); err != nil {
			t.Fatal(err)
		}
		if (store.CallSession("call") != "") != test.call || one.Has("a") != test.marked {
			t.Errorf("after %s", test.after)
		}
	}
	if two.Mark("a") != nil || two.End() != nil || two.End() != nil || two.Has("a") {
		t.Error("the end does not end the session")
	}
}
