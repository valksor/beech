package ui

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/valksor/beech/internal/testrepo"
)

const hostile = `<img src=x onerror="alert(1)"> & </script>`

// clock is the time of a test: the real one, moved on by passed.
type clock struct{ passed atomic.Int64 }

func (c *clock) move(by time.Duration) { c.passed.Add(int64(by)) }

// served is a server with its browser, which keeps what it got to open.
type served struct {
	t      *testing.T
	server *Server
	clock  *clock
	opened []string
	beech  string
	stop   context.CancelFunc
}

func serve(t *testing.T) *served {
	t.Helper()
	s := &served{t: t, clock: &clock{}, beech: testrepo.Isolate(t)}
	now = func() time.Time { return time.Now().Add(time.Duration(s.clock.passed.Load())) }
	tick = time.Millisecond
	browser := OpenAddress
	OpenAddress = func(address string) error {
		s.opened = append(s.opened, address)
		return nil
	}
	// First, so that it runs after the server is closed.
	t.Cleanup(func() { now, tick, OpenAddress = time.Now, time.Second, browser })
	ctx, stop := context.WithCancel(context.Background())
	server, err := Start(ctx, Config{
		State: func(context.Context) (any, error) { return map[string]string{"description": hostile}, nil },
		Directory: func(_ context.Context, directory string, role *string) (any, error) {
			return map[string]any{"directory": directory, "role": role}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.server, s.stop = server, stop
	t.Cleanup(func() {
		stop()
		server.Close()
	})
	return s
}

var linkForm = regexp.MustCompile(`url=(http://127\.0\.0\.1:\d+/open\?t=[A-Za-z0-9_-]+)"`)

// link opens the page, and reads the link from the file that the browser got.
func (s *served) link() (link, file string) {
	s.t.Helper()
	if err := s.server.Open("sources", ""); err != nil {
		s.t.Fatal(err)
	}
	file = s.opened[len(s.opened)-1]
	found := linkForm.FindStringSubmatch(testrepo.Read(s.t, file))
	if found == nil {
		s.t.Fatalf("no link in %s", testrepo.Read(s.t, file))
	}
	return found[1], file
}

// page is a browser that used a link.
type page struct {
	s             *served
	client        *http.Client
	origin, token string
	cookie        *http.Cookie
}

var tokenForm = regexp.MustCompile(`<meta name="beech-token" content="([^"]*)">`)

func (s *served) page() *page {
	s.t.Helper()
	link, _ := s.link()
	jar, err := cookiejar.New(nil)
	if err != nil {
		s.t.Fatal(err)
	}
	p := &page{s: s, client: &http.Client{Jar: jar}, origin: "http://" + s.server.host}
	response, text := p.get(link)
	found := tokenForm.FindStringSubmatch(text)
	if response.StatusCode != http.StatusOK || found == nil || found[1] == "" || len(response.Cookies()) != 1 {
		s.t.Fatalf("%d %v %s", response.StatusCode, response.Cookies(), text)
	}
	p.token, p.cookie = found[1], response.Cookies()[0]
	return p
}

func (p *page) do(request *http.Request) (*http.Response, string) {
	p.s.t.Helper()
	response, err := p.client.Do(request)
	if err != nil {
		p.s.t.Fatal(err)
	}
	data, err := io.ReadAll(response.Body)
	if err := errors.Join(err, response.Body.Close()); err != nil {
		p.s.t.Fatal(err)
	}
	return response, string(data)
}

func (p *page) request(method, address, body string) *http.Request {
	p.s.t.Helper()
	request, err := http.NewRequest(method, address, strings.NewReader(body))
	if err != nil {
		p.s.t.Fatal(err)
	}
	return request
}

func (p *page) get(address string) (*http.Response, string) {
	p.s.t.Helper()
	return p.do(p.request(http.MethodGet, address, ""))
}

// read and write are the two forms of a request of the script of the page.
func (p *page) read(path string) *http.Request {
	p.s.t.Helper()
	request := p.request(http.MethodGet, p.origin+path, "")
	request.Header.Set("Beech-Token", p.token)
	return request
}

func (p *page) write(path, body string) *http.Request {
	p.s.t.Helper()
	request := p.request(http.MethodPost, p.origin+path, body)
	request.Header.Set("Beech-Token", p.token)
	request.Header.Set("Origin", p.origin)
	request.Header.Set("Content-Type", "application/json")
	return request
}

func ended(server *Server) bool {
	select {
	case <-server.Done():
		return true
	case <-time.After(10 * time.Millisecond):
		return false
	}
}

func (s *served) awaitEnd() {
	s.t.Helper()
	select {
	case <-s.server.Done():
	case <-time.After(10 * time.Second):
		s.t.Fatal("the server does not end")
	}
}

func TestEachRequestIsChecked(t *testing.T) {
	s := serve(t)
	p := s.page()
	bare := &page{s: s, client: &http.Client{}, origin: p.origin, token: p.token}
	check := func(name string, from *page, request *http.Request, want int) {
		t.Helper()
		response, text := from.do(request)
		if response.StatusCode != want {
			t.Errorf("%s: %d, not %d: %s", name, response.StatusCode, want, text)
		}
		header := response.Header
		if header.Get("Content-Security-Policy") != "default-src 'none'; script-src 'self'; style-src 'self'; "+
			"img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'" ||
			header.Get("X-Content-Type-Options") != "nosniff" || header.Get("Referrer-Policy") != "no-referrer" ||
			header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %v", name, header)
		}
		for key := range header {
			if strings.HasPrefix(key, "Access-Control-") {
				t.Errorf("%s: %s", name, key)
			}
		}
	}
	changed := func(request *http.Request, header, value string) *http.Request {
		if value == "" {
			request.Header.Del(header)
		} else {
			request.Header.Set(header, value)
		}
		return request
	}
	withCookie := func(request *http.Request, name, value string) *http.Request {
		request.AddCookie(&http.Cookie{Name: name, Value: value})
		return request
	}

	check("a read", p, p.read("/api/state"), http.StatusOK)
	check("a read with the cookie by hand", bare, withCookie(bare.read("/api/state"), p.cookie.Name, p.cookie.Value),
		http.StatusOK)
	check("no cookie", bare, bare.read("/api/state"), http.StatusForbidden)
	check("a wrong cookie", bare, withCookie(bare.read("/api/state"), p.cookie.Name, p.cookie.Value+"x"),
		http.StatusForbidden)
	check("a cookie of another port", bare, withCookie(bare.read("/api/state"), "beech-1", p.cookie.Value),
		http.StatusForbidden)
	check("no token", p, changed(p.read("/api/state"), "Beech-Token", ""), http.StatusForbidden)
	check("a wrong token", p, changed(p.read("/api/state"), "Beech-Token", p.token+"x"), http.StatusForbidden)

	for name, host := range map[string]string{
		"another name": "localhost:" + s.server.host[10:], "another port": "127.0.0.1:1", "no port": "127.0.0.1",
		"another site": "garden.example",
	} {
		for _, path := range []string{"/api/state", "/", "/app.js", "/open?t=x"} {
			request := p.read(path)
			request.Host = host
			check(name+" at "+path, p, request, http.StatusForbidden)
		}
	}
	check("the page", p, p.read("/"), http.StatusOK)
	check("its script", p, p.read("/app.js"), http.StatusOK)
	check("another file", p, p.read("/index.html"), http.StatusNotFound)

	for name, request := range map[string]*http.Request{
		"no origin":            changed(p.write("/api/close", "{}"), "Origin", ""),
		"the origin null":      changed(p.write("/api/close", "{}"), "Origin", "null"),
		"another port":         changed(p.write("/api/close", "{}"), "Origin", "http://127.0.0.1:1"),
		"another name":         changed(p.write("/api/close", "{}"), "Origin", "http://localhost:"+s.server.host[10:]),
		"https":                changed(p.write("/api/close", "{}"), "Origin", "https://"+s.server.host),
		"no token of a write":  changed(p.write("/api/close", "{}"), "Beech-Token", ""),
		"a wrong token":        changed(p.write("/api/close", "{}"), "Beech-Token", "x"),
		"a form":               changed(p.write("/api/close", ""), "Content-Type", "application/x-www-form-urlencoded"),
		"plain text":           changed(p.write("/api/close", "{}"), "Content-Type", "text/plain"),
		"no type of a content": changed(p.write("/api/close", "{}"), "Content-Type", ""),
	} {
		check(name, p, request, http.StatusForbidden)
	}
	check("a write without a cookie", bare, bare.write("/api/close", "{}"), http.StatusForbidden)
	check("GET on a write", p, p.read("/api/close"), http.StatusMethodNotAllowed)
	check("a question before a write", p, p.request(http.MethodOptions, p.origin+"/api/close", ""),
		http.StatusMethodNotAllowed)
	check("POST on a read", p, p.write("/api/state", "{}"), http.StatusMethodNotAllowed)
	if ended(s.server) {
		t.Fatal("a refused request ended the server")
	}
	check("the write", p, p.write("/api/close", "{}"), http.StatusOK)
	s.awaitEnd()
	if _, err := p.client.Do(p.read("/api/state")); err == nil {
		t.Error("the server answers after it ended")
	}
}

// A client of this kind sends a Host always, so this request is written by hand.
func TestARequestWithoutAHost(t *testing.T) {
	s := serve(t)
	connection, err := net.Dial("tcp", s.server.host)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(connection, "GET / HTTP/1.0\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(connection)
	if err := errors.Join(err, connection.Close()); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "HTTP/1.0 403 ") || strings.Contains(string(data), "app.js") {
		t.Errorf("%s", data)
	}
}

func TestReads(t *testing.T) {
	s := serve(t)
	p := s.page()
	_, text := p.do(p.read("/api/state"))
	var state struct {
		State map[string]string `json:"state"`
	}
	if err := json.Unmarshal([]byte(text), &state); err != nil || state.State["description"] != hostile {
		t.Errorf("%v %s", err, text)
	}
	response, text := p.do(p.read("/api/directory?dir=" + url.QueryEscape("/garden")))
	if response.StatusCode != http.StatusOK || text != `{"directory":"/garden","role":null}` {
		t.Errorf("%d %s", response.StatusCode, text)
	}
	// An empty role is one that gets nothing, and not the default one.
	_, text = p.do(p.read("/api/directory?dir=/garden&role="))
	if text != `{"directory":"/garden","role":""}` {
		t.Errorf("%s", text)
	}
	for _, query := range []string{"", "?dir=garden", "?role=full"} {
		if response, text := p.do(p.read("/api/directory" + query)); response.StatusCode != http.StatusUnprocessableEntity {
			t.Errorf("%q: %d %s", query, response.StatusCode, text)
		}
	}
}

func TestIdleTime(t *testing.T) {
	s := serve(t)
	p := s.page()
	for range 2 {
		s.clock.move(idleLimit - time.Minute)
		if response, _ := p.do(p.read("/api/state")); response.StatusCode != http.StatusOK || ended(s.server) {
			t.Fatal("a request keeps the server")
		}
	}
	// Neither a refused request nor a static file does.
	s.clock.move(idleLimit - time.Minute)
	bare := &page{s: s, client: &http.Client{}, origin: p.origin}
	bare.do(bare.read("/api/state"))
	bare.do(bare.read("/app.js"))
	s.clock.move(time.Minute)
	s.awaitEnd()
}

func TestTheServerEndsWithItsContext(t *testing.T) {
	s := serve(t)
	_, file := s.link()
	s.stop()
	s.awaitEnd()
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the file of the link stays: %v", err)
	}
	if err := s.server.Open("sources", ""); err == nil {
		t.Error("an ended server opens a page")
	}
}
