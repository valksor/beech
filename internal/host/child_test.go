package host

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

func kept(t *testing.T, more string) *world {
	t.Helper()
	w := newWorld(t)
	w.configure(more + `"rules":[{"name":"beds","directory":"` + w.dir + `",` +
		`"packages":["beds@garden","keepers@garden","bees@garden"],"items":["server/almanac"]}]`)
	return w
}

// childOf makes a child of the session with the further params.
func childOf(t *testing.T, c *talk, parent made, more string) (made, map[string]any) {
	t.Helper()
	got := c.call("session", `{"action":"new","parent":"`+parent.handle+`"`+more+`}`)
	return made{got["handle"].(string), got["key"].(string)}, got
}

// kinds are the references of the items of a session of one kind.
func (c *talk) kinds(t *testing.T, s made, kind string) []string {
	t.Helper()
	result := []string{}
	for _, item := range c.call("catalog", s.of(""))["items"].([]any) {
		if entry := item.(map[string]any); entry["kind"] == kind {
			result = append(result, entry["ref"].(string))
		}
	}
	return result
}

func TestNamesOfTheToolsOfAnAgent(t *testing.T) {
	const almanac, twin = "seeds@garden/server/almanac", "twin@garden/server/almanac"
	w := kept(t, "")
	w.configure(`"rules":[{"name":"beds","directory":"` + w.dir + `",` +
		`"packages":["beds@garden","keepers@garden","bees@garden","pair@garden"]}]`)
	c := dial(t)
	parent := w.session(c, "")
	if found := c.kinds(t, parent, "server"); len(found) != 3 {
		t.Fatalf("the parent has %q", found)
	}

	// A server of a dependency, with each form of its name. Nothing needs "bees", and no server is "nothing".
	child, got := childOf(t, c, parent, `,"agent":"keepers:keeper"`)
	if quoted(t, got["unresolved"]) != `["mcp__plugin_bees_hum","mcp__nothing__x"]` {
		t.Errorf("unresolved %v", got["unresolved"])
	}
	if found := c.kinds(t, child, "server"); !slices.Equal(found, []string{almanac}) {
		t.Errorf("servers %q", found)
	}
	if found := c.kinds(t, child, "skill"); len(found) != 0 {
		t.Errorf("skills without the tool Skill: %q", found)
	}
	if got["model"] != "opus" || quoted(t, got["client_tools"]) != `{"allowed":["Read","Bash(git *)"],"disallowed":[]}` {
		t.Errorf("%v %v", got["model"], got["client_tools"])
	}

	// The short name fits two servers, and the full one still fits its own.
	child, got = childOf(t, c, parent, `,"agent":"pair:both"`)
	if quoted(t, got["unresolved"]) != `["mcp__almanac__tides"]` {
		t.Errorf("unresolved %v", got["unresolved"])
	}
	if found := c.kinds(t, child, "server"); !slices.Equal(found, []string{twin}) {
		t.Errorf("servers %q", found)
	}
}

func TestAChildSession(t *testing.T) {
	w := kept(t, "")
	c := dial(t)
	parent := w.session(c, `,"hook_failure":"deny","events":["PreToolUse"],"tools":["*"]`)
	child, got := childOf(t, c, parent, `,"agent":"keepers:plain"`)
	want := w.loaded(parent, "keepers:plain", "")
	if got["brief"] != want || !strings.Contains(want, "Help with ") || got["client_tools"] == nil ||
		quoted(t, got["client_tools"]) != `{"disallowed":[]}` || quoted(t, got["unresolved"]) != `[]` {
		t.Errorf("%v\nload: %q", got, want)
	}
	if quoted(t, got["send"]) != `{"events":["PreToolUse"],"tools":["*"]}` {
		t.Errorf("%v", got["send"])
	}
	plain, bare := childOf(t, c, parent, "")
	if bare["brief"] != nil || bare["client_tools"] != nil {
		t.Errorf("without an agent: %v", bare)
	}

	// The strict option of the parent is that of the child.
	w.does("guard", "exit 1\n")
	event := `,"event":"PreToolUse","tool":"Bash","input":{"command":"ls"}`
	if got := c.call("hook", plain.of(event)); got["decision"] != "deny" {
		t.Errorf("%v", got)
	}
	w.does("guard", "")

	other := dial(t)
	for params, code := range map[string]string{
		`{"action":"new","parent":"` + parent.handle + `"}`:                                       codeWrongKey,
		`{"action":"new","parent":"` + parent.handle + `","parent_key":"bk_other"}`:               codeWrongKey,
		`{"action":"new","parent":"bs_x","parent_key":"` + parent.key + `"}`:                      codeUnknownSession,
		`{"action":"new","parent":"` + parent.handle + `","parent_key":"` + parent.key + `"}`:     "",
		`{"action":"new","parent":"` + parent.handle + `","tools":["*"],"parent_key":"x"}`:        codeBadRequest,
		`{"action":"new","parent":"` + parent.handle + `","hook_failure":"","parent_key":"x"}`:    codeBadRequest,
		`{"action":"change","handle":"` + child.handle + `","key":"` + child.key + `","role":""}`: codeBadRequest,
	} {
		if got := other.ask("session", params); got.code() != code {
			t.Errorf("%s: %s", params, got.raw)
		}
	}
	if got := c.ask("session", `{"action":"new","parent":"`+parent.handle+`","agent":"keepers:absent"}`); got.code() !=
		codeUnknownItem {
		t.Errorf("%s", got.raw)
	}
	// What the parent turns off later is off for the child, and a child can only turn off more.
	c.call("session", `{"action":"change","handle":"`+parent.handle+`","off":["beds@garden/skill/watering"]}`)
	if found := c.kinds(t, plain, "skill"); len(found) != 0 {
		t.Errorf("%q", found)
	}
	c.call("session", `{"action":"change","handle":"`+plain.handle+`","off":[]}`)
	if found := c.kinds(t, plain, "skill"); len(found) != 0 {
		t.Errorf("after the change of the child: %q", found)
	}
	grandchild, _ := childOf(t, c, plain, "")

	c.call("session", `{"action":"end","handle":"`+parent.handle+`"}`)
	for _, s := range []made{child, plain, grandchild} {
		if got := c.ask("catalog", s.of("")); got.code() != codeEndedSession {
			t.Errorf("%s", got.raw)
		}
	}
}

func TestAHostThatStartsHelpersItself(t *testing.T) {
	w := kept(t, "")
	c := dial(t)
	const sentence = "Start your own helper with the tool spawn."
	for helper, want := range map[string]string{"": "Help with ", sentence: sentence} {
		testrepo.Write(t, w.home, map[string]string{"task": ""})
		s := w.session(c, `,"session_id":"spring","helper":"`+helper+`"`)
		got := w.loaded(s, "keepers:plain", "")
		if !strings.Contains(got, want) || helper != "" && got != sentence {
			t.Errorf("%q: %q", helper, got)
		}
		if ran := testrepo.Read(t, filepath.Join(w.home, "task")) != ""; ran != (helper == "") {
			t.Errorf("%q: the Task hook ran: %v", helper, ran)
		}
	}
}
