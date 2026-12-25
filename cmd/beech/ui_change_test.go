package main

import (
	"encoding/json/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/manage"
	"github.com/valksor/beech/internal/testrepo"
)

// previewed is a preview that the page got.
type previewed struct {
	ID      string         `json:"id"`
	Preview manage.Preview `json:"preview"`
}

// preview asks for a preview, and keeps the answer for a search of secrets.
func (p *shownPage) preview(seen *[]string, action, body string) previewed {
	p.t.Helper()
	status, text := p.do(http.MethodPost, "/api/preview/"+action, body)
	*seen = append(*seen, text)
	var found previewed
	if err := json.Unmarshal([]byte(text), &found); status != http.StatusOK || err != nil {
		p.t.Fatalf("%s: %d %v %s", action, status, err, text)
	}
	return found
}

func (p *shownPage) apply(seen *[]string, id, value string, yes bool) (status int, text string) {
	p.t.Helper()
	body, err := json.Marshal(map[string]any{"id": id, "value": value, "yes": yes})
	if err != nil {
		p.t.Fatal(err)
	}
	status, text = p.do(http.MethodPost, "/api/apply", string(body))
	*seen = append(*seen, text)
	return status, text
}

var moments = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)`)

// stateOf is all that the page reads of one home, without its path and the times.
func stateOf(t *testing.T, home string) string {
	t.Helper()
	t.Setenv("BEECH_HOME", home)
	state, err := readState(callerFrom(nil))
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(state, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data) + "\n" + testrepo.Read(t, filepath.Join(home, "config.json"))
	return moments.ReplaceAllString(strings.ReplaceAll(text, home, "HOME"), "TIME")
}

// said runs a command in a terminal. Each pair is what the terminal asks and what the person types.
func said(t *testing.T, says []string, args ...string) string {
	t.Helper()
	talk := startTalk(t, args...)
	for i := 0; i+1 < len(says); i += 2 {
		if !talk.await(says[i]) {
			break
		}
		talk.send(says[i+1] + "\n")
	}
	output, err := talk.end()
	if err != nil {
		t.Fatalf("%v: %v: %s", args, err, output)
	}
	return strings.ReplaceAll(output, "\r", "")
}

// uiStep is one change, as a command and as the page asks for it.
type uiStep struct {
	args         []string
	says         []string
	action, body string
	value        string
	yes          bool
	before       func()
}

// sameChange makes a change with the command in one home and with the page in the other, and compares both.
func (p *shownPage) sameChange(seen *[]string, commands, pages, dir string, one uiStep) {
	t := p.t
	t.Helper()
	name := strings.Join(one.args, " ")
	if one.before != nil {
		one.before()
	}
	t.Setenv("BEECH_HOME", commands)
	output := said(t, one.says, one.args...)
	// The page runs with its own home.
	found := p.preview(seen, one.action, one.body)
	for _, text := range append(found.Preview.Diff, found.Preview.Lines...) {
		if want := escape(strings.ReplaceAll(text, pages, commands)); !strings.Contains(output, want) {
			t.Errorf("%s: the command does not show %q:\n%s", name, want, output)
		}
	}
	if !strings.Contains(output, found.Preview.Question) {
		t.Errorf("%s: the command does not ask %q", name, found.Preview.Question)
	}
	if status, text := p.apply(seen, found.ID, one.value, one.yes); status != http.StatusOK {
		t.Fatalf("%s: %d %s", name, status, text)
	}
	byCommand, byPage := stateOf(t, commands), stateOf(t, pages)
	if byCommand != byPage {
		t.Fatalf("%s: the states differ\ncommand: %s\npage: %s", name, byCommand, byPage)
	}
	for _, path := range []string{"/api/state", "/api/directory?dir=" + url.QueryEscape(dir)} {
		status, text := p.do(http.MethodGet, path, "")
		if status != http.StatusOK {
			t.Fatalf("%s: %d %s", name, status, text)
		}
		*seen = append(*seen, text)
	}
}

// Each change of the page shows what the command shows, and gives the state that the command gives.
func TestUIChangesAsTheCommandsDo(t *testing.T) {
	commands := testrepo.Isolate(t)
	noRole(t)
	pages := filepath.Join(os.Getenv("HOME"), "page")
	dir := testrepo.Dir(t)
	t.Chdir(dir)
	repo := optionMarket(t)
	for _, home := range []string{commands, pages} {
		testrepo.Write(t, home, map[string]string{"config.json": `{"version":1,"secret_store":"file"}`})
	}
	t.Setenv("BEECH_HOME", pages)
	p := openPage(t)
	const (
		token = "s3cret-garden-token"
		plain = "s3cret-mine-value"
		yes   = "Type yes"
		typed = "(the input is hidden): "
	)
	asked := func(answers ...string) []string { return answers }
	address := `"address":` + quoted(t, repo)
	var seen []string
	for _, one := range []uiStep{
		{args: []string{"source", "add", repo}, says: asked(yes, "yes"), action: "source-add", body: "{" + address + "}"},
		{args: []string{"option", "set", "beds", "zone"}, says: asked("Value: ", "north-bed"),
			action: "option-set", body: `{"package":"beds","key":"zone"}`, value: "north-bed"},
		{args: []string{"option", "set", "beds", "token"}, says: asked(typed, token),
			action: "option-set", body: `{"package":"beds","key":"token"}`, value: token},
		{args: []string{"secret", "set", "--scripts", "beds", "GARDEN_KEY", "--expires", "2031-02-03"},
			says: asked(typed, plain), action: "secret-set",
			body: `{"package":"beds","variable":"GARDEN_KEY","expires":"2031-02-03"}`, value: plain},
		{args: []string{"secret", "set", "--scripts", "beds", "GARDEN_EMPTY"}, says: asked(typed, "", yes, "yes"),
			action: "secret-set", body: `{"package":"beds","variable":"GARDEN_EMPTY"}`, yes: true},
		{args: []string{"role", "set", "viewer", "--package", "beds@garden"}, says: asked(yes, "yes", yes, "yes"),
			action: "role-set", body: `{"name":"viewer","role":{"packages":["beds@garden"]}}`, yes: true},
		{args: []string{"program", "add", "rec", "beds", "--arguments", "--", "./record.sh"}, says: asked(yes, "yes"),
			action: "program-add", body: `{"name":"rec","package":"beds","arguments":true,"command":["./record.sh"]}`},
		{args: []string{"server", "add", "mine", "--url", "http://127.0.0.1:1/mcp", "--header",
			"Authorization:Bearer ${MINE_TOKEN}"}, says: asked(yes, "yes"), action: "server-add",
			body: `{"name":"mine","declaration":{"type":"http","url":"http://127.0.0.1:1/mcp",` +
				`"headers":{"Authorization":"Bearer ${MINE_TOKEN}"}}}`},
		{args: []string{"secret", "set", "mine", "MINE_TOKEN"}, says: asked(typed, plain),
			action: "secret-set", body: `{"server":"mine","variable":"MINE_TOKEN"}`, value: plain},
		{args: []string{"secret", "remove", "mine", "MINE_TOKEN"}, says: asked(yes, "yes"),
			action: "secret-remove", body: `{"server":"mine","variable":"MINE_TOKEN"}`},
		{args: []string{"program", "remove", "rec"}, says: asked(yes, "yes"),
			action: "program-remove", body: `{"name":"rec"}`},
		{args: []string{"server", "remove", "mine"}, says: asked(yes, "yes"),
			action: "server-remove", body: `{"name":"mine"}`},
		{args: []string{"option", "remove", "beds", "zone"}, says: asked(yes, "yes"),
			action: "option-remove", body: `{"package":"beds","key":"zone"}`},
		{args: []string{"role", "remove", "viewer"}, says: asked(yes, "yes"),
			action: "role-remove", body: `{"name":"viewer"}`},
		{args: []string{"source", "follow", "garden"}, says: asked(yes, "yes"),
			action: "source-follow", body: `{"source":"garden","follow":true}`},
		{args: []string{"source", "unfollow", "garden"}, says: asked(yes, "yes"),
			action: "source-follow", body: `{"source":"garden"}`},
		{args: []string{"source", "update", "garden"}, says: asked(yes, "yes"),
			action: "source-update", body: `{"source":"garden"}`, before: func() {
				testrepo.Write(t, repo, map[string]string{"beds/skills/plain/SKILL.md": "---\ndescription: new\n---\nNew.\n"})
				testrepo.Commit(t, repo)
			}},
		{args: []string{"source", "rollback", "garden"}, says: asked(yes, "yes"),
			action: "source-rollback", body: `{"source":"garden"}`},
		{args: []string{"source", "remove", "garden"}, says: asked(yes, "yes"),
			action: "source-remove", body: `{"source":"garden"}`},
	} {
		p.sameChange(&seen, commands, pages, dir, one)
	}
	p.end()
	for _, text := range seen {
		if strings.Contains(text, token) || strings.Contains(text, plain) {
			t.Errorf("a secret is in an answer:\n%s", text)
		}
	}
}

func quoted(t *testing.T, text string) string {
	t.Helper()
	data, err := json.Marshal(text)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// A change between the preview and the apply is refused, and a preview counts once.
func TestUIRefusesAnOldPreview(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	t.Chdir(testrepo.Dir(t))
	repo := optionMarket(t)
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"secret_store":"file"}`})
	install(t, repo)
	p := openPage(t)
	var seen []string
	refused := func(action, body, value string, change []string, says ...string) {
		t.Helper()
		found := p.preview(&seen, action, body)
		said(t, says, change...)
		before := stateOf(t, beech)
		status, text := p.apply(&seen, found.ID, value, true)
		if status != http.StatusUnprocessableEntity || !strings.Contains(text, "not the state any more") {
			t.Errorf("%s: %d %s", action, status, text)
		}
		if after := stateOf(t, beech); after != before {
			t.Errorf("%s: the state changed: %s", action, after)
		}
		if status, text = p.apply(&seen, found.ID, value, true); status != http.StatusUnprocessableEntity ||
			!strings.Contains(text, "preview is gone") {
			t.Errorf("%s again: %d %s", action, status, text)
		}
	}
	const typed = "(the input is hidden): "
	// The lines of this preview stay the same, and config.json below it does not.
	refused("role-set", `{"name":"default","role":{"all":true}}`, "",
		[]string{"role", "set", "other", "--all"}, "Type yes", "yes", "Type yes", "no")
	// Another value is stored in the same second, which is all that the set time has.
	said(t, []string{typed, "one"}, "secret", "set", "--scripts", "beds", "KEY")
	refused("secret-set", `{"package":"beds","variable":"KEY"}`, "two",
		[]string{"secret", "set", "--scripts", "beds", "KEY"}, typed, "three")
	refused("source-remove", `{"source":"garden"}`, "",
		[]string{"source", "follow", "garden"}, "Type yes", "yes")
	// The fetched commit is still the same, and the source is not.
	testrepo.Write(t, repo, map[string]string{"beds/skills/plain/SKILL.md": "---\ndescription: new\n---\nNew.\n"})
	testrepo.Commit(t, repo)
	refused("source-update", `{"source":"garden"}`, "",
		[]string{"source", "unfollow", "garden"}, "Type yes", "yes")
	refused("source-follow", `{"source":"garden","follow":true}`, "",
		[]string{"source", "update", "garden"}, "Type yes", "yes")
	p.end()
}

// The page shows the tools of a server with the stored value out of them, and approves its marks.
func TestUIServerMarks(t *testing.T) {
	beech, repo, site := orchard(t)
	keepToken(t, repo, site)
	t.Chdir(testrepo.Dir(t))
	p := openPage(t)
	var seen []string
	status, text := p.do(http.MethodPost, "/api/check", `{"server":"weather"}`)
	seen = append(seen, text)
	if status != http.StatusOK || !strings.Contains(text, "forecast") || !strings.Contains(text, `"waiting_marks":["`) {
		t.Errorf("%d %s", status, text)
	}
	found := p.preview(&seen, "server-approve", `{"server":"weather"}`)
	if status, text = p.apply(&seen, found.ID, "", false); status != http.StatusOK || len(approvals(t, beech)) != 1 {
		t.Errorf("%d %s", status, text)
	}
	if again := p.preview(&seen, "server-approve", `{"server":"weather"}`); !again.Preview.Nothing || again.ID != "" {
		t.Errorf("%+v", again)
	}
	// What a person approved does not wait any more.
	status, text = p.do(http.MethodPost, "/api/check", `{"server":"weather"}`)
	seen = append(seen, text)
	if status != http.StatusOK || strings.Contains(text, "waiting_marks") {
		t.Errorf("%d %s", status, text)
	}
	_, text = p.do(http.MethodGet, "/api/state", "")
	p.end()
	hidden(t, append(seen, text)...)
}

// The page logs in with the browser, and no answer has a token.
func TestUILogin(t *testing.T) {
	s := orchardWithLogin(t)
	t.Chdir(testrepo.Dir(t))
	p := openPage(t)
	var seen []string
	found := p.preview(&seen, "login", `{"server":"almanac"}`)
	if status, text := p.apply(&seen, found.ID, "", false); status != http.StatusOK {
		t.Fatalf("%d %s", status, text)
	}
	state := ""
	for !strings.Contains(state, `"done"`) && !strings.Contains(state, `"failed"`) {
		var status int
		if status, state = p.do(http.MethodGet, "/api/state", ""); status != http.StatusOK {
			t.Fatalf("%d %s", status, state)
		}
	}
	if !strings.Contains(state, `"logins":{"almanac":{"state":"done"}}`) || len(logins(t)) != 1 {
		t.Errorf("%s", state)
	}
	out := p.preview(&seen, "logout", `{"server":"almanac"}`)
	if status, text := p.apply(&seen, out.ID, "", false); status != http.StatusOK || len(logins(t)) != 0 {
		t.Errorf("%d %s", status, text)
	}
	p.end()
	s.unleaked(t, append(seen, state)...)
}
