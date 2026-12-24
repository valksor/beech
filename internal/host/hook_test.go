package host

import (
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

func TestFieldsOfAnEvent(t *testing.T) {
	w := newWorld(t)
	w.configure(`"rules":[{"name":"beds","directory":"` + w.dir + `","packages":["notes@garden"]}]`)
	c := dial(t)
	s := w.session(c, `,"session_id":"spring"`)
	kept := func(more string) map[string]any {
		t.Helper()
		testrepo.Write(t, w.home, map[string]string{"kept": ""})
		c.call("hook", s.of(more))
		return parsed(t, testrepo.Read(t, w.home+"/kept")).(map[string]any)
	}
	after := `,"event":"PostToolUse","tool":"Bash","input":{"command":"ls"}`
	got := kept(after + `,"result":{"stdout":"x"}`)
	if quoted(t, got["tool_response"]) != `{"stdout":"x"}` || got["beech_truncated"] != nil || got["session_id"] != "spring" {
		t.Errorf("%v", got)
	}
	got = kept(after + `,"truncated":true`)
	if got["beech_truncated"] != true || quoted(t, got["tool_response"]) != `{}` {
		t.Errorf("truncated: %v", got)
	}
	got = kept(`,"event":"Stop","message":"done"`)
	if got["last_assistant_message"] != "done" || got["stop_hook_active"] != false || got["cwd"] != w.dir {
		t.Errorf("stop: %v", got)
	}
	if got = kept(`,"event":"Stop","continued":true,"agent":"sower"`); got["stop_hook_active"] != true ||
		got["agent_type"] != "sower" {
		t.Errorf("continued: %v", got)
	}
	got = kept(`,"event":"CwdChanged","directory":"/before","cwd":"` + w.dir + `"`)
	if got["old_cwd"] != "/before" || got["new_cwd"] != w.dir {
		t.Errorf("folder: %v", got)
	}

	large := strings.Repeat("x", resultLimit)
	for more, want := range map[string]string{
		after + `,"result":"` + large + `"`:                codeTooLarge,
		after + `,"result":"x","truncated":true`:           codeBadRequest,
		after + `,"truncated":"yes"`:                       codeBadRequest,
		after + `,"prompt":"x"`:                            codeBadRequest,
		after + `,"call_id":7`:                             codeBadRequest,
		after + `,"cwd":"beds"`:                            codeBadRequest,
		after + `,"cwd":7`:                                 codeBadRequest,
		``:                                                 codeBadRequest,
		`,"event":"PostCompact"`:                           codeUnknownEvent,
		`,"event":"PreToolUse","tool":"Bash"`:              codeBadRequest,
		`,"event":"PreToolUse","input":{}`:                 codeBadRequest,
		`,"event":"PreToolUse","tool":"","input":{}`:       codeBadRequest,
		`,"event":"PreToolUse","tool":"Bash","input":"ls"`: codeToolShape,
		`,"event":"Stop","continued":"yes"`:                codeBadRequest,
		`,"event":"Stop","truncated":true`:                 codeBadRequest,
	} {
		if got := c.ask("hook", s.of(more)); got.code() != want {
			t.Errorf("%.100s: %.300s", more, got.raw)
		}
	}
	if got := c.ask("hook", `{"event":"Stop"}`); got.code() != codeBadRequest {
		t.Errorf("%s", got.raw)
	}
}

func TestPatchThatCannotBeRead(t *testing.T) {
	w := newWorld(t)
	c := dial(t)
	s := w.session(c, `,"client":"codex"`)
	got := c.ask("hook", s.of(`,"event":"PreToolUse","tool":"apply_patch","input":{"command":"not a patch"}`))
	if got.code() != codeToolShape {
		t.Errorf("a patch that cannot be read must not pass: %s", got.raw)
	}
}
