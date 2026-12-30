package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestHistoryWriterProcess(t *testing.T) {
	dir := os.Getenv("BEECH_TEST_HISTORY_DIR")
	if dir == "" {
		return
	}
	n, err := strconv.Atoi(os.Getenv("BEECH_TEST_HISTORY_COUNT"))
	if err != nil {
		t.Fatal(err)
	}
	for range n {
		(Store{dir: dir}).RecordActivity(HookActivity, ActivityOK, time.Now())
	}
}

func TestHistoryRetentionAndClear(t *testing.T) {
	ctx := context.Background()
	home := Store{dir: filepath.Join(t.TempDir(), "beech")}
	home.RecordActivity(HookActivity, ActivityOK, time.Now())
	if _, err := os.Stat(home.Dir()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("disabled recording created Beech state: %v", err)
	}
	if err := home.SetRecording(ctx, true); err != nil {
		t.Fatal(err)
	}
	run := func(clear bool) {
		t.Helper()
		var children []*exec.Cmd
		for range 4 {
			child := exec.Command(os.Args[0], "-test.run=^TestHistoryWriterProcess$")
			child.Env = append(os.Environ(), "BEECH_TEST_HISTORY_DIR="+home.Dir(), "BEECH_TEST_HISTORY_COUNT=6",
				"GORACE=atexit_sleep_ms=0")
			child.Stderr = os.Stderr
			if err := child.Start(); err != nil {
				t.Fatal(err)
			}
			children = append(children, child)
			t.Cleanup(func() { _ = child.Process.Kill() })
		}
		if clear {
			if err := home.ClearHistory(ctx); err != nil {
				t.Fatal(err)
			}
		}
		for _, child := range children {
			if err := child.Wait(); err != nil {
				t.Fatal(err)
			}
		}
	}
	read := func() ActivityHistory {
		t.Helper()
		history, err := home.History()
		if err != nil {
			t.Fatal(err)
		}
		return history
	}
	run(false)
	if got := len(read().Events); got != 24 {
		t.Fatalf("concurrent writers recorded %d events", got)
	}
	for range historyLimit + 1 {
		home.RecordActivity(SourceApproval, ActivityDeclined, time.Now())
	}
	history := read()
	if len(history.Events) != historyLimit || history.Events[0].Kind != SourceApproval {
		t.Fatalf("history retained %d events including older kinds", len(history.Events))
	}
	run(true)
	for _, event := range read().Events {
		if event.Kind != HookActivity {
			t.Fatal("a pre-clear event reappeared")
		}
	}
	// A later event confirms that recording continues and that the replacement stays private.
	home.RecordActivity(UpstreamCall, ActivityOK, time.Now())
	info, err := os.Stat(home.historyPath("history.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("history mode: %v, %v", info, err)
	}
	count := len(read().Events)
	if err := home.SetRecording(ctx, false); err != nil {
		t.Fatal(err)
	}
	home.RecordActivity(SourceApproval, ActivityOK, time.Now())
	if after := read(); after.Recording || len(after.Events) != count {
		t.Fatal("turning recording off changed retained events or allowed a new event")
	}
}
