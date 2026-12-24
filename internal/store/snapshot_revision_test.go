package store

import "testing"

func TestRevision(t *testing.T) {
	snapshot := Snapshot{Commits: []Commit{{Source: "a", Commit: "1"}, {Source: "b", Commit: "2", Package: "beds"}}}
	for pkg, want := range map[string]string{"beds": "2", "tools": "1"} {
		if got := snapshot.Revision(pkg); got != want {
			t.Errorf("the revision of %s is %q, want %q", pkg, got, want)
		}
	}
	if got := (Snapshot{}).Revision("beds"); got != "" {
		t.Errorf("without commits the revision is %q", got)
	}
}
