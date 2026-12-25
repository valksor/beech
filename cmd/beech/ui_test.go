package main

import (
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/valksor/beech/internal/testrepo"
)

var (
	pageLink  = regexp.MustCompile(`url=(http://127\.0\.0\.1:\d+)(/open\?t=[^"]+)"`)
	pageToken = regexp.MustCompile(`<meta name="beech-token" content="([^"]+)">`)
)

// shownPage is the page of a "beech ui" that runs.
type shownPage struct {
	t             *testing.T
	talk          *talk
	client        *http.Client
	origin, token string
}

// openPage starts "beech ui" in a terminal, and uses the link that its browser got.
func openPage(t *testing.T) *shownPage {
	t.Helper()
	opened := os.Getenv("HOME") + "/opened"
	t.Setenv(openedFile, opened)
	p := &shownPage{t: t, talk: startTalk(t, "ui")}
	if !p.talk.await("Beech opened in your browser.") {
		output, err := p.talk.end()
		t.Fatalf("%v: %s", err, output)
	}
	found := pageLink.FindStringSubmatch(testrepo.Read(t, testrepo.Read(t, opened)))
	if found == nil {
		t.Fatal("no link in the file of the browser")
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	p.client, p.origin = &http.Client{Jar: jar, Timeout: time.Minute}, found[1]
	status, text := p.do(http.MethodGet, found[2], "")
	token := pageToken.FindStringSubmatch(text)
	if status != http.StatusOK || token == nil {
		t.Fatalf("%d %s", status, text)
	}
	p.token = token[1]
	return p
}

func (p *shownPage) do(method, path, body string) (status int, text string) {
	p.t.Helper()
	request, err := http.NewRequest(method, p.origin+path, strings.NewReader(body))
	if err != nil {
		p.t.Fatal(err)
	}
	request.Header.Set("Beech-Token", p.token)
	if method == http.MethodPost {
		request.Header.Set("Origin", p.origin)
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := p.client.Do(request)
	if err != nil {
		p.t.Fatal(err)
	}
	data, err := io.ReadAll(response.Body)
	if err := errors.Join(err, response.Body.Close()); err != nil {
		p.t.Fatal(err)
	}
	return response.StatusCode, string(data)
}

// end closes the page, and returns what the terminal showed.
func (p *shownPage) end() string {
	p.t.Helper()
	if status, text := p.do(http.MethodPost, "/api/close", "{}"); status != http.StatusOK {
		p.t.Errorf("%d %s", status, text)
	}
	output, err := p.talk.end()
	if err != nil {
		p.t.Errorf("%v: %s", err, output)
	}
	return output
}

func TestUI(t *testing.T) {
	_, dir := personMarket(t)
	p := openPage(t)
	status, text := p.do(http.MethodGet, "/api/state", "")
	var state struct {
		State struct {
			Sources []shownSource `json:"sources"`
			Rules   []struct {
				Name string `json:"name"`
			} `json:"rules"`
		} `json:"state"`
	}
	err := json.Unmarshal([]byte(text), &state)
	if status != http.StatusOK || err != nil || len(state.State.Sources) != 1 || len(state.State.Rules) != 1 ||
		state.State.Sources[0].Marketplace.Name != "garden" {
		t.Errorf("%d %v %s", status, err, text)
	}
	// The same as "beech show".
	status, text = p.do(http.MethodGet, "/api/directory?dir="+dir, "")
	show, err := plain(t, "", "show", dir, "--json")
	var page, terminal shown
	if status != http.StatusOK || err != nil || json.Unmarshal([]byte(text), &page) != nil ||
		json.Unmarshal([]byte(show), &terminal) != nil || len(page.Offered) == 0 ||
		len(page.Offered) != len(terminal.Offered) || len(page.NotOffered) != len(terminal.NotOffered) {
		t.Errorf("%d %v %s", status, err, text)
	}
	// Only this line: no link, no address, nothing more.
	if output := p.end(); strings.TrimSpace(output) != "Beech opened in your browser." {
		t.Errorf("%q", output)
	}
}

func TestUIStops(t *testing.T) {
	testrepo.Isolate(t)
	t.Setenv(openedFile, os.Getenv("HOME")+"/opened")
	talk := startTalk(t, "ui")
	if !talk.await("Beech opened in your browser.") {
		t.Fatal(talk.shown.String())
	}
	// Ctrl+C of a terminal.
	if err := talk.process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	if output, err := talk.end(); err != nil {
		t.Errorf("%v: %s", err, output)
	}
}

func TestUINeedsATerminal(t *testing.T) {
	beech := testrepo.Isolate(t)
	opened := os.Getenv("HOME") + "/opened"
	t.Setenv(openedFile, opened)
	output, err := plain(t, "", "ui")
	if err == nil || !strings.Contains(output, "needs an interactive terminal") {
		t.Errorf("%v: %s", err, output)
	}
	if _, err := os.Stat(opened); !os.IsNotExist(err) {
		t.Errorf("a browser started: %v", err)
	}
	if _, err := os.Stat(beech); !os.IsNotExist(err) {
		t.Errorf("nothing may change: %v", err)
	}
	// A browser that does not start ends the command, without the link.
	t.Setenv(openedFile, "")
	output, err = inTerminal(t, "", "ui")
	if err == nil || strings.Contains(output, "http") || strings.Contains(output, "Beech opened") {
		t.Errorf("%v: %s", err, output)
	}
}
