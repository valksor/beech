package host

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testlogin"
	"github.com/valksor/beech/internal/testrepo"
)

// gated adds the server "shed", which needs a login, and returns its login service.
func gated(t *testing.T) (*world, *testlogin.Garden) {
	t.Helper()
	w := newWorld(t)
	g := testlogin.New(t)
	w.configure(`"own_servers":{"shed":{"type":"http","url":"` + g.URL + `"}},` +
		`"rules":[{"name":"beds","directory":"` + w.dir + `","packages":["beds@garden"],"items":["server/shed"]}]`)
	return w, g
}

// noLoginText fails when a token, a code or the state of an attempt is in the text.
func noLoginText(t *testing.T, g *testlogin.Garden, text, address string) {
	t.Helper()
	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range append(g.Planted(), parsed.Query().Get("state")) {
		if secret != "" && strings.Contains(text, secret) {
			t.Errorf("%q is in %s", secret, text)
		}
	}
}

type beginning struct{ attempt, address string }

func (c *talk) begin(t *testing.T) beginning {
	t.Helper()
	got := c.call("login", `{"action":"start","server":"shed"}`)
	confirm := got["confirm"].(map[string]any)
	if confirm["server"] != "shed" || confirm["login_service"] == "" || got["expires"] == "" {
		t.Errorf("%v", got)
	}
	return beginning{got["attempt"].(string), got["address"].(string)}
}

// callbackOf is where the browser would end.
func callbackOf(t *testing.T, address string) string {
	t.Helper()
	result, err := testlogin.Redirected(address)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func listening(t *testing.T, callback string) bool {
	t.Helper()
	parsed, err := url.Parse(callback)
	if err != nil {
		t.Fatal(err)
	}
	parsed.RawQuery = ""
	response, err := http.Get(parsed.String())
	if err != nil {
		return false
	}
	if err := response.Body.Close(); err != nil {
		t.Fatal(err)
	}
	return true
}

func TestLoginThroughLoopback(t *testing.T) {
	watched(t)
	w, g := gated(t)
	c := dial(t)
	first := c.begin(t)
	status, page, err := testlogin.Browse(first.address)
	if err != nil || status != http.StatusOK {
		t.Fatal(status, page, err)
	}
	notice := c.notice("login")
	if notice.Params["attempt"] != first.attempt || notice.Params["ok"] != true || notice.Params["reason"] != "" {
		t.Errorf("%s", notice.raw)
	}
	noLoginText(t, g, notice.raw+page, first.address)
	logins := c.notice("changed")
	if !strings.Contains(logins.raw, `"logins":[{"server":"shed","ended":false}]`) {
		t.Errorf("%s", logins.raw)
	}
	got := c.ask("status", "")
	if !strings.Contains(got.raw, `"logins":[{"server":"shed"`) || !strings.Contains(got.raw, `"ended":false`) {
		t.Errorf("%s", got.raw)
	}
	noLoginText(t, g, got.raw, first.address)
	s := w.session(c, "")
	if result := w.beechTool(s, "load", map[string]any{"name": "shed"}); result.IsError {
		t.Errorf("after the login: %v", result.Content)
	}
}

func TestLoginWithAPastedAddress(t *testing.T) {
	watched(t)
	_, g := gated(t)
	c := dial(t)
	first := c.begin(t)
	callback := callbackOf(t, first.address)
	finish := func(attempt, address string) answered {
		t.Helper()
		got := c.ask("login", `{"action":"finish","attempt":"`+attempt+`","address":"`+address+`"}`)
		noLoginText(t, g, got.raw, first.address)
		return got
	}
	foreign := strings.Replace(callback, "state=", "state=other", 1)
	for name, address := range map[string]string{"another state": foreign, "another place": "http://example.invalid/"} {
		if got := finish(first.attempt, address); got.code() != codeLoginFailed {
			t.Errorf("%s: %s", name, got.raw)
		}
	}
	// A foreign answer leaves the attempt running.
	if got := finish(first.attempt, callback); got.Error != nil {
		t.Fatalf("%s", got.raw)
	}
	if notice := c.notice("login"); notice.Params["ok"] != true {
		t.Errorf("%s", notice.raw)
	}
	if got := finish(first.attempt, callback); got.code() != codeLoginFailed {
		t.Errorf("a used answer: %s", got.raw)
	}
	// The answer of an earlier attempt is foreign to the next one.
	second := c.begin(t)
	if got := finish(second.attempt, callback); got.code() != codeLoginFailed {
		t.Errorf("%s", got.raw)
	}
}

func TestLoginThatIsCancelledOrTooLate(t *testing.T) {
	watched(t)
	_, g := gated(t)
	c := dial(t)
	first := c.begin(t)
	callback := callbackOf(t, first.address)
	if !listening(t, callback) {
		t.Fatal("nothing listens")
	}
	c.call("login", `{"action":"cancel","attempt":"`+first.attempt+`"}`)
	if listening(t, callback) {
		t.Error("it listens after cancel")
	}
	finish := `{"action":"finish","attempt":"` + first.attempt + `","address":"` + callback + `"}`
	if got := c.ask("login", finish); got.code() != codeLoginFailed {
		t.Errorf("%s", got.raw)
	}

	before := loginLimit
	loginLimit = 200 * time.Millisecond
	t.Cleanup(func() { loginLimit = before })
	second := c.begin(t)
	notice := c.notice("login")
	if notice.Params["attempt"] != second.attempt || notice.Params["ok"] != false ||
		!strings.Contains(notice.raw, "in time") {
		t.Errorf("%s", notice.raw)
	}
	noLoginText(t, g, notice.raw, second.address)

	loginLimit = before
	third := c.begin(t)
	callback = callbackOf(t, third.address)
	c.close()
	if listening(t, callback) {
		t.Error("it listens after the end of the connection")
	}
}

func TestLoginRequestsThatAreRefused(t *testing.T) {
	gated(t)
	c := dial(t)
	for params, want := range map[string]string{
		`{"action":"begin"}`:                              codeBadRequest,
		`{"action":"start"}`:                              codeBadRequest,
		`{"action":"start","server":"absent"}`:            codeUnknownItem,
		`{"action":"finish","attempt":"la_x"}`:            codeBadRequest,
		`{"action":"cancel","attempt":"la_x"}`:            codeLoginFailed,
		`{"action":"start","server":"shed","handle":"x"}`: codeUnknownSession,
	} {
		if got := c.ask("login", params); got.code() != want {
			t.Errorf("%s: %s", params, got.raw)
		}
	}
}

func TestStatusListsWhatAPersonHasToDo(t *testing.T) {
	watched(t)
	w, g := gated(t)
	c := dial(t)
	s := w.session(c, `,"events":["SessionStart"]`)

	// A tool error for a missing login says which one.
	result := w.beechTool(s, "load", map[string]any{"name": "shed"})
	if !result.IsError || quoted(t, result.Meta["beech/error"]) !=
		`{"code":"login_needed","login":"shed","server":"server/shed"}` {
		t.Errorf("%v %v", result.IsError, result.Meta)
	}

	first := c.begin(t)
	if _, _, err := testlogin.Browse(first.address); err != nil {
		t.Fatal(err)
	}
	c.notice("login")
	c.notice("changed")
	g.Revoke()
	g.Forget()
	if result := w.beechTool(s, "load", map[string]any{"name": "shed"}); !result.IsError ||
		result.Meta["beech/error"] == nil {
		t.Errorf("after the login ended: %v", result)
	}
	if notice := c.notice("changed"); !strings.Contains(notice.raw, `"logins":[{"server":"shed","ended":true}]`) {
		t.Errorf("%s", notice.raw)
	}
	got := c.ask("status", s.of(""))
	for _, want := range []string{
		`"logins":[{"server":"shed"`, `"ended":true`,
		// The host sends no tool call, and the session has no client entry.
		`"hook":"PreToolUse:guard.sh","event":"PreToolUse"`,
		`"name":"garden"`, `"commit":"`,
	} {
		if !strings.Contains(got.raw, want) {
			t.Errorf("no %s in %s", want, got.raw)
		}
	}
	noLoginText(t, g, got.raw, first.address)
}

func TestStatusOfSourcesAndProfiles(t *testing.T) {
	w := newWorld(t)
	c := dial(t)
	got := c.call("status", "")
	if quoted(t, got["approvals"]) != `[]` || quoted(t, got["not_enforced"]) != `[]` ||
		!strings.Contains(quoted(t, got["missing"]), `"command":"beech secret set 'seeds@garden:almanac' BED_SOIL"`) {
		t.Errorf("%v", got)
	}

	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	source := func() store.Source {
		sources, err := home.Sources()
		if err != nil {
			t.Fatal(err)
		}
		return sources["garden"]
	}
	if err := home.SetFollow(context.Background(), "garden", source(), true); err != nil {
		t.Fatal(err)
	}
	waiting := &store.Waiting{Commit: "abc123", Reasons: []string{"the package beds has a new hook"}}
	if err := home.RecordCheck(context.Background(), "garden", source(), waiting, nil); err != nil {
		t.Fatal(err)
	}
	const waits = `[{"command":"beech source update garden","commit":"abc123",` +
		`"reasons":["the package beds has a new hook"],"source":"garden"}]`
	if got := c.call("status", ""); quoted(t, got["approvals"]) != waits {
		t.Errorf("%v", quoted(t, got["approvals"]))
	}

	// What only a new approval turns on waits too, at the commit that is active.
	active, err := home.Load("garden")
	if err != nil {
		t.Fatal(err)
	}
	pkgformat.Since["event PreToolUse"] = pkgformat.Support() + 1
	again := quoted(t, c.call("status", "")["approvals"])
	delete(pkgformat.Since, "event PreToolUse")
	if !strings.Contains(again, `"reasons":["after a new approval, this Beech can run the hook PreToolUse:guard.sh of beds",`) ||
		!strings.Contains(again, `"commit":"`+active.Revision("")+`"`) {
		t.Errorf("%s", again)
	}

	// A profile without the hook entry does not enforce a hook, and one with it does.
	folder := testrepo.Dir(t)
	w.configure(`"rules":[{"name":"beds","directory":"` + w.dir + `","packages":["beds@garden"]}],` +
		`"profiles":[{"client":"claude-code","directory":"` + folder + `"}]`)
	gaps := quoted(t, c.call("status", "")["not_enforced"])
	if !strings.Contains(gaps, `"hook":"PreToolUse:guard.sh"`) || !strings.Contains(gaps, `"client":"claude-code"`) {
		t.Errorf("%s", gaps)
	}
	setup, err := connect.PrepareHooks(config.Profile{Client: config.ClientClaude, Directory: folder})
	if err != nil {
		t.Fatal(err)
	}
	testrepo.Write(t, folder, map[string]string{"settings.json": setup.Entry})
	if gaps := quoted(t, c.call("status", "")["not_enforced"]); gaps != `[]` {
		t.Errorf("with the entry: %s", gaps)
	}
}
