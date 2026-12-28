package secrets

import (
	"maps"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

func TestRename(t *testing.T) {
	s := opened(t, "file")
	other := bound
	other.Variable = "OTHER"
	set(t, s, bound, odd)
	set(t, s, other, "stays")
	next := bound
	next.Package = "plots"
	if err := s.Rename(ctx, map[Binding]Binding{bound: next}); err != nil {
		t.Fatal(err)
	}
	private(t, s)
	if values := got(t, s, next); !maps.Equal(values, map[string]string{"TOKEN": odd}) {
		t.Errorf("%q", values)
	}
	if values := got(t, s, bound); !maps.Equal(values, map[string]string{"OTHER": "stays"}) {
		t.Errorf("%q", values)
	}
	// A second run has nothing to do, and a value that is there is never replaced.
	if err := s.Rename(ctx, map[Binding]Binding{bound: next}); err != nil {
		t.Error(err)
	}
	taken := next
	taken.Variable = "OTHER"
	set(t, s, taken, "first")
	before := testrepo.Read(t, s.file())
	if err := s.Rename(ctx, map[Binding]Binding{other: taken}); err == nil {
		t.Error("want a refusal")
	}
	if testrepo.Read(t, s.file()) != before {
		t.Error("the file changed")
	}
}

// The binding is part of the encryption, so a sealed value opens under its new name only if it was sealed again.
func TestSealedAgain(t *testing.T) {
	key := make([]byte, 32)
	next := bound
	next.Package = "plots"
	sealed, err := seal(key, bound, odd)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := open(key, Entry{Binding: next, Sealed: sealed}); err == nil {
		t.Fatal("a value opened for another package")
	}
	value, err := open(key, Entry{Binding: bound, Sealed: sealed})
	if err != nil {
		t.Fatal(err)
	}
	if sealed, err = seal(key, next, value); err != nil {
		t.Fatal(err)
	}
	if value, err := open(key, Entry{Binding: next, Sealed: sealed}); err != nil || value != odd {
		t.Errorf("%q %v", value, err)
	}
}
