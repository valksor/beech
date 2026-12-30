package ui

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// post sends a write of the page, and returns the status and the answer.
func (p *page) post(path, body string) (status int, text string) {
	p.s.t.Helper()
	response, text := p.do(p.write(path, body))
	return response.StatusCode, text
}

// shown asks for a preview, and returns its ID.
func (p *page) shown(action, body string) string {
	p.s.t.Helper()
	status, text := p.post("/api/preview/"+action, body)
	var found struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(text), &found); status != http.StatusOK || err != nil || found.ID == "" {
		p.s.t.Fatalf("%d %v %s", status, err, text)
	}
	return found.ID
}

func (p *page) applies(id string, want int, says string) {
	p.s.t.Helper()
	if status, text := p.post("/api/apply", `{"id":"`+id+`"}`); status != want || !strings.Contains(text, says) {
		p.s.t.Errorf("%d, not %d: %s", status, want, text)
	}
}

func TestAPreviewChangesNothing(t *testing.T) {
	s := serve(t)
	p := s.page()
	config := filepath.Join(s.beech, "config.json")
	id := p.shown("role-set", `{"name":"default","role":{"all":true}}`)
	if testrepo.Read(t, config) != "" {
		t.Error("a preview wrote config.json")
	}
	p.applies(id, http.StatusOK, "Changed config.json.")
	if !strings.Contains(testrepo.Read(t, config), `"default"`) {
		t.Error("the apply did not write config.json")
	}
	p.applies(id, http.StatusUnprocessableEntity, "preview is gone")
	p.applies("unknown", http.StatusUnprocessableEntity, "preview is gone")
	for action, body := range map[string]string{
		"rule-set": `{}`, "role-set": `{"name":"a","more":1}`, "role-remove": `{"name":"none"}`,
		"program-add": `{"name":"a","package":"b"}`, "login": `{"server":"a","client_secret":"b"}`, "logout": `[`,
	} {
		if status, text := p.post("/api/preview/"+action, body); status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", action, status, text)
		}
	}
}

func TestThePageRepairsAnUnreadableSnapshot(t *testing.T) {
	s := serve(t)
	page := s.page()
	repo := testrepo.New(t, testrepo.Market("garden"))
	add, err := json.Marshal(map[string]string{"address": repo})
	if err != nil {
		t.Fatal(err)
	}
	page.applies(page.shown("source-add", string(add)), http.StatusOK, "Added the marketplace garden")
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	before, err := home.Load("garden")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(before.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(before.Dir, "snapshot.json")); err != nil {
		t.Fatal(err)
	}
	const input = `{"source":"garden"}`
	id := page.shown("source-update", input)
	newer := page.shown("source-update", input)
	page.applies(id, http.StatusOK, "Updated the marketplace garden")
	after, err := home.Load("garden")
	if err != nil || before.Dir == after.Dir {
		t.Fatalf("repair did not publish a different generation: %v", err)
	}
	page.applies(newer, http.StatusUnprocessableEntity, "this preview is gone")
}

func TestOnlyThePageCanChange(t *testing.T) {
	s := serve(t)
	p := s.page()
	id := p.shown("role-set", `{"name":"default","role":{}}`)
	for _, path := range []string{"/api/preview/role-set", "/api/apply", "/api/check"} {
		for _, header := range []string{"Beech-Token", "Origin", "Content-Type"} {
			request := p.write(path, `{"id":"`+id+`"}`)
			request.Header.Del(header)
			if response, text := p.do(request); response.StatusCode != http.StatusForbidden {
				t.Errorf("%s without %s: %d %s", path, header, response.StatusCode, text)
			}
		}
		if response, _ := p.do(p.read(path)); response.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("GET %s: %d", path, response.StatusCode)
		}
	}
	// None of them used the preview.
	p.applies(id, http.StatusOK, "")
}

func TestTheSizeOfARequest(t *testing.T) {
	s := serve(t)
	p := s.page()
	body := func(size int) string {
		text := `{"name":"default","role":{}}`
		return text + strings.Repeat(" ", size-len(text))
	}
	if status, text := p.post("/api/preview/role-set", body(bodyLimit)); status != http.StatusOK {
		t.Errorf("at the limit: %d %s", status, text)
	}
	if status, text := p.post("/api/preview/role-set", body(bodyLimit+1)); status != http.StatusRequestEntityTooLarge {
		t.Errorf("over the limit: %d %s", status, text)
	}
}

func TestTheNumberOfPreviews(t *testing.T) {
	s := serve(t)
	p := s.page()
	var ids []string
	for i := range previewLimit + 1 {
		ids = append(ids, p.shown("role-set", fmt.Sprintf(`{"name":"default","role":{"items":["a@b/skill/%d"]}}`, i)))
	}
	p.applies(ids[0], http.StatusUnprocessableEntity, "preview is gone")
	p.applies(ids[1], http.StatusOK, "")
}

// The files that a preview fetched go with the server.
func TestPreviewsEndWithTheServer(t *testing.T) {
	s := serve(t)
	testrepo.Write(t, s.beech, map[string]string{"config.json": `{"version":1}`})
	p := s.page()
	body, err := json.Marshal(map[string]string{"address": testrepo.New(t, testrepo.Market("garden"))})
	if err != nil {
		t.Fatal(err)
	}
	p.shown("source-add", string(body))
	fetched := func() int {
		found, err := filepath.Glob(filepath.Join(s.beech, "fetch", "*"))
		if err != nil {
			t.Fatal(err)
		}
		return len(found)
	}
	if fetched() != 1 {
		t.Fatalf("%d fetched", fetched())
	}
	s.server.Close()
	if fetched() != 0 {
		t.Errorf("%d fetched after the end", fetched())
	}
}

// A login that waits ends with the server, and a newer one of the same server ends it.
func TestAWaitingLogin(t *testing.T) {
	s := serve(t)
	wait := func(over chan struct{}) func(context.Context) error {
		return func(ctx context.Context) error {
			defer close(over)
			<-ctx.Done()
			return ctx.Err()
		}
	}
	first, second := make(chan struct{}), make(chan struct{})
	s.server.await("almanac", wait(first))
	s.server.await("almanac", wait(second))
	select {
	case <-first:
	case <-time.After(10 * time.Second):
		t.Fatal("the login before goes on")
	}
	if state := s.server.loginStates()["almanac"]; state.State != "waiting" {
		t.Errorf("%+v", state)
	}
	s.server.Close()
	select {
	case <-second:
	default:
		t.Error("the server ended before its login")
	}
	if state := s.server.loginStates()["almanac"]; state.State != "failed" || state.Error == "" {
		t.Errorf("%+v", state)
	}
}
