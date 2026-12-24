package upstream

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/testrepo"
)

// site is a server on loopback. It keeps what each request had.
type site struct {
	*httptest.Server
	lock    sync.Mutex
	headers []http.Header
	paths   []string
}

// newSite serves MCP, except for a request that first answers. The garden repeats the Authorization header.
func newSite(t *testing.T, first func(http.ResponseWriter, *http.Request, []byte) bool) *site {
	t.Helper()
	s := &site{}
	served := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		return garden(r.Header.Get("Authorization"))
	}, nil)
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		s.lock.Lock()
		s.headers, s.paths = append(s.headers, r.Header.Clone()), append(s.paths, r.URL.Path)
		s.lock.Unlock()
		if first == nil || !first(w, r, body) {
			served.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *site) requests() ([]http.Header, []string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	return slices.Clone(s.headers), slices.Clone(s.paths)
}

func always(status int) func(http.ResponseWriter, *http.Request, []byte) bool {
	return func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		w.WriteHeader(status)
		return true
	}
}

func remote(url string, more map[string]any) map[string]any {
	result := map[string]any{"type": "http", "url": url}
	for key, value := range more {
		result[key] = value
	}
	return result
}

func TestHTTPHeaders(t *testing.T) {
	garden := newSite(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.URL.Path != "/old" {
			return false
		}
		http.Redirect(w, r, "/mcp", http.StatusTemporaryRedirect)
		return true
	})
	view := shed(t, declarations{"almanac": remote(garden.URL+"/old", map[string]any{
		"headers": map[string]any{"Authorization": "Bearer ${TOKEN}", "X-Garden": "beds"},
	})}, nil)
	keep(t, view, "almanac", "TOKEN", planted, "")
	session := connect(t, view, "almanac")
	if got := session.Tools()[2].Description; got != "Uses the key Bearer [redacted]" {
		t.Errorf("description: %q", got)
	}
	reported(t, session)
	_, err := invoke(context.Background(), session, "boom", nil)
	_ = checked(t, err, Failed, "bad key Bearer [redacted]")
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	headers, paths := garden.requests()
	if !slices.Contains(paths, "/mcp") || !slices.Contains(paths, "/old") {
		t.Fatalf("%v", paths)
	}
	for i, header := range headers {
		if header.Get("Authorization") != "Bearer "+planted || header.Get("X-Garden") != "beds" {
			t.Errorf("request %d to %s: %v", i, paths[i], header)
		}
	}
	if session.Stderr() != "" {
		t.Error("an HTTP server has no standard error")
	}
	onlyInCredentials(t)
}

func TestHTTPRedirects(t *testing.T) {
	other := newSite(t, nil)
	away := newSite(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		http.Redirect(w, r, other.URL+"/mcp", http.StatusTemporaryRedirect)
		return true
	})
	changed := newSite(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.URL.Path != "/old" {
			return false
		}
		http.Redirect(w, r, "/mcp", http.StatusFound)
		return true
	})
	headers := map[string]any{"headers": map[string]any{"X-Garden": "beds"}}
	view := shed(t, declarations{
		"away":    remote(away.URL+"/mcp", headers),
		"changed": remote(changed.URL+"/old", headers),
	}, nil)
	_ = failure(t, view, "away", NotReachable, "redirects out of the origin "+away.URL)
	if got, _ := other.requests(); len(got) != 0 {
		t.Errorf("the other origin got %v", got)
	}
	_ = failure(t, view, "changed", NotReachable, "redirects")
	if _, paths := changed.requests(); slices.Contains(paths, "/mcp") {
		t.Errorf("%v", paths)
	}
}

func TestHTTPFailures(t *testing.T) {
	unauthorized, forbidden := newSite(t, always(http.StatusUnauthorized)), newSite(t, always(http.StatusForbidden))
	broken, missing := newSite(t, always(http.StatusInternalServerError)), newSite(t, always(http.StatusNotFound))
	silent := newSite(t, func(_ http.ResponseWriter, r *http.Request, _ []byte) bool {
		<-r.Context().Done()
		return true
	})
	echo := newSite(t, func(w http.ResponseWriter, r *http.Request, body []byte) bool {
		id := "1"
		if _, after, found := strings.Cut(string(body), `"id":`); found {
			id = after[:strings.IndexAny(after, ",}")]
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":`+id+`,"error":{"code":-32000,"message":"no `+
			r.Header.Get("Authorization")+`"}}`)
		return true
	})
	closed := newSite(t, nil)
	closed.Close()
	token := map[string]any{"headers": map[string]any{"Authorization": "Bearer ${TOKEN}"}}
	view := shed(t, declarations{
		"login":   remote(unauthorized.URL, nil),
		"expired": remote(unauthorized.URL, token),
		"literal": remote(unauthorized.URL, map[string]any{"headers": map[string]any{"X-Garden": "beds"}}),
		"denied":  remote(forbidden.URL, token),
		"open":    remote(forbidden.URL, nil),
		"broken":  remote(broken.URL, token),
		"missing": remote(missing.URL, token),
		"silent":  remote(silent.URL, map[string]any{"startup_timeout_sec": 0.3}),
		"echo":    remote(echo.URL, token),
		"closed":  remote(closed.URL+"/mcp?key=${TOKEN}", nil),
		"host":    remote("http://127.0.0.1:1/${TOKEN}", nil),
	}, nil)
	for _, name := range []string{"denied", "broken", "missing", "echo", "closed", "host"} {
		keep(t, view, name, "TOKEN", planted, "")
	}
	keep(t, view, "expired", "TOKEN", planted, "2020-01-01")

	_ = failure(t, view, "login", LoginNeeded, "401", "a person can log in with: beech server login login")
	_ = failure(t, view, "expired", CredentialRefused, "401", "TOKEN expired on 2020-01-01",
		"beech secret set 'beds@shed:expired' TOKEN")
	_ = failure(t, view, "literal", CredentialRefused, "401")
	_ = failure(t, view, "denied", CredentialRefused, "403")
	_ = failure(t, view, "open", CredentialRefused, "403")
	_ = failure(t, view, "broken", NotReachable)
	_ = failure(t, view, "missing", NotReachable, "404")
	started := time.Now()
	_ = failure(t, view, "silent", NotReachable, "did not answer in 0.3 seconds")
	if took := time.Since(started); took > 4*time.Second {
		t.Errorf("a server that never answers held Connect for %s", took)
	}
	_ = failure(t, view, "echo", Failed, "no Bearer [redacted]")
	for _, name := range []string{"closed", "host"} {
		got := failure(t, view, name, NotReachable, "cannot be reached at http://127.0.0.1:")
		if strings.Contains(got.Error(), "?") || strings.Contains(got.Error(), "/mcp") {
			t.Errorf("the whole URL is shown: %v", got)
		}
	}
	onlyInCredentials(t)
}

// script is a headersHelper that counts its runs in the project.
const script = `echo run >> runs; printf '{"X-A":"helper","X-Run":"%s","X-Name":"%s","X-Url":"%s",` +
	`"Authorization":"Bearer %s"}' "$(grep -c run runs)" "$CLAUDE_CODE_MCP_SERVER_NAME" ` +
	`"$CLAUDE_CODE_MCP_SERVER_URL" "$HELPER_KEY"`

func TestHeadersHelper(t *testing.T) {
	var lock sync.Mutex
	refusals := map[string]int{}
	refuse := func(path string, count int) {
		lock.Lock()
		defer lock.Unlock()
		refusals[path] = count
	}
	garden := newSite(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		lock.Lock()
		defer lock.Unlock()
		if refusals[r.URL.Path] == 0 {
			return false
		}
		refusals[r.URL.Path]--
		w.WriteHeader(http.StatusUnauthorized)
		return true
	})
	view := shed(t, declarations{"almanac": remote(garden.URL+"/mcp", map[string]any{
		"headersHelper": script, "headers": map[string]any{"X-A": "declared", "X-B": "declared"},
	})}, nil)
	keep(t, view, "almanac", "HELPER_KEY", planted, "")
	runs := func() int {
		return strings.Count(testrepo.Read(t, filepath.Join(named(t, view, "almanac").Folders.Data, "runs")), "run")
	}
	last := func() http.Header {
		headers, _ := garden.requests()
		return headers[len(headers)-1]
	}

	session := connect(t, view, "almanac")
	reported(t, session)
	for name, want := range map[string]string{
		"X-A": "helper", "X-B": "declared", "X-Run": "1", "X-Name": "almanac", "X-Url": garden.URL + "/mcp",
		"Authorization": "Bearer " + planted,
	} {
		if got := last().Get(name); got != want {
			t.Errorf("%s is %q and not %q", name, got, want)
		}
	}
	// A 401 during the session runs the helper once more, and the call is tried once more.
	refuse("/mcp", 1)
	reported(t, session)
	if got := last().Get("X-Run"); got != "2" || runs() != 2 {
		t.Errorf("X-Run %q, %d runs", got, runs())
	}
	_, err := invoke(context.Background(), session, "boom", nil)
	_ = checked(t, err, Failed, "[redacted]")

	// One 401 at the start.
	refuse("/mcp", 1)
	connect(t, view, "almanac")
	if runs() != 4 {
		t.Errorf("%d runs", runs())
	}
	// A server that refuses each request gets one more run, and not a second one.
	refuse("/mcp", 100)
	_ = failure(t, view, "almanac", CredentialRefused, "401", "HELPER_KEY")
	if runs() != 6 {
		t.Errorf("%d runs", runs())
	}
	onlyInCredentials(t)
}

func TestHeadersHelperFailures(t *testing.T) {
	limit := helperLimit
	helperLimit = 300 * time.Millisecond
	t.Cleanup(func() { helperLimit = limit })
	short(t)
	garden := newSite(t, nil)
	helper := func(command string) map[string]any {
		return remote(garden.URL, map[string]any{"headersHelper": command})
	}
	view := shed(t, declarations{
		"text":   helper("echo hidden-output"),
		"array":  helper(`echo '["hidden-output"]'`),
		"empty":  helper("echo null"),
		"number": helper(`echo '{"hidden-output":1}'`),
		"fails":  helper(`echo '{"X-A":"hidden-output"}'; echo hidden-output >&2; exit 7`),
		"slow":   helper("echo hidden-output; sleep 30"),
	}, nil)
	for name, part := range map[string]string{
		"text": "JSON object", "array": "JSON object", "empty": "JSON object", "number": "JSON object",
		"fails": "exit code 7", "slow": "did not end in 0.3 seconds",
	} {
		got := failure(t, view, name, Failed, "headersHelper", part)
		if strings.Contains(got.Error(), "hidden-output") {
			t.Errorf("%s: the output of the helper is shown: %v", name, got)
		}
	}
	if headers, _ := garden.requests(); len(headers) != 0 {
		t.Errorf("a server without its headers got %v", headers)
	}
}
