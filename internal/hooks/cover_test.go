package hooks

import (
	"slices"
	"testing"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
)

func TestSendAndCoverage(t *testing.T) {
	w := newWorld(t, map[string]plugin{"beds": hooked(t, map[string][]group{
		"PreToolUse":   {on("Bash|Write", "guard")},
		"PostToolUse":  {on("Read", "note")},
		"SessionStart": {on("", "soil")},
	})})
	rule := w.rule("beds")
	rule.Required = []config.Required{
		required("beds@garden/hook/PreToolUse:guard.sh", config.HookEvent{Event: "PreToolUse", Matcher: "Bash|Write"}),
	}
	w.rules(rule)
	view := catalog.Resolve(catalog.Caller{Dir: w.dir, Role: scope.DefaultRole})
	events := []string{"PreToolUse", "PostToolUse", "SessionStart", "Stop"}
	entry := func(covered ...string) func(string) bool {
		return func(event string) bool { return slices.Contains(covered, event) }
	}
	full := entry("PreToolUse", "PostToolUse", "SessionStart")
	gap := func(tool string) Gap { return Gap{"beds@garden/hook/PreToolUse:guard.sh", "PreToolUse", tool} }
	for name, test := range map[string]struct {
		events, tools []string
		entry         func(string) bool
		send          Send
		gaps          []Gap
	}{
		"no entry": {events: events, tools: []string{"*"}, entry: entry(),
			send: Send{[]string{"PostToolUse", "PreToolUse", "SessionStart"}, []string{"*"}}},
		// Only the host can ask a person, so it gets the calls before they run also with the entry.
		"with the entry": {events: events, tools: []string{"*"}, entry: full,
			send: Send{[]string{"PreToolUse"}, []string{"*"}}},
		"an entry without one event": {events: events, tools: []string{"*"}, entry: entry("PreToolUse", "PostToolUse"),
			send: Send{[]string{"PreToolUse", "SessionStart"}, []string{"*"}}},
		"named tools": {events: events, tools: []string{"Bash", "Write", "Read", "Glob", "mcp__beech__search"}, entry: entry(),
			send: Send{[]string{"PostToolUse", "PreToolUse", "SessionStart"}, []string{"Bash", "Read", "Write"}}},
		"a tool is missing": {events: events, tools: []string{"Bash"}, entry: entry(),
			send: Send{[]string{"PreToolUse", "SessionStart"}, []string{"Bash"}}, gaps: []Gap{gap("Write")}},
		"a tool is missing, with the entry": {events: events, tools: []string{"Bash"}, entry: full,
			send: Send{[]string{"PreToolUse"}, []string{"Bash"}}},
		"no event": {events: []string{"SessionStart"}, tools: []string{"*"}, entry: entry(),
			send: Send{[]string{"SessionStart"}, []string{}}, gaps: []Gap{gap("Bash|Write")}},
		"no event, with the entry": {entry: full, send: Send{[]string{}, []string{}}},
		"nothing":                  {entry: entry(), send: Send{[]string{}, []string{}}, gaps: []Gap{gap("Bash|Write")}},
	} {
		send, gaps := Cover(view, Reach{Events: test.events, Tools: test.tools, Entry: test.entry})
		if !slices.Equal(send.Events, test.send.Events) || !slices.Equal(send.Tools, test.send.Tools) ||
			send.Events == nil || send.Tools == nil || !slices.Equal(gaps, test.gaps) {
			t.Errorf("%s: %+v %+v", name, send, gaps)
		}
	}

	// A hook for each tool needs "*".
	rule.Required = []config.Required{required("beds@garden/hook/PreToolUse:guard.sh")}
	w.rules(rule)
	view = catalog.Resolve(catalog.Caller{Dir: w.dir, Role: scope.DefaultRole})
	for tools, want := range map[string]int{"Bash": 2, "*": 0} {
		_, gaps := Cover(view, Reach{Events: []string{"PreToolUse"}, Tools: []string{tools}, Entry: entry()})
		if len(gaps) != want {
			t.Errorf("%s: %+v", tools, gaps)
		}
	}
}
