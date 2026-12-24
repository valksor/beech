package host

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// watched makes the host look for changes often.
func watched(t *testing.T) {
	t.Helper()
	before := watchStep
	watchStep = 5 * time.Millisecond
	t.Cleanup(func() { watchStep = before })
}

// rule replaces config.json at once, as Beech does, so that no look reads half a file.
func (w *world) rule(members string) {
	w.t.Helper()
	data := `{"version":1,"secret_store":"file","rules":[{"name":"beds","directory":"` + w.dir + `",` + members + `}]}`
	if err := store.WriteFile(filepath.Join(w.beech, "config.json"), []byte(data)); err != nil {
		w.t.Fatal(err)
	}
}

// changes are the sessions of a "changed" notice, by handle.
func changedSessions(t *testing.T, got answered) map[string]map[string]any {
	t.Helper()
	result := map[string]map[string]any{}
	list, _ := got.Params["sessions"].([]any)
	for _, entry := range list {
		session := entry.(map[string]any)
		result[session["handle"].(string)] = session
	}
	return result
}

func TestChangedNamesWhatASessionLost(t *testing.T) {
	watched(t)
	w := newWorld(t)
	w.rule(`"packages":["beds@garden","seeds@garden"]`)
	c := dial(t)
	s := w.session(c, `,"commands":true`)
	other := w.session(c, "")
	c.call("command", s.of(`,"name":"seeds:sow"`))

	// Nothing of this is a change for a session.
	w.rule(`"packages":["seeds@garden","beds@garden"]`)
	w.rule(`"packages":["beds@garden"],"off":["seeds@garden/command/frost"]`)

	// A change that comes while Beech looks can be told in two notices.
	got := changedSessions(t, c.notice("changed"))
	for got[s.handle] == nil || got[other.handle] == nil {
		maps.Copy(got, changedSessions(t, c.notice("changed")))
	}
	for _, one := range []made{s, other} {
		if !strings.Contains(quoted(t, got[one.handle]["removed"]), "seeds@garden/command/sow") {
			t.Fatalf("%v", got)
		}
	}
	if quoted(t, got[s.handle]["loaded_and_removed"]) != `["seeds@garden/command/sow"]` ||
		quoted(t, got[other.handle]["loaded_and_removed"]) != `[]` {
		t.Errorf("%v", got)
	}

	// The change of the host itself is answered, and not told again.
	c.notices = nil
	c.call("session", `{"action":"change","handle":"`+s.handle+`","off":["beds@garden/skill/watering"]}`)
	c.call("session", `{"action":"end","handle":"`+other.handle+`"}`)
	w.rule(`"packages":["beds@garden","seeds@garden"]`)
	got = changedSessions(t, c.notice("changed"))
	if len(got) != 1 || got[s.handle] == nil ||
		!strings.Contains(quoted(t, got[s.handle]["added"]), "seeds@garden/command/sow") ||
		strings.Contains(quoted(t, got[s.handle]), "watering") {
		t.Errorf("%v", got)
	}
}

func TestChangedSaysNothingWithoutADifference(t *testing.T) {
	watched(t)
	w := newWorld(t)
	c := dial(t)
	w.session(c, "")
	// A rule of another folder gives this session nothing.
	w.configure(`"rules":[{"name":"beds","directory":"` + w.dir + `","packages":["beds@garden"]},
		{"name":"else","directory":"` + testrepo.Dir(t) + `","packages":["seeds@garden"]}]`)
	time.Sleep(20 * watchStep)
	c.call("session", `{"action":"new","directory":`+quoted(t, w.dir)+`}`)
	if slices.ContainsFunc(c.notices, func(a answered) bool { return a.Method == "changed" }) {
		t.Errorf("%v", c.notices)
	}
}

func TestChangedNamesTheChildOfAChangedParent(t *testing.T) {
	watched(t)
	w := newWorld(t)
	c := dial(t)
	parent := w.session(c, "")
	child := c.call("session", `{"action":"new","parent":"`+parent.handle+`"}`)
	handle := child["handle"].(string)
	c.call("session", `{"action":"change","handle":"`+parent.handle+`","off":["beds@garden/skill/watering"]}`)
	got := changedSessions(t, c.notice("changed"))
	if len(got) != 1 || got[handle] == nil || !strings.Contains(quoted(t, got[handle]["removed"]), "watering") {
		t.Errorf("%v", got)
	}
}
