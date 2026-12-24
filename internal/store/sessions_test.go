package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/valksor/beech/internal/testrepo"
)

func TestCleanupOfSessions(t *testing.T) {
	testrepo.Isolate(t)
	s, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	day := 24 * time.Hour
	at := func(age time.Duration) string { return time.Now().Add(-age).UTC().Format(time.RFC3339) }
	// write writes a session folder. A negative age leaves the value out.
	write := func(name string, created, ended, used time.Duration) {
		t.Helper()
		dir := s.SessionDir(name)
		content := fmt.Sprintf(`{"created":%q}`, at(created))
		if ended >= 0 {
			content = fmt.Sprintf(`{"created":%q,"ended":%q}`, at(created), at(ended))
		}
		testrepo.Write(t, dir, map[string]string{SessionFile: content})
		if used >= 0 {
			testrepo.Write(t, dir, map[string]string{SessionUsed: ""})
			moment := time.Now().Add(-used)
			if err := os.Chtimes(filepath.Join(dir, SessionUsed), moment, moment); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A session stays 30 days after its end, which is its last use and 30 days more when nobody ended it.
	write("new", 0, -1, -1)
	write("used", 90*day, -1, 59*day)
	write("unused", 61*day, -1, -1)
	write("old-use", 90*day, -1, 61*day)
	write("ended-lately", 90*day, 29*day, 0)
	write("ended-long-ago", 90*day, 31*day, 0)
	testrepo.Write(t, s.SessionDir("broken"), map[string]string{SessionFile: "{"})
	for name, age := range map[string]time.Duration{"being-made": 0, "left-by-a-crash": 2 * day} {
		if err := os.MkdirAll(s.SessionDir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		moment := time.Now().Add(-age)
		if err := os.Chtimes(s.SessionDir(name), moment, moment); err != nil {
			t.Fatal(err)
		}
	}
	calls := func(name string) string { return filepath.Join(s.SessionDir(name), SessionCalls) }
	for name, age := range map[string]time.Duration{"new": 0, "used": 2 * day} {
		testrepo.Write(t, calls(name), map[string]string{"one.json": "{}"})
		moment := time.Now().Add(-age)
		if err := os.Chtimes(calls(name), moment, moment); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Cleanup(context.Background()); err != nil {
		t.Fatal(err)
	}
	dirs, err := s.SessionDirs()
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, dir := range dirs {
		left = append(left, filepath.Base(dir))
	}
	slices.Sort(left)
	if want := []string{"being-made", "broken", "ended-lately", "new", "used"}; !slices.Equal(left, want) {
		t.Errorf("left %q, want %q", left, want)
	}
	if _, err := os.Stat(filepath.Join(calls("new"), "one.json")); err != nil {
		t.Errorf("the new answers of a session are gone: %v", err)
	}
	if _, err := os.Stat(calls("used")); !os.IsNotExist(err) {
		t.Errorf("the old answers of a session stay: %v", err)
	}
}
