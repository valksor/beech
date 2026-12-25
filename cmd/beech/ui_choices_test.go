package main

import (
	"encoding/json/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

// required is a hook of the market that can stop a tool.
const required = "seeds@garden/hook/guard.sh"

// choiceMarket is a market with a hook, and a project with a hook that names a file of its own.
func choiceMarket(t *testing.T) (repo, project string) {
	t.Helper()
	repo = testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name": "garden", "plugins": [{"name": "seeds", "source": "./seeds"}]}`,
		"seeds/skills/sow/SKILL.md":       "---\ndescription: sow\n---\nText.\n",
		"seeds/hooks/guard.sh":            "exit 0\n",
		"seeds/hooks/hooks.json": `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[` +
			`{"type":"command","command":"sh \"${CLAUDE_PLUGIN_ROOT}/hooks/guard.sh\""}]}]}}`,
	})
	project = testrepo.Dir(t)
	testrepo.Write(t, project, map[string]string{
		".claude/settings.json": `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"sh ./water.sh"}]}]}}`,
		"water.sh":              "exit 0\n",
	})
	return repo, project
}

// twoHomes are one home for the commands and one for the page, each with the market installed.
func twoHomes(t *testing.T, repo string) (commands, pages string) {
	t.Helper()
	commands = os.Getenv("BEECH_HOME")
	pages = filepath.Join(os.Getenv("HOME"), "page")
	for _, home := range []string{commands, pages} {
		testrepo.Write(t, home, map[string]string{"config.json": `{"version":1,"secret_store":"file"}`})
		t.Setenv("BEECH_HOME", home)
		install(t, repo)
	}
	return commands, pages
}

// Rules, grants and projects of the page are those of the commands.
func TestUIChoicesAsTheCommandsDo(t *testing.T) {
	testrepo.Isolate(t)
	noRole(t)
	repo, dir := choiceMarket(t)
	t.Chdir(dir)
	commands, pages := twoHomes(t, repo)
	shared := testrepo.Dir(t)
	p := openPage(t)
	says := []string{"Type yes", "yes"}
	at := `"directory":` + quoted(t, dir)
	var seen []string
	for _, one := range []uiStep{
		{args: []string{"rule", "set", "beds", "--dir", dir, "--package", "seeds@garden"}, action: "rule-set",
			body: `{"rule":{"name":"beds",` + at + `,"packages":["seeds@garden"]}}`},
		{args: []string{"rule", "set", "beds", "--dir", dir, "--package", "seeds@garden", "--env", "BED=north",
			"--required", required, "--required-explicit", required, "--sandbox", "seeds@garden",
			"--mirror-home", "seeds@garden"}, action: "rule-set",
			body: `{"rule":{"name":"beds",` + at + `,"packages":["seeds@garden"],"env":{"BED":"north"},` +
				`"sandbox":["seeds@garden"],"home":{"seeds@garden":{}}},"required":["` + required + `"],` +
				`"required_explicit":["` + required + `"]}`},
		{args: []string{"grant", "set", "seeds@garden", "--git", "--read", shared, "--network", "all"},
			action: "grant-set", body: `{"package":"seeds@garden","grant":{"git":true,"read":[` + quoted(t, shared) +
				`],"network":"all"}}`},
		{args: []string{"grant", "remove", "seeds@garden"}, action: "grant-remove", body: `{"package":"seeds@garden"}`},
		{args: []string{"project", "set", dir, "--hooks", "pinned", "--sandbox", "--git", "--mirror-home"},
			action: "project-set",
			body:   `{` + at + `,"hooks":"pinned","sandbox":true,"grant":{"git":true},"home":{}}`},
		{args: []string{"project", "approve", dir}, action: "project-approve", body: `{` + at + `}`, before: func() {
			testrepo.Write(t, dir, map[string]string{"water.sh": "exit 1\n"})
		}},
		{args: []string{"project", "set", dir, "--hooks", "on"}, action: "project-set",
			body: `{` + at + `,"hooks":"on"}`},
		{args: []string{"project", "remove", dir}, action: "project-remove", body: `{` + at + `}`},
		{args: []string{"rule", "remove", "beds"}, action: "rule-remove", body: `{"name":"beds"}`},
	} {
		one.says = says
		p.sameChange(&seen, commands, pages, dir, one)
	}
	for action, body := range map[string]string{
		"project-set": `{"directory":".","hooks":"on"}`, "project-approve": `{"directory":""}`,
		"project-remove": `{"directory":"water"}`,
	} {
		status, text := p.do(http.MethodPost, "/api/preview/"+action, body)
		if status != http.StatusUnprocessableEntity || !strings.Contains(text, "absolute path") {
			t.Errorf("%s: %d %s", action, status, text)
		}
	}
	p.end()
}

// An approval is of the files that they were at the preview, also where the lines stay the same.
func TestUIRefusesOldChoices(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	repo, dir := choiceMarket(t)
	t.Chdir(dir)
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1}`})
	install(t, repo)
	p := openPage(t)
	var seen []string
	at := `"directory":` + quoted(t, dir)
	water := func(text string) { testrepo.Write(t, dir, map[string]string{"water.sh": text}) }
	refused := func(action, body string, change func()) {
		t.Helper()
		found := p.preview(&seen, action, body)
		change()
		before := stateOf(t, beech)
		status, text := p.apply(&seen, found.ID, "", false)
		if status != http.StatusUnprocessableEntity || !strings.Contains(text, "not the state any more") {
			t.Errorf("%s: %d %s", action, status, text)
		}
		if after := stateOf(t, beech); after != before {
			t.Errorf("%s: the state changed: %s", action, after)
		}
	}
	applied := func(action, body string) {
		t.Helper()
		found := p.preview(&seen, action, body)
		if status, text := p.apply(&seen, found.ID, "", false); status != http.StatusOK {
			t.Fatalf("%s: %d %s", action, status, text)
		}
	}
	refused("project-set", `{`+at+`,"hooks":"pinned"}`, func() { water("exit 2\n") })
	applied("project-set", `{`+at+`,"hooks":"pinned"}`)
	water("exit 3\n")
	refused("project-approve", `{`+at+`}`, func() { water("exit 4\n") })
	applied("project-approve", `{`+at+`}`)
	if again := p.preview(&seen, "project-approve", `{`+at+`}`); !again.Preview.Nothing || again.ID != "" {
		t.Errorf("%+v", again)
	}
	refused("grant-set", `{"package":"seeds@garden","grant":{"git":true}}`, func() {
		said(t, []string{"Type yes", "yes"}, "rule", "set", "other", "--global", "--package", "seeds@garden")
	})
	p.end()
}

// The state says what a rule turns on, what a project waits for, which grant counts, and how each wrapper is.
func TestUIStateOfChoices(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	repo, dir := choiceMarket(t)
	t.Chdir(dir)
	install(t, repo)
	client := filepath.Join(os.Getenv("HOME"), ".claude")
	testrepo.Write(t, client, map[string]string{"settings.json": `{}`})
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,` +
		`"profiles":[{"client":"claude-code","directory":` + quoted(t, client) + `}],` +
		`"rules":[{"name":"beds","directory":` + quoted(t, dir) + `,"packages":["seeds@garden"]}],` +
		`"projects":[{"directory":` + quoted(t, dir) + `,"hooks":"pinned"}],` +
		`"grants":{"seeds@garden":{"source":"/nowhere","git":true}}}`})
	p := openPage(t)
	status, text := p.do(http.MethodGet, "/api/state", "")
	p.end()
	var found struct {
		State struct {
			Rules    []uiRule           `json:"rules"`
			Projects []uiProject        `json:"projects"`
			Grants   map[string]uiGrant `json:"grants"`
			Profiles []struct {
				Wrapper string `json:"wrapper_status"`
			} `json:"profiles"`
		} `json:"state"`
	}
	if err := json.Unmarshal([]byte(text), &found); status != http.StatusOK || err != nil {
		t.Fatalf("%d %v %s", status, err, text)
	}
	state := found.State
	if len(state.Rules) != 1 || len(state.Rules[0].HookLines) != 1 || len(state.Projects) != 1 ||
		len(state.Projects[0].Waiting) != 1 || !state.Grants["seeds@garden"].OtherSource ||
		len(state.Profiles) != 1 || state.Profiles[0].Wrapper == "" {
		t.Errorf("%s", text)
	}
}

// No read of the page has a literal value of an own server, which "beech server list" hides too.
func TestUIStateHidesOwnServers(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	dir := testrepo.Dir(t)
	t.Chdir(dir)
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"secret_store":"file",` +
		`"rules":[{"name":"all","global":true,"items":["server/shed","server/weather"]}],` +
		`"own_servers":{"shed":{"type":"stdio","command":"/bin/true","args":["planted-argument"],` +
		`"env":{"SHED":"planted-variable"}},` +
		`"weather":{"type":"http","url":"http://127.0.0.1:1/planted-address?key=planted-query",` +
		`"headers":{"X-Key":"planted-header"}}}}`})
	p := openPage(t)
	for _, path := range []string{"/api/state", "/api/directory?dir=" + url.QueryEscape(dir)} {
		status, text := p.do(http.MethodGet, path, "")
		if status != http.StatusOK || !strings.Contains(text, "shed") || !strings.Contains(text, "weather") {
			t.Errorf("%s: %d %s", path, status, text)
		}
		if strings.Contains(text, "planted-") {
			t.Errorf("%s: a literal value of a server is in the answer:\n%s", path, text)
		}
	}
	p.end()
}
