package ui

import (
	"encoding/base64"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTheLinkWorksOnce(t *testing.T) {
	s := serve(t)
	link, file := s.link()
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0o600 || filepath.Dir(file) != s.beech {
		t.Errorf("%v %v %s", err, info, file)
	}
	// The browser gets the file, so that no program sees the link on its command line.
	if strings.Contains(s.opened[0], "http") || strings.Contains(s.opened[0], "?t=") {
		t.Errorf("the browser got %s", s.opened[0])
	}
	p := &page{s: s, client: &http.Client{}}
	if response, _ := p.get(link + "x"); response.StatusCode != http.StatusForbidden || len(response.Cookies()) != 0 {
		t.Errorf("another token: %d", response.StatusCode)
	}
	response, text := p.get(link)
	if response.StatusCode != http.StatusOK || !strings.Contains(text, `src="/app.js"`) {
		t.Fatalf("%d %s", response.StatusCode, text)
	}
	cookie := response.Cookies()[0]
	port := s.server.host[strings.LastIndex(s.server.host, ":")+1:]
	random, err := base64.RawURLEncoding.DecodeString(cookie.Value)
	if err != nil || len(random) != 32 || cookie.Name != "beech-"+port || !cookie.HttpOnly || cookie.Path != "/" ||
		cookie.SameSite != http.SameSiteStrictMode || cookie.Domain != "" {
		t.Errorf("%v %d %v", err, len(random), cookie)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the file stays after the use: %v", err)
	}
	response, text = p.get(link)
	if response.StatusCode != http.StatusForbidden || len(response.Cookies()) != 0 || tokenForm.MatchString(text) {
		t.Errorf("a used link: %d %s", response.StatusCode, text)
	}
	// Without a link, the page has no token.
	response, text = p.get("http://" + s.server.host + "/")
	if response.StatusCode != http.StatusOK || tokenForm.FindStringSubmatch(text)[1] != "" || len(response.Cookies()) != 0 {
		t.Errorf("%d %s", response.StatusCode, text)
	}
}

func TestAnOldLink(t *testing.T) {
	s := serve(t)
	p := &page{s: s, client: &http.Client{}}
	link, _ := s.link()
	s.clock.move(linkLife - time.Second)
	if response, _ := p.get(link); response.StatusCode != http.StatusOK {
		t.Errorf("after 59 seconds: %d", response.StatusCode)
	}
	link, file := s.link()
	s.clock.move(linkLife)
	if response, _ := p.get(link); response.StatusCode != http.StatusForbidden || len(response.Cookies()) != 0 {
		t.Errorf("after a minute: %d", response.StatusCode)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, err := os.Stat(file); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the file of an old link stays")
		}
	}
}

func TestANewLinkReplacesTheOneBefore(t *testing.T) {
	s := serve(t)
	p := &page{s: s, client: &http.Client{}}
	old, oldFile := s.link()
	next, _ := s.link()
	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Errorf("the file of the link before stays: %v", err)
	}
	if response, _ := p.get(old); response.StatusCode != http.StatusForbidden {
		t.Errorf("the link before: %d", response.StatusCode)
	}
	if response, _ := p.get(next); response.StatusCode != http.StatusOK {
		t.Errorf("the new link: %d", response.StatusCode)
	}
}

func TestABrowserThatDoesNotStart(t *testing.T) {
	s := serve(t)
	var given string
	OpenAddress = func(address string) error {
		given = address
		return errors.New("no browser")
	}
	err := s.server.Open("sources", "")
	if err == nil || strings.Contains(err.Error(), "http") || strings.Contains(err.Error(), "?t=") {
		t.Errorf("%v", err)
	}
	if _, err := os.Stat(given); !os.IsNotExist(err) {
		t.Errorf("the file stays: %v", err)
	}
}
