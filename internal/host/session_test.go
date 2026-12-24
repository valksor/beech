package host

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/testrepo"
)

// both turns on both packages.
func (w *world) both() {
	w.configure(`"rules":[{"name":"beds","directory":"` + w.dir + `","packages":["beds@garden","seeds@garden"]}],
		"roles":{"writer":{"all":true,"write":true},"idle":{}}`)
}

// listed are the references of the catalog of the session.
func listed(c *talk, s made) []string {
	var result []string
	for _, item := range c.call("catalog", s.of(""))["items"].([]any) {
		result = append(result, item.(map[string]any)["ref"].(string))
	}
	return result
}

func TestSessionThatIsRefused(t *testing.T) {
	w := newWorld(t)
	w.both()
	c := dial(t)
	new := func(more string) string { return `{"action":"new","directory":` + quoted(t, w.dir) + more + `}` }
	for params, want := range map[string]string{
		`{}`:                                     codeBadRequest,
		`{"action":"drop"}`:                      codeBadRequest,
		`{"action":"new"}`:                       codeBadRequest,
		`{"action":"new","directory":"beds"}`:    codeBadRequest,
		`{"action":"new","directory":"/absent"}`: codeBadRequest,
		new(`,"handle":"x"`):                     codeBadRequest,
		new(`,"colour":"x"`):                     codeBadRequest,
		new(`,"person":"yes"`):                   codeBadRequest,
		new(`,"client":"other"`):                 codeBadRequest,
		new(`,"hook_failure":"allow"`):           codeBadRequest,
		new(`,"sandbox":"wished"`):               codeBadRequest,
		new(`,"tools":[""]`):                     codeBadRequest,
		new(`,"off":["beds"]`):                   codeBadRequest,
		new(`,"off":["beds@garden/skill/a/b"]`):  codeBadRequest,
		new(`,"sandbox":"required"`):             codeSandboxNotReady,
		new(`,"role":"absent"`):                  codeUnknownRole,
		new(`,"events":["PostCompact"]`):         codeUnknownEvent,
		new(`,"parent":"bs_x"`):                  codeBadRequest,
		new(`,"read_only":true`):                 codeBadRequest,
		`{"action":"new","parent":"bs_x"}`:       codeUnknownSession,
		`{"action":"attach"}`:                    codeBadRequest,
		`{"action":"attach","handle":"bs_x"}`:    codeUnknownSession,
		`{"action":"end","handle":"bs_x"}`:       codeUnknownSession,
	} {
		got := c.ask("session", params)
		if got.code() != want {
			t.Errorf("%s: %s", params, got.raw)
		}
	}
	// A fault of the store has no handle and no key.
	testrepo.Write(t, w.beech, map[string]string{"sessions": "a file"})
	if got := c.ask("session", new("")); got.code() != codeInternal || strings.Contains(got.raw, "bs_") {
		t.Errorf("%s", got.raw)
	}
}

func TestKeyAndEnd(t *testing.T) {
	w := newWorld(t)
	maker := dial(t)
	s, other := w.session(maker, ""), w.session(maker, "")
	stranger := dial(t)
	requests := map[string]func(made, string) string{
		"change": func(s made, key string) string {
			return `{"action":"change","handle":"` + s.handle + `","person":true` + key + `}`
		},
		"attach":  func(s made, key string) string { return `{"action":"attach","handle":"` + s.handle + `"` + key + `}` },
		"end":     func(s made, key string) string { return `{"action":"end","handle":"` + s.handle + `"` + key + `}` },
		"catalog": func(s made, key string) string { return s.of(key) },
		"hook":    func(s made, key string) string { return s.of(`,"event":"SessionEnd"` + key) },
	}
	method := func(name string) string {
		if name == "catalog" || name == "hook" {
			return name
		}
		return "session"
	}
	var seen []string
	for name, params := range requests {
		for _, key := range []string{"", `,"key":"bk_wrong"`, `,"key":"` + other.key + `"`} {
			got := stranger.ask(method(name), params(s, key))
			seen = append(seen, got.raw)
			if got.code() != codeWrongKey {
				t.Errorf("%s %s: %s", name, key, got.raw)
			}
		}
	}
	// The connection that made a session needs no key, and a wrong one is still refused.
	if got := maker.ask("session", requests["change"](s, `,"key":"bk_wrong"`)); got.code() != codeWrongKey {
		t.Errorf("%s", got.raw)
	}
	maker.call("session", requests["change"](s, ""))
	// "attach" with the key makes the session one of the connection.
	attached := stranger.call("session", requests["attach"](s, `,"key":"`+s.key+`"`))
	if attached["directory"] != w.dir || attached["person"] != true || attached["role"] != "" ||
		attached["environment"].(map[string]any)["BEECH_SESSION"] != s.handle {
		t.Errorf("%v", attached)
	}
	stranger.call("catalog", s.of(""))

	stranger.call("session", requests["end"](s, ""))
	// A second end changes nothing.
	stranger.call("session", requests["end"](s, ""))
	for _, name := range []string{"change", "attach", "catalog", "hook"} {
		got := maker.ask(method(name), requests[name](s, ""))
		seen = append(seen, got.raw)
		if got.code() != codeEndedSession {
			t.Errorf("%s after the end: %s", name, got.raw)
		}
	}
	maker.call("catalog", other.of(""))

	// The key and the handle are in no error and in no file.
	secrets := []string{s.key[3:], other.key[3:], s.handle[3:], other.handle[3:]}
	err := filepath.WalkDir(w.beech, func(file string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			seen = append(seen, file+" "+testrepo.Read(t, file))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range seen {
		if slices.ContainsFunc(secrets, func(secret string) bool { return strings.Contains(text, secret) }) {
			t.Errorf("a key or a handle is in %q", text)
		}
	}
}

func TestOffList(t *testing.T) {
	w := newWorld(t)
	w.both()
	c := dial(t)
	full := w.session(c, `,"commands":true`)
	all := listed(c, full)
	for off, gone := range map[string][]string{
		`beds@garden`:                      {"beds@garden/skill/watering"},
		`beds@garden/skill/watering`:       {"beds@garden/skill/watering"},
		`seeds@garden/command/sow`:         {"seeds@garden/command/sow"},
		`seeds@garden/server/almanac`:      {"seeds@garden/server/almanac"},
		`seeds@garden/server/almanac/read`: nil,
		`beds@garden/hook/guard.sh`:        nil,
	} {
		less := w.session(c, `,"off":["`+off+`"]`)
		want := slices.DeleteFunc(slices.Clone(all), func(ref string) bool { return slices.Contains(gone, ref) })
		if got := listed(c, less); !slices.Equal(got, want) {
			t.Errorf("%s: %q", off, got)
		}
		// The first session in the same directory keeps all.
		if got := listed(c, full); !slices.Equal(got, all) {
			t.Errorf("%s: the other session: %q", off, got)
		}
	}
	// A hook that is off does not run for the session.
	quiet := w.session(c, `,"off":["beds@garden/hook/PreToolUse:guard.sh"]`)
	event := `,"event":"PreToolUse","tool":"Bash","input":{"command":"rm -rf beds"}`
	if got := c.call("hook", quiet.of(event)); got["decision"] != "none" {
		t.Errorf("off: %v", got)
	}
	if got := c.call("hook", full.of(event)); got["decision"] != "deny" {
		t.Errorf("on: %v", got)
	}
	named := c.call("session", `{"action":"new","directory":`+quoted(t, w.dir)+
		`,"off":["beds@garden/skill/absent","server/weather","server/weather/read","absent@garden"]}`)
	if problems := named["problems"].([]any); len(problems) != 4 {
		t.Errorf("%v", problems)
	}

	// "change" says what the session loses of what it loaded, and only "change" turns it on again.
	c.call("command", full.of(`,"name":"beds:watering"`))
	change := func(more string) map[string]any {
		return c.call("session", `{"action":"change","handle":"`+full.handle+`"`+more+`}`)
	}
	removed := func(result map[string]any) string { return quoted(t, result["removed"]) }
	if got := removed(change(`,"off":["beds@garden"]`)); got != `["beds@garden/skill/watering"]` {
		t.Errorf("%s", got)
	}
	if got := removed(change(`,"off":[]`)); got != `[]` || !slices.Equal(listed(c, full), all) {
		t.Errorf("%s", got)
	}
	if got := change(`,"role":"idle"`); len(got["removed"].([]any)) != 1 || len(listed(c, full)) != 0 {
		t.Errorf("%v", got)
	}
	if change(`,"role":""`); !slices.Equal(listed(c, full), all) {
		t.Error("the role stays")
	}
	for more, want := range map[string]string{``: codeBadRequest, `,"role":"absent"`: codeUnknownRole} {
		got := c.ask("session", `{"action":"change","handle":"`+full.handle+`"`+more+`}`)
		if got.code() != want {
			t.Errorf("%q: %s", more, got.raw)
		}
	}
}

// require turns on "beds" with the guard as a required hook.
func (w *world) require(more string) {
	w.configure(`"rules":[{"name":"beds","directory":"` + w.dir + `","packages":["beds@garden"],
		"required":[{"hook":"beds@garden/hook/PreToolUse:guard.sh","events":[{"event":"PreToolUse","matcher":"Bash"}]}]}]` + more)
}

func TestRequiredHook(t *testing.T) {
	w := newWorld(t)
	w.require("")
	c := dial(t)
	new := `{"action":"new","directory":` + quoted(t, w.dir)
	missing := func(tool string) string {
		return `{"missing":[{"event":"PreToolUse","hook":"beds@garden/hook/PreToolUse:guard.sh","tool":"` + tool + `"}]}`
	}
	for params, want := range map[string]string{
		`}`:                           "Bash",
		`,"events":["SessionStart"]}`: "Bash",
		`,"events":["PreToolUse"]}`:   "Bash",
		`,"events":["PreToolUse"],"tools":["Write"]}`: "Bash",
	} {
		got := c.ask("session", new+params)
		if got.code() != codeNotCovered || quoted(t, got.Error.Data) != missing(want) {
			t.Errorf("%s: %s", params, got.raw)
		}
	}
	covered := `,"events":["PreToolUse"],"tools":["Bash"]`
	s := w.session(c, covered)
	for _, off := range []string{"beds@garden", "beds@garden/hook/guard.sh", "beds@garden/hook/PreToolUse:guard.sh"} {
		for _, params := range []string{
			new + covered + `,"off":["` + off + `"]}`,
			`{"action":"change","handle":"` + s.handle + `","off":["` + off + `"]}`,
		} {
			if got := c.ask("session", params); got.code() != codeRequiredHook {
				t.Errorf("%s: %s", off, got.raw)
			}
		}
	}
	// A change that uncovers the hook is refused too, and changes nothing.
	if got := c.ask("session", `{"action":"change","handle":"`+s.handle+`","tools":[]}`); got.code() != codeNotCovered {
		t.Errorf("%s", got.raw)
	}
	attach := `{"action":"attach","handle":"` + s.handle + `"}`
	if got := c.call("session", attach); quoted(t, got["tools"]) != `["Bash"]` {
		t.Errorf("%v", got)
	}

	// The rule can get stricter after the session was made.
	w.configure(`"rules":[{"name":"beds","directory":"` + w.dir + `","packages":["beds@garden"],
		"required":[{"hook":"beds@garden/hook/PreToolUse:guard.sh","events":[{"event":"PreToolUse"}]}]}]`)
	if got := c.ask("session", attach); got.code() != codeNotCovered {
		t.Errorf("%s", got.raw)
	}
}

// entry connects a profile of Claude Code, and writes its hook entry as "beech connect" prints it.
func (w *world) entry(rules string) (folder string) {
	w.t.Helper()
	folder = testrepo.Dir(w.t)
	w.configure(rules + `,"profiles":[{"client":"claude-code","directory":"` + folder + `"}]`)
	setup, err := connect.PrepareHooks(config.Profile{Client: config.ClientClaude, Directory: folder})
	if err != nil {
		w.t.Fatal(err)
	}
	testrepo.Write(w.t, folder, map[string]string{"settings.json": setup.Entry})
	return folder
}

func TestSendWithTheEntryOfTheClient(t *testing.T) {
	w := newWorld(t)
	folder := w.entry(`"rules":[{"name":"beds","directory":"` + w.dir + `","packages":["beds@garden"],
		"required":[{"hook":"beds@garden/hook/PreToolUse:guard.sh","events":[{"event":"PreToolUse","matcher":"Bash"}]}]}]`)
	c := dial(t)
	ask := func(more string) map[string]any {
		t.Helper()
		return c.call("session", `{"action":"new","directory":`+quoted(t, w.dir)+more+`}`)
	}
	send := func(result map[string]any) string { return quoted(t, result["send"]) }
	entry := `,"client":"claude-code","client_hooks":true,"profile":` + quoted(t, folder)
	all := `,"events":["SessionStart","PreToolUse"],"tools":["*"]`
	// The entry runs the required hook, so the host needs no event. Only it can ask a person before a call.
	if got := ask(entry); send(got) != `{"events":[],"tools":[]}` || len(got["problems"].([]any)) != 0 {
		t.Errorf("%v", got)
	}
	if got := ask(entry + all); send(got) != `{"events":["PreToolUse"],"tools":["*"]}` {
		t.Errorf("%v", got)
	}
	id := config.Profile{Client: config.ClientClaude, Directory: folder}.ID()
	byID := `,"client":"claude-code","client_hooks":true,"profile":"` + id + `"` + all
	if got := ask(byID); send(got) != `{"events":["PreToolUse"],"tools":["*"]}` {
		t.Errorf("%v", got)
	}
	// Without the entry, the host sends each event that has a hook.
	for _, more := range []string{
		`,"client":"claude-code","client_hooks":false,"profile":` + quoted(t, folder),
		`,"client":"claude-code","client_hooks":true,"profile":"absent"`,
		`,"client":"codex","client_hooks":true,"profile":` + quoted(t, folder),
	} {
		got := ask(more + all)
		if send(got) != `{"events":["PreToolUse","SessionStart"],"tools":["*"]}` {
			t.Errorf("%s: %v", more, got)
		}
		if strings.Contains(more, "true") == (len(got["problems"].([]any)) == 0) {
			t.Errorf("%s: %v", more, got["problems"])
		}
	}
	// An entry that lost its hooks covers nothing.
	testrepo.Write(t, folder, map[string]string{"settings.json": "{}"})
	got := c.ask("session", `{"action":"new","directory":`+quoted(t, w.dir)+entry+`}`)
	if got.code() != codeNotCovered {
		t.Errorf("%s", got.raw)
	}
}

func TestSessionWritesNothingOnAnError(t *testing.T) {
	w := newWorld(t)
	c := dial(t)
	c.ask("session", `{"action":"new","directory":`+quoted(t, w.dir)+`,"role":"absent"}`)
	if _, err := os.Stat(filepath.Join(w.beech, "sessions")); !os.IsNotExist(err) {
		t.Error("a refused session is stored", err, context.Background().Err())
	}
}

// A host can support what Beech does not run, but only of what the session gets.
func TestComponentsForTheHost(t *testing.T) {
	w := newWorld(t)
	w.configure(`"rules":[{"name":"bees","directory":"` + w.dir + `","packages":["beds@garden","bees@garden"]}],
		"roles":{"idle":{},"hives":{"packages":["bees@garden"]},"beds":{"packages":["beds@garden"]}}`)
	c := dial(t)
	for more, want := range map[string]int{
		"":                       1,
		`,"role":"hives"`:        1,
		`,"role":"beds"`:         0,
		`,"role":"idle"`:         0,
		`,"off":["bees@garden"]`: 0,
		`,"off":["beds@garden"]`: 1,
	} {
		found := c.call("catalog", w.session(c, more).of(""))["not_run"].([]any)
		if len(found) != want {
			t.Fatalf("%s: %v", more, found)
		}
		if want == 0 {
			continue
		}
		got := found[0].(map[string]any)
		if got["package"] != "bees@garden" || got["kind"] != "lsp-server" || got["name"] != "comb" ||
			got["file"] != ".lsp.json" || quoted(t, got["declaration"]) != `{"command":"comb"}` {
			t.Errorf("%s: %v", more, got)
		}
	}
}
