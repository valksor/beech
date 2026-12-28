package host

import (
	"strings"
	"testing"
)

// The hooks of a skill follow the session of the handle, also when the host gave no ID.
func TestHooksOfASkillInASessionOfAHost(t *testing.T) {
	content := files()
	content["beds/skills/up/SKILL.md"] = "---\ndescription: Up\nhooks:\n  PreToolUse:\n    - matcher: Bash\n      hooks:\n" +
		"        - type: command\n          command: exit 2\n---\nUp.\n"
	w := newWorldOf(t, content)
	c := dial(t)
	first, second := w.session(c, `,"commands":true`), w.session(c, "")
	guarded := func(s made) bool {
		t.Helper()
		answer := c.call("hook", s.of(`,"event":"PreToolUse","tool":"Bash","input":{"command":"ls"}`))
		return answer["decision"] == "deny"
	}
	if guarded(first) {
		t.Error("before the load")
	}
	if text := w.loaded(first, "beds:up", ""); strings.Contains(text, "do not run") {
		t.Error(text)
	}
	if !guarded(first) || guarded(second) {
		t.Error("after the load")
	}
	c.call("hook", first.of(`,"event":"SessionEnd"`))
	if guarded(first) {
		t.Error("after the end")
	}
	got := c.call("command", first.of(`,"key":"`+first.key+`","name":"beds:up","arguments":""`))
	if got["status"] != "prompt" || !guarded(first) {
		t.Errorf("after a command: %v", got)
	}
}
