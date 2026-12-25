package host

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
	"github.com/valksor/beech/internal/ui"
)

// testPages is what "open" shows in a test.
func testPages() ui.Config {
	return ui.Config{State: func(context.Context) (any, error) { return "the state", nil }}
}

// browser replaces the one of the system, and keeps what it got to open.
func browser(t *testing.T, failed error) *[]string {
	t.Helper()
	before := ui.OpenAddress
	// Before the connection, so that it is put back after the server ended.
	t.Cleanup(func() { ui.OpenAddress = before })
	opened := &[]string{}
	ui.OpenAddress = func(address string) error {
		*opened = append(*opened, address)
		return failed
	}
	return opened
}

var linkOf = regexp.MustCompile(`url=(http://(127\.0\.0\.1:\d+)/open\?t=[^"]+)"`)

// noAddress fails when the answer of a host has something of a link.
func noAddress(t *testing.T, got answered) {
	t.Helper()
	for _, part := range []string{"127.0.0.1", "http", "?t=", "ui-open"} {
		if strings.Contains(got.raw, part) {
			t.Errorf("%q is in %s", part, got.raw)
		}
	}
}

func visit(t *testing.T, address string) (status int, text string) {
	t.Helper()
	response, err := http.Get(address)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(response.Body)
	if err := errors.Join(err, response.Body.Close()); err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(data)
}

func TestOpen(t *testing.T) {
	w := newWorld(t)
	opened := browser(t, nil)
	config := testrepo.Read(t, w.beech+"/config.json")
	state := testrepo.Read(t, w.beech+"/state.json")
	c := dial(t)

	var addresses, hosts []string
	for _, params := range []string{`{"page":"sources"}`, `{"page":"approval","target":"<b>\"garden\"</b>"}`} {
		got := c.ask("open", params)
		if len(got.Result) != 1 || got.Result["opened"] != true {
			t.Fatalf("%s", got.raw)
		}
		noAddress(t, got)
		found := linkOf.FindStringSubmatch(testrepo.Read(t, (*opened)[len(*opened)-1]))
		if found == nil {
			t.Fatal("no link in the file of the browser")
		}
		addresses, hosts = append(addresses, found[1]), append(hosts, found[2])
	}
	// One server, and each time a new link.
	if hosts[0] != hosts[1] || addresses[0] == addresses[1] {
		t.Errorf("%v", addresses)
	}
	if status, _ := visit(t, addresses[0]); status != http.StatusForbidden {
		t.Errorf("the link before: %d", status)
	}
	status, text := visit(t, addresses[1])
	if status != http.StatusOK || !strings.Contains(text, `<meta name="beech-page" content="approval">`) ||
		strings.Contains(text, "<b>") {
		t.Errorf("%d %s", status, text)
	}
	// "open" approves nothing.
	if testrepo.Read(t, w.beech+"/config.json") != config || testrepo.Read(t, w.beech+"/state.json") != state {
		t.Error("open changed the choices of the person")
	}

	c.close()
	if response, err := http.Get("http://" + hosts[0] + "/"); err == nil {
		t.Errorf("the server runs after its host: %d %v", response.StatusCode, response.Body.Close())
	}
	for _, file := range *opened {
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Errorf("%s stays: %v", file, err)
		}
	}
}

func TestOpenRefuses(t *testing.T) {
	newWorld(t)
	opened := browser(t, errors.New("this computer has none"))
	c := dial(t)
	for _, params := range []string{
		``, `{}`, `{"page":"secrets"}`, `{"page":"sources","address":"x"}`, `{"page":"sources","approve":true}`,
		`{"page":"sources","target":"` + strings.Repeat("x", targetLimit+1) + `"}`,
	} {
		if got := c.ask("open", params); got.code() != codeBadRequest {
			t.Errorf("%.60s: %s", params, got.raw)
		}
	}
	if len(*opened) != 0 {
		t.Fatalf("%v", *opened)
	}
	got := c.ask("open", `{"page":"sources","target":"`+strings.Repeat("x", targetLimit)+`"}`)
	if got.code() != codeOpenFailed || !strings.Contains(got.Error.Message, "this computer has none") {
		t.Errorf("%s", got.raw)
	}
	noAddress(t, got)
}

// A host shows a page, and has no method that approves what waits there.
func TestNoMethodApproves(t *testing.T) {
	newWorld(t)
	c := dial(t)
	got := c.ask("hello", `{"version":1}`)
	var names []string
	for _, name := range got.Result["methods"].([]any) {
		names = append(names, name.(string))
	}
	if strings.Join(names, " ") != "hello cancel session catalog hook command status login open" ||
		len(methods) != len(names)-2 {
		t.Errorf("%v: a new method must not approve anything", names)
	}
	for _, name := range []string{"approve", "apply", "preview", "ui", "confirm"} {
		if got := c.ask(name, `{}`); got.code() != codeUnknownMethod {
			t.Errorf("%s: %s", name, got.raw)
		}
	}
}
