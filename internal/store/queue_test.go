package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/valksor/beech/internal/testrepo"
)

func TestCleanupOfQueues(t *testing.T) {
	testrepo.Isolate(t)
	store := open(t)
	t.Cleanup(func() { now = time.Now })
	// served has a worker, and left has none.
	served, left := store.Queue("served"), store.Queue("left")
	for _, queue := range []Queue{served, left} {
		worker, full, err := queue.Add(t.Context(), []byte("{}"), 1)
		if err != nil || full || worker == nil {
			t.Fatal(worker, full, err)
		}
		if queue == left {
			if err := worker.Close(); err != nil {
				t.Fatal(err)
			}
			continue
		}
		defer func() {
			if err := worker.Close(); err != nil {
				t.Error(err)
			}
		}()
	}
	// A second entry is over the limit of one, and starts no second worker.
	if worker, full, err := served.Add(t.Context(), []byte("{}"), 1); err != nil || !full || worker != nil {
		t.Fatal(worker, full, err)
	}
	there := func() (result []string) {
		for _, queue := range []Queue{served, left} {
			if _, err := os.Stat(queue.Folder()); err == nil {
				result = append(result, filepath.Base(queue.Folder()))
			}
		}
		return result
	}
	for _, test := range []struct {
		after time.Duration
		want  int
	}{{23 * time.Hour, 2}, {25 * time.Hour, 1}} {
		now = func() time.Time { return time.Now().Add(test.after) }
		if err := store.Cleanup(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := there(); len(got) != test.want || got[0] != filepath.Base(served.Folder()) {
			t.Errorf("after %s: %v", test.after, got)
		}
	}
}
