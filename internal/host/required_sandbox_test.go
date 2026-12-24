package host

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

const (
	covering = `,"events":["PreToolUse"],"tools":["*"]`
	confined = covering + `,"sandbox":"required"`
	guarded  = `,"required":[{"hook":"beds@garden/hook/PreToolUse:guard.sh","events":[{"event":"PreToolUse"}]}]`
)

// sandboxed is newWorld on a computer that can confine a program.
func sandboxed(t *testing.T) *world {
	t.Helper()
	if err := sandbox.Available(); err != nil {
		t.Skip(err)
	}
	return newWorld(t)
}

func (w *world) source() string {
	w.t.Helper()
	home, err := store.Open()
	if err != nil {
		w.t.Fatal(err)
	}
	found, err := home.Source("garden")
	if err != nil {
		w.t.Fatal(err)
	}
	return found.Address
}

// approve turns "beds" on with the further members of the rule, and approves the grant for it.
func (w *world) approve(rule string, grant config.Grant) {
	w.t.Helper()
	grant.Source = w.source()
	w.configure(`"rules":[{"name":"beds","directory":"` + w.dir + `","packages":["beds@garden"]` + rule + `}],` +
		`"grants":` + quoted(w.t, map[string]config.Grant{"beds@garden": grant}))
}

// own is a file in the private home of "beds", which is HOME of its confined hooks.
func (w *world) own(name string) string {
	return filepath.Join(w.beech, "sandbox", "package", "garden", "beds", "home", name)
}

func (w *world) guards() int { return strings.Count(testrepo.Read(w.t, w.own("guard.count")), "x") }

// call sends one tool call, and gives the answer and the result of the one hook.
func call(c *talk, s made) (answer map[string]any, result string) {
	c.t.Helper()
	answer = c.call("hook", s.of(`,"event":"PreToolUse","tool":"Bash","input":{"command":"ls"}`))
	ran := answer["hooks"].([]any)
	if len(ran) != 1 {
		c.t.Fatalf("%v", answer)
	}
	return answer, ran[0].(map[string]any)["result"].(string)
}

func TestEachKindAboveTheMaximum(t *testing.T) {
	w := sandboxed(t)
	testrepo.Write(t, w.home, map[string]string{"notes/a": "a"})
	c := dial(t)
	for name, grant := range map[string]config.Grant{
		"git":            {Git: true},
		"read":           {Read: []string{"~/notes"}},
		"write":          {Write: []string{"~/notes"}},
		"programs":       {Programs: []string{"sh"}},
		"an origin":      {Network: config.Network{Origins: []string{"https://example.invalid"}}},
		"all network":    {Network: config.Network{All: true}},
		"decide":         {Decide: true},
		"here-documents": {HereDocuments: true},
	} {
		most := `,"max_grants":` + quoted(t, grant)

		// A hook that no rule requires does not start, and a person is told.
		w.approve("", grant)
		got := c.call("session", `{"action":"new","directory":`+quoted(t, w.dir)+confined+`}`)
		above := "beds@garden/hook/PreToolUse:guard.sh does not start: its package needs more than \"max_grants\": " +
			grant.Flags()
		if !slices.Contains(got["problems"].([]any), any(above)) {
			t.Errorf("%s: %v", name, got["problems"])
		}
		before := w.guards()
		answer, result := call(c, made{got["handle"].(string), ""})
		if result != "failed" || answer["decision"] != "none" || w.guards() != before ||
			!strings.Contains(answer["message"].(string), "needs more than the host of the session accepts: ") {
			t.Errorf("%s above: ran %d times: %v", name, w.guards()-before, answer)
		}
		within := w.session(c, confined+most)
		if answer, result := call(c, within); result != "none" || w.guards() != before+1 {
			t.Errorf("%s within: ran %d times: %v", name, w.guards()-before, answer)
		}

		// A required one refuses the session, and says what is above.
		w.approve(guarded, grant)
		refused := c.ask("session", `{"action":"new","directory":`+quoted(t, w.dir)+confined+`}`)
		want := `{"hooks":[{"above":` + quoted(t, grant) + `,"hook":"beds@garden/hook/PreToolUse:guard.sh"}]}`
		if refused.code() != codeNeedsSandbox || quoted(t, refused.Error.Data) != want {
			t.Errorf("%s, required: %s, want %s", name, refused.raw, want)
		}
		w.session(c, confined+most)
	}
}

func TestRequiredHookWhoseGrantGrows(t *testing.T) {
	w := sandboxed(t)
	w.approve(guarded, config.Grant{})
	c := dial(t)
	s := w.session(c, confined)
	if answer, result := call(c, s); result != "none" || answer["decision"] != "none" || w.guards() != 1 {
		t.Errorf("%v", answer)
	}
	w.approve(guarded, config.Grant{Git: true})
	answer, result := call(c, s)
	if result != "failed" || answer["decision"] != "deny" || w.guards() != 1 ||
		!strings.Contains(answer["reason"].(string), "--git") {
		t.Errorf("%v", answer)
	}
}

// The session and a rule of a person both confine, and only what both give is open.
func TestSessionAndRuleTogether(t *testing.T) {
	w := sandboxed(t)
	testrepo.Write(t, w.home, map[string]string{"notes/a": "a", "key": "planted"})
	said := filepath.Join(w.beech, "data", "garden", "beds", "said")
	probe := `for f in '` + filepath.Join(w.home, "notes", "a") + `' '` + filepath.Join(w.home, "key") + `'; do
if cat "$f" >/dev/null 2>&1; then printf 'open '; else printf 'closed '; fi; done >"$CLAUDE_PLUGIN_DATA/said"
`
	w.does("guard", probe)
	testrepo.Write(t, w.own(""), map[string]string{"guard": probe})
	c := dial(t)
	rule := `,"sandbox":["beds@garden"]`
	notes := config.Grant{Read: []string{"~/notes"}}
	for name, test := range map[string]struct {
		rule, session string
		grant         config.Grant
		// want is empty when the hook does not start.
		want string
	}{
		"neither":                          {session: covering, want: "open open "},
		"the session":                      {session: confined, want: "closed closed "},
		"the rule, with its grant":         {rule: rule, session: covering, grant: notes, want: "open closed "},
		"the rule, above the maximum":      {rule: rule, session: confined, grant: notes},
		"the rule, within the maximum":     {rule: rule, session: confined + `,"max_grants":{"read":["~/notes"]}`, grant: notes, want: "open closed "},
		"a maximum that gives more":        {rule: rule, session: confined + `,"max_grants":{"read":["~/key"]}`, want: "closed closed "},
		"the session, within, and no rule": {session: confined + `,"max_grants":{"read":["~/"]}`, grant: notes, want: "open closed "},
	} {
		w.approve(test.rule, test.grant)
		if err := os.RemoveAll(said); err != nil {
			t.Fatal(err)
		}
		answer, _ := call(c, w.session(c, test.session))
		if got := testrepo.Read(t, said); got != test.want {
			t.Errorf("%s: %q, want %q: %v", name, got, test.want, answer)
		}
	}
}

func TestSandboxParams(t *testing.T) {
	w := sandboxed(t)
	c := dial(t)
	new := func(more string) string { return `{"action":"new","directory":` + quoted(t, w.dir) + more + `}` }
	required := `,"sandbox":"required","max_grants":`
	for _, more := range []string{
		`,"sandbox":"wished"`,
		`,"max_grants":{"git":true}`,
		required + `{"colour":true}`,
		required + `{"git":"yes"}`,
		required + `{"source":"elsewhere"}`,
		required + `{"read":["notes"]}`,
		required + `{"write":["notes"]}`,
		required + `{"programs":["bin/git"]}`,
		required + `{"network":"some"}`,
		required + `{"network":["example.invalid"]}`,
		required + `{"network":["all"]}`,
	} {
		if got := c.ask("session", new(more)); got.code() != codeBadRequest {
			t.Errorf("%s: %s", more, got.raw)
		}
	}

	most := `{"decide":true,"git":true,"here_documents":true,"network":["https://example.invalid"],` +
		`"programs":["git"],"read":["~/notes"],"write":["./out"]}`
	s := w.session(c, required+most)
	// Neither can be made weaker, and another connection gets both back.
	for _, more := range []string{`,"sandbox":""`, `,"sandbox":"required"`, `,"max_grants":{}`} {
		if got := c.ask("session", `{"action":"change","handle":"`+s.handle+`"`+more+`}`); got.code() != codeBadRequest {
			t.Errorf("%s: %s", more, got.raw)
		}
	}
	c.call("session", `{"action":"change","handle":"`+s.handle+`","person":true}`)
	again := dial(t).call("session", `{"action":"attach","handle":"`+s.handle+`","key":"`+s.key+`"}`)
	if again["sandbox"] != "required" || quoted(t, again["max_grants"]) != most {
		t.Errorf("%v", again)
	}
	plain := w.session(c, "")
	got := c.call("session", `{"action":"attach","handle":"`+plain.handle+`"}`)
	if got["sandbox"] != "" || quoted(t, got["max_grants"]) != "{}" {
		t.Errorf("%v", got)
	}
}

func TestComputerWithoutSandbox(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only the sandbox program of macOS can be replaced from here")
	}
	w := sandboxed(t)
	w.approve("", config.Grant{})
	c := dial(t)
	s := w.session(c, confined)
	real := sandbox.Program
	t.Cleanup(func() { sandbox.Program = real })
	sandbox.Program = filepath.Join(w.home, "nothing")
	got := c.ask("session", `{"action":"new","directory":`+quoted(t, w.dir)+confined+`}`)
	if got.code() != codeSandboxNotReady || !strings.Contains(got.Error.Message, "the sandbox of the system is missing") {
		t.Errorf("%s", got.raw)
	}
	// A session that was made before runs nothing unconfined.
	if answer, result := call(c, s); result != "failed" || w.guards() != 0 {
		t.Errorf("%v", answer)
	}
	w.session(c, covering)
}

func TestCatalogNamesWhatNeedsMore(t *testing.T) {
	content := files()
	content["seeds/.mcp.json"] = `{"mcpServers":{"almanac":{"command":"almanac"},` +
		`"web":{"type":"http","url":"https://example.invalid/mcp"}}}`
	w := newWorldOf(t, content)
	if err := sandbox.Available(); err != nil {
		t.Skip(err)
	}
	source := w.source()
	w.configure(`"rules":[{"name":"beds","directory":"` + w.dir +
		`","packages":["beds@garden","seeds@garden","notes@garden"]}],"programs":{"keep":{"source":` + quoted(t, source) +
		`,"package":"notes@garden","command":["sh","h/keep.sh"]}},"grants":` + quoted(t, map[string]config.Grant{
		"seeds@garden": {Source: source, Network: config.Network{All: true}},
		"notes@garden": {Source: source, Git: true},
	}))
	c := dial(t)
	for _, test := range []struct{ session, server, program string }{
		{session: ""},
		{session: confined, server: `{"network":"all"}`, program: `{"git":true}`},
		{session: confined + `,"max_grants":{"git":true}`, server: `{"network":"all"}`},
		{session: confined + `,"max_grants":{"git":true,"network":"all"}`},
	} {
		s := w.session(c, test.session)
		got := c.call("catalog", s.of(""))
		above := map[string]string{}
		for _, item := range got["items"].([]any) {
			entry := item.(map[string]any)
			above[entry["ref"].(string)] = ""
			if needs, ok := entry["needs_sandbox"]; ok {
				above[entry["ref"].(string)] = quoted(t, needs)
			}
		}
		for ref, want := range map[string]string{
			"beds@garden/skill/watering":  "",
			"seeds@garden/command/sow":    "",
			"seeds@garden/server/almanac": test.server,
			// It is only an address, so nothing of it is a program.
			"seeds@garden/server/web":   "",
			"notes@garden/program/keep": test.program,
		} {
			if found, listed := above[ref]; !listed || found != want {
				t.Errorf("%s: %s is listed %v with %q, want %q", test.session, ref, listed, found, want)
			}
		}
		stopped := strings.Contains(quoted(t, got["problems"]), "notes@garden/hook/Stop:keep.sh does not start")
		if stopped != (test.program != "") {
			t.Errorf("%s: %v", test.session, got["problems"])
		}
	}
}

// A child, and a child of that, are confined as the parent, and none of them can accept more.
func TestChildOfASessionWithTheSandbox(t *testing.T) {
	w := sandboxed(t)
	w.approve("", config.Grant{Git: true})
	c := dial(t)
	for most, want := range map[string]string{"": "failed", `,"max_grants":{"git":true}`: "none"} {
		parent := w.session(c, confined+most)
		if got := c.ask("session", `{"action":"new","parent":"`+parent.handle+`","max_grants":{"git":true}}`); got.code() !=
			codeBadRequest {
			t.Errorf("%s", got.raw)
		}
		child, _ := childOf(t, c, parent, "")
		grandchild, _ := childOf(t, c, child, "")
		for _, s := range []made{child, grandchild} {
			before := w.guards()
			_, result := call(c, s)
			// The private home shows that the hook was confined.
			if ran := w.guards() - before; result != want || (ran == 1) != (want == "none") {
				t.Errorf("%q: %s after %d runs", most, result, ran)
			}
		}
	}
	w.approve(guarded, config.Grant{})
	parent := w.session(c, confined)
	w.approve(guarded, config.Grant{Git: true})
	if got := c.ask("session", `{"action":"new","parent":"`+parent.handle+`"}`); got.code() != codeNeedsSandbox {
		t.Errorf("%s", got.raw)
	}
}

// Only the hooks of the project that Beech runs in a session are named as above the maximum.
func TestProjectHooksAboveTheMaximum(t *testing.T) {
	w := sandboxed(t)
	testrepo.Write(t, w.dir, map[string]string{".claude/settings.json": `{"hooks":{` +
		`"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"true"}]}],` +
		`"PostToolUse":[{"hooks":[{"type":"unknown","command":"true"}]}]}}`})
	project := func(more string) {
		w.configure(`"projects":[{"directory":` + quoted(t, w.dir) + `,"sandbox":true,"grant":{"git":true}` + more + `}]`)
	}
	c := dial(t)
	const above = ` does not start: the project needs more than "max_grants": --git`
	named := func(session string) []string {
		t.Helper()
		got := c.call("session", `{"action":"new","directory":`+quoted(t, w.dir)+session+`}`)
		s := made{got["handle"].(string), got["key"].(string)}
		var result []string
		for _, problems := range []any{got["problems"], c.call("catalog", s.of(""))["problems"]} {
			for _, problem := range problems.([]any) {
				if name, found := strings.CutSuffix(problem.(string), above); found {
					result = append(result, name)
				}
			}
		}
		return result
	}
	codex := confined + `,"client":"codex"`
	project(`,"hooks":"on"`)
	for name, test := range map[string]struct {
		session string
		listed  bool
	}{
		"a client of Codex":      {session: codex, listed: true},
		"no client":              {session: confined, listed: true},
		"Claude Code runs it":    {session: confined + `,"client":"claude-code"`},
		"within the maximum":     {session: codex + `,"max_grants":{"git":true}`},
		"no sandbox is required": {session: covering + `,"client":"codex"`},
	} {
		got := named(test.session)
		// Once for the new session, and once for its catalog. The hook of an unknown type is not one that would run.
		if test.listed != (len(got) == 2 && strings.HasPrefix(got[0], "project/hook/PreToolUse")) ||
			!test.listed && len(got) > 0 {
			t.Errorf("%s: %q", name, got)
		}
	}
	project(`,"hooks":"pinned","pinned":{}`)
	if got := named(codex); len(got) > 0 {
		t.Errorf("not approved: %q", got)
	}
	w.configure(`"projects":[]`)
	if got := named(codex); len(got) > 0 {
		t.Errorf("not switched on: %q", got)
	}
}
