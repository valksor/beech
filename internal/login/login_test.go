package login

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testlogin"
	"github.com/valksor/beech/internal/testrepo"
)

func begin(t *testing.T, g *testlogin.Garden, edit func(*Config)) *Attempt {
	t.Helper()
	config := Config{Server: g.URL, Host: "127.0.0.1"}
	if edit != nil {
		edit(&config)
	}
	a, err := Start(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	return a
}

// refused starts an attempt that must fail with each part, and without a planted value.
func refused(t *testing.T, config Config, parts ...string) error {
	t.Helper()
	if config.Host == "" {
		config.Host = "127.0.0.1"
	}
	a, err := Start(context.Background(), config)
	if err == nil {
		t.Fatalf("no error, and the address is %s: %v", a.Address, a.Close())
	}
	has(t, err, parts...)
	return err
}

func has(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("%q is not in: %v", part, err)
		}
	}
	for _, secret := range []string{testlogin.Access, testlogin.Refresh, testlogin.Code, testlogin.ClientSecret} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("a planted value is in: %v", err)
		}
	}
}

func redirected(t *testing.T, a *Attempt) *url.URL {
	t.Helper()
	address, err := testlogin.Redirected(a.Address)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

// visit returns the status and the page, or the error of a callback address that nothing listens on.
func visit(address string) (int, string, error) { return testlogin.Browse(address) }

func edited(address *url.URL, edit func(url.Values)) string {
	changed := *address
	query := changed.Query()
	edit(query)
	changed.RawQuery = query.Encode()
	return changed.String()
}

func wait(t *testing.T, a *Attempt) Login {
	t.Helper()
	result, err := a.Wait(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestOnlyAnAnswerOfTheAttemptCounts(t *testing.T) {
	g := testlogin.New(t)
	g.Change(func(r *testlogin.Rules) { r.Scopes = []string{"beds"} })
	a, other := begin(t, g, nil), begin(t, g, nil)
	if a.Service != g.Service || !slices.Equal(a.Scopes, []string{"beds", "offline_access"}) {
		t.Errorf("%s %v", a.Service, a.Scopes)
	}
	right := redirected(t, a)
	if right.Hostname() != "127.0.0.1" || right.Path != "/callback" {
		t.Errorf("callback: %s", right)
	}
	elsewhere := *right
	elsewhere.Path = "/other"
	for name, c := range map[string]struct {
		address string
		status  int
	}{
		"another state":   {edited(right, func(q url.Values) { q.Set("state", "planted") }), http.StatusBadRequest},
		"no state":        {edited(right, func(q url.Values) { q.Del("state") }), http.StatusBadRequest},
		"an error, alone": {edited(right, func(q url.Values) { q.Del("state"); q.Set("error", "no") }), http.StatusBadRequest},
		"another path":    {elsewhere.String(), http.StatusNotFound},
	} {
		status, page, err := visit(c.address)
		if err != nil || status != c.status || strings.Contains(page, "planted") {
			t.Errorf("%s: %d %q %v", name, status, page, err)
		}
	}
	posted, err := http.Post(right.String(), "text/plain", nil)
	if err != nil || posted.StatusCode != http.StatusNotFound || posted.Body.Close() != nil {
		t.Errorf("post: %v %v", posted, err)
	}
	// A pasted address of another attempt, or of another place.
	for _, pasted := range []string{
		redirected(t, other).String(), elsewhere.String(), "https" + strings.TrimPrefix(right.String(), "http"), "yes",
	} {
		if err := a.Finish(pasted); !errors.Is(err, ErrForeign) {
			t.Errorf("%q: %v", pasted, err)
		}
	}

	status, page, err := visit(right.String())
	if err != nil || status != http.StatusOK || !strings.Contains(page, "Beech has the answer") {
		t.Fatalf("%d %q %v", status, page, err)
	}
	got := wait(t, a)
	if !strings.HasPrefix(got.Access, testlogin.Access) || !strings.HasPrefix(got.Refresh, testlogin.Refresh) ||
		got.Resource != g.URL || got.Server != strings.TrimSuffix(g.URL, "/mcp") || got.TokenURL != g.Service+"/token" ||
		got.InHeader || !got.Expires.IsZero() {
		t.Errorf("%+v", got)
	}
	// No answer works twice.
	if _, _, err := visit(right.String()); err == nil {
		t.Error("the callback address still listens")
	}
	if err := a.Finish(right.String()); !errors.Is(err, errEnded) {
		t.Errorf("pasted again: %v", err)
	}

	// After the end.
	late := redirected(t, other)
	if err := other.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := visit(late.String()); err == nil {
		t.Error("an ended attempt listens")
	}
	if err := other.Finish(late.String()); !errors.Is(err, errEnded) {
		t.Errorf("after the end: %v", err)
	}
}

func TestAPastedAddressEndsTheAttempt(t *testing.T) {
	g := testlogin.New(t)
	a := begin(t, g, nil)
	right := redirected(t, a).String()
	if err := a.Finish(" " + right + " "); err != nil {
		t.Fatal(err)
	}
	wait(t, a)
	if _, _, err := visit(right); err == nil {
		t.Error("the callback address still listens")
	}

	ended := begin(t, g, nil)
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ended.Wait(gone); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
}

func TestIssuerAndErrorAnswers(t *testing.T) {
	g := testlogin.New(t)
	answer := func(edit func(url.Values)) error {
		t.Helper()
		a := begin(t, g, func(c *Config) { c.Hidden = []string{"mulch-value"} })
		if _, _, err := visit(edited(redirected(t, a), edit)); err != nil {
			t.Fatal(err)
		}
		_, err := a.Wait(context.Background())
		return err
	}
	has(t, answer(func(q url.Values) { q.Set("iss", "https://other.example") }), "another login service")
	has(t, answer(func(q url.Values) { q.Del("iss") }), "none where it has to")
	has(t, answer(func(q url.Values) { q.Del("code") }), "has no code")

	denied := func(issuer string) func(url.Values) {
		return func(q url.Values) {
			q.Del("code")
			q.Set("error", "access_denied\x1b[2J")
			q.Set("error_description", "no\nmulch-value "+strings.Repeat("x", 500))
			if issuer == "" {
				q.Del("iss")
			} else {
				q.Set("iss", issuer)
			}
		}
	}
	for _, issuer := range []string{g.Service, ""} {
		err := answer(denied(issuer))
		has(t, err, "access_denied[2J", "[redacted]", "...")
		if strings.ContainsAny(err.Error(), "\x1b\n") || strings.Contains(err.Error(), "mulch") || len(err.Error()) > 600 {
			t.Errorf("shown: %q", err)
		}
	}
	err := answer(denied("https://other.example"))
	has(t, err, "another login service")
	if strings.Contains(err.Error(), "access_denied") {
		t.Errorf("the text of another service: %v", err)
	}
	if _, refreshes := g.Counts(); refreshes != 0 {
		t.Error("a refresh")
	}

	// A service that does not say that it names itself may leave it out, and may name itself.
	g.Change(func(r *testlogin.Rules) { r.NoIss = true })
	if err := answer(func(url.Values) {}); err != nil {
		t.Error(err)
	}
	if err := answer(func(q url.Values) { q.Set("iss", g.Service) }); err != nil {
		t.Error(err)
	}
	has(t, answer(func(q url.Values) { q.Set("iss", "https://other.example") }), "another login service")
}

func TestARefusedCodeQuotesNothing(t *testing.T) {
	g := testlogin.New(t)
	g.Change(func(r *testlogin.Rules) { r.TokenStatus, r.TokenError = http.StatusBadRequest, "invalid_grant" })
	a := begin(t, g, nil)
	if _, _, err := visit(redirected(t, a).String()); err != nil {
		t.Fatal(err)
	}
	_, err := a.Wait(context.Background())
	has(t, err, "refused the code (status 400, invalid_grant)")
}

// metadata answers the metadata of the server, which names these login services.
func metadata(g *testlogin.Garden, services ...string) func(http.ResponseWriter, *http.Request) bool {
	return func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/.well-known/oauth-protected-resource/mcp" {
			return false
		}
		w.Header().Set("Content-Type", "application/json")
		// reason: the client of a test is there
		_ = json.MarshalWrite(w, map[string]any{"resource": g.URL, "authorization_servers": services})
		return true
	}
}

func TestAddresses(t *testing.T) {
	g := testlogin.New(t)
	named := func(service string, parts ...string) {
		t.Helper()
		g.Change(func(r *testlogin.Rules) { r.First = metadata(g, service) })
		_ = refused(t, Config{Server: g.URL}, parts...)
	}
	named("http://login.example", `"http://login.example"`, "it is not https")
	named(strings.Replace(g.Service, "//", "//gardener:spade@", 1), "it has a user name")

	other := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(other.Close)
	g.Change(func(r *testlogin.Rules) {
		r.First = func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.HasPrefix(r.URL.Path, "/.well-known/") {
				return false
			}
			http.Redirect(w, r, other.URL+"/moved", http.StatusFound)
			return true
		}
	})
	_ = refused(t, Config{Server: g.URL}, "no login service was found", "a redirect of", "to another origin")

	// An open server needs a login service to name, and then a login is made.
	g.Change(func(r *testlogin.Rules) { *r = testlogin.Rules{Open: true} })
	_ = refused(t, Config{Server: g.URL}, "needs no login, and names no login service")
	if registrations, _ := g.Counts(); registrations != 0 {
		t.Errorf("%d registrations", registrations)
	}
	// Such a redirect of one address does not hide the metadata at the next one.
	g.Change(func(r *testlogin.Rules) {
		r.First = func(w http.ResponseWriter, r *http.Request) bool {
			switch r.URL.Path {
			case "/.well-known/oauth-protected-resource/mcp":
				http.Redirect(w, r, other.URL+"/moved", http.StatusFound)
			case "/.well-known/oauth-protected-resource":
				w.Header().Set("Content-Type", "application/json")
				// reason: the client of a test is there
				_ = json.MarshalWrite(w, map[string]any{
					"resource": strings.TrimSuffix(g.URL, "/mcp"), "authorization_servers": []string{g.Service},
				})
			default:
				return false
			}
			return true
		}
	})
	begin(t, g, nil)
	g.Change(func(r *testlogin.Rules) { r.First = metadata(g, g.Service) })
	begin(t, g, nil)

	g.Change(func(r *testlogin.Rules) {
		*r = testlogin.Rules{First: func(w http.ResponseWriter, _ *http.Request) bool {
			w.WriteHeader(http.StatusInternalServerError)
			return true
		}}
	})
	_ = refused(t, Config{Server: g.URL}, "the server answered 500")
}

// network answers each request without a network. It is a server and its login service with names of the network.
type network struct {
	lock sync.Mutex
	// service, authorization and token are what the metadata names.
	service, authorization, token string
	seen                          []string
}

func (n *network) RoundTrip(r *http.Request) (*http.Response, error) {
	n.lock.Lock()
	defer n.lock.Unlock()
	n.seen = append(n.seen, r.URL.String())
	answer := httptest.NewRecorder()
	send := func(status int, value map[string]any) {
		answer.Header().Set("Content-Type", "application/json")
		answer.WriteHeader(status)
		// reason: a recorder takes each write
		_ = json.MarshalWrite(answer, value)
	}
	switch {
	case r.URL.Path == "/mcp":
		answer.Header().Set("WWW-Authenticate", "Bearer")
		answer.WriteHeader(http.StatusUnauthorized)
	case strings.HasPrefix(r.URL.Path, "/.well-known/oauth-protected-resource"):
		send(http.StatusOK, map[string]any{
			"resource": "https://garden.example/mcp", "authorization_servers": []string{n.service},
		})
	case r.URL.Path == "/.well-known/oauth-authorization-server":
		send(http.StatusOK, map[string]any{
			"issuer": n.service, "authorization_endpoint": n.authorization, "token_endpoint": n.token,
			"registration_endpoint": n.service + "/register", "response_types_supported": []string{"code"},
			"code_challenge_methods_supported": []string{"S256"},
		})
	case r.URL.Path == "/register":
		send(http.StatusCreated, map[string]any{"client_id": "beds", "token_endpoint_auth_method": "none"})
	case r.URL.Path == "/token":
		send(http.StatusOK, map[string]any{"access_token": testlogin.Access + "1", "token_type": "Bearer"})
	default:
		answer.WriteHeader(http.StatusNotFound)
	}
	if r.Body == nil {
		return answer.Result(), nil
	}
	return answer.Result(), r.Body.Close()
}

func (n *network) use(t *testing.T) {
	t.Helper()
	old := Transport
	Transport = n
	t.Cleanup(func() { Transport = old })
}

func TestAServerOfTheNetworkReachesNothingOnThisComputer(t *testing.T) {
	const garden, service = "https://garden.example/mcp", "https://login.example"
	good := network{service: service, authorization: service + "/authorize", token: service + "/token"}
	for name, c := range map[string]struct {
		edit func(*network)
		why  string
	}{
		"the service over http":  {func(n *network) { n.service = "http://127.0.0.1:9" }, "on this computer"},
		"the service over https": {func(n *network) { n.service = "https://localhost" }, "on this computer"},
		"the token address":      {func(n *network) { n.token = "https://[::1]/token" }, "on this computer"},
		"the authorization":      {func(n *network) { n.authorization = "https://127.0.0.1/authorize" }, "on this computer"},
		"http of the network":    {func(n *network) { n.token = "http://login.example/token" }, "not https"},
		"an unspecified address": {func(n *network) { n.token = "https://0.0.0.0/token" }, "on this computer"},
	} {
		t.Run(name, func(t *testing.T) {
			other := network{service: good.service, authorization: good.authorization, token: good.token}
			c.edit(&other)
			other.use(t)
			_ = refused(t, Config{Server: garden}, c.why)
		})
	}

	good.use(t)
	a, err := Start(context.Background(), Config{Server: garden, Host: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	address, err := url.Parse(a.Address)
	if err != nil {
		t.Fatal(err)
	}
	pasted := address.Query().Get("redirect_uri") + "?code=c&state=" + address.Query().Get("state")
	if err := a.Finish(pasted); err != nil {
		t.Fatal(err)
	}
	got := wait(t, a)
	if got.Server != "https://garden.example" || got.TokenURL != service+"/token" {
		t.Errorf("%+v", got)
	}

	// A refresh has the same rule, also for a login that was stored with such an address.
	got.Refresh, got.TokenURL = testlogin.Refresh+"1", "http://127.0.0.1:9/token"
	_, err = renew(context.Background(), got)
	has(t, err, "on this computer")
	if !errors.Is(err, ErrNeeded) {
		t.Error(err)
	}
}

func TestClients(t *testing.T) {
	free := func() int {
		t.Helper()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address := listener.Addr().(*net.TCPAddr)
		if err := listener.Close(); err != nil {
			t.Fatal(err)
		}
		return address.Port
	}
	login := func(g *testlogin.Garden, edit func(*Config)) (Login, *url.URL) {
		t.Helper()
		a := begin(t, g, edit)
		back := redirected(t, a)
		if _, _, err := visit(back.String()); err != nil {
			t.Fatal(err)
		}
		return wait(t, a), back
	}

	t.Run("registered by the service", func(t *testing.T) {
		g := testlogin.New(t)
		got, _ := login(g, nil)
		if registrations, _ := g.Counts(); registrations != 1 || got.ClientSecret != "" || got.ClientID == "" {
			t.Errorf("%d %+v", registrations, got)
		}
	})
	t.Run("declared, with localhost and a port", func(t *testing.T) {
		g, port := testlogin.New(t), free()
		want := "http://localhost:" + strconv.Itoa(port) + "/callback"
		g.Change(func(r *testlogin.Rules) { r.Client, r.Callback, r.NoRegistration = "shed", want, true })
		a := begin(t, g, func(c *Config) { c.ClientID, c.Host, c.Port = "shed", "localhost", port })
		back := redirected(t, a)
		if got := back.Scheme + "://" + back.Host + back.Path; got != want {
			t.Errorf("%s", got)
		}
		// Each of the two addresses of "localhost" answers.
		for _, listener := range a.listeners {
			address := *back
			address.Host = listener.Addr().String()
			status, _, err := visit(edited(&address, func(q url.Values) { q.Set("state", "other") }))
			if err != nil || status != http.StatusBadRequest {
				t.Errorf("%s: %d %v", address.Host, status, err)
			}
		}
		if _, _, err := visit(back.String()); err != nil {
			t.Fatal(err)
		}
		wait(t, a)
	})
	t.Run("given with a secret", func(t *testing.T) {
		g := testlogin.New(t)
		g.Change(func(r *testlogin.Rules) { r.Client, r.Secret, r.NoRegistration = "shed", testlogin.ClientSecret, true })
		got, back := login(g, func(c *Config) { c.ClientID, c.ClientSecret = "shed", testlogin.ClientSecret })
		if got.ClientSecret != testlogin.ClientSecret || got.InHeader || back.Hostname() != "127.0.0.1" {
			t.Errorf("%v %v %s", got.ClientSecret != "", got.InHeader, back)
		}
		a := begin(t, g, func(c *Config) { c.ClientID, c.ClientSecret = "shed", "other-secret" })
		if _, _, err := visit(redirected(t, a).String()); err != nil {
			t.Fatal(err)
		}
		_, err := a.Wait(context.Background())
		has(t, err, "refused the code (status 401, invalid_client)")
	})
	t.Run("a service that registers none", func(t *testing.T) {
		g := testlogin.New(t)
		g.Change(func(r *testlogin.Rules) { r.NoRegistration = true })
		var none *NoClientError
		err := refused(t, Config{Server: g.URL}, "did not register a client")
		if !errors.As(err, &none) || !none.AnyPort || none.Callback != "http://127.0.0.1/callback" {
			t.Errorf("%#v", err)
		}
		port := free()
		err = refused(t, Config{Server: g.URL, Port: port}, "did not register a client")
		if !errors.As(err, &none) || none.AnyPort || none.Callback != "http://127.0.0.1:"+strconv.Itoa(port)+"/callback" {
			t.Errorf("%#v", err)
		}
	})
	t.Run("a refused registration", func(t *testing.T) {
		g := testlogin.New(t)
		g.Change(func(r *testlogin.Rules) {
			r.First = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/register" {
					return false
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"invalid_redirect_uri","error_description":"not\u001b this"}`)
				return true
			}
		})
		_ = refused(t, Config{Server: g.URL}, "did not register a client (invalid_redirect_uri not this)")
	})
	t.Run("declared callback addresses", func(t *testing.T) {
		g, port := testlogin.New(t), free()
		declared := "http://127.0.0.1:" + strconv.Itoa(port) + "/shed/back"
		_, back := login(g, func(c *Config) { c.Callback, c.Port = declared, free() })
		if back.Host+back.Path != "127.0.0.1:"+strconv.Itoa(port)+"/shed/back" {
			t.Errorf("%s", back)
		}
		_, back = login(g, func(c *Config) { c.Callback, c.Port = "http://localhost/back", port })
		if back.Host+back.Path != "localhost:"+strconv.Itoa(port)+"/back" {
			t.Errorf("%s", back)
		}
		_, back = login(g, func(c *Config) { c.Callback = "http://127.0.0.1" })
		if back.Port() == "" || back.Path != "" && back.Path != "/" {
			t.Errorf("%s", back)
		}
	})
	t.Run("a port in use", func(t *testing.T) {
		g := testlogin.New(t)
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := listener.Close(); err != nil {
				t.Error(err)
			}
		}()
		_ = refused(t, Config{Server: g.URL, Port: listener.Addr().(*net.TCPAddr).Port}, "is in use")
	})
	t.Run("asked scopes", func(t *testing.T) {
		g := testlogin.New(t)
		g.Change(func(r *testlogin.Rules) { r.Scopes = []string{"beds"} })
		a := begin(t, g, func(c *Config) { c.Scopes = []string{"paths", "dig"} })
		if !slices.Equal(a.Scopes, []string{"dig", "offline_access", "paths"}) {
			t.Errorf("%v", a.Scopes)
		}
	})
}

// kept is a stored login of one server, made with a real attempt.
func kept(t *testing.T, g *testlogin.Garden) (secrets.Store, string, secrets.Binding, Login) {
	t.Helper()
	beech := testrepo.Isolate(t)
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	a := begin(t, g, nil)
	if _, _, err := visit(redirected(t, a).String()); err != nil {
		t.Fatal(err)
	}
	found := wait(t, a)
	values := secrets.Open(home, "file")
	binding := secrets.Binding{
		Source: "/garden", Package: "beds", Server: "almanac", Origin: found.Server, Login: true,
	}
	if err := Save(context.Background(), values, binding, g.Service, found); err != nil {
		t.Fatal(err)
	}
	return values, beech, binding, found
}

func stored(t *testing.T, values secrets.Store, binding secrets.Binding) (Login, bool) {
	t.Helper()
	_, found, ok, err := read(context.Background(), values, binding)
	if err != nil {
		t.Fatal(err)
	}
	return found, ok
}

func TestRefresh(t *testing.T) {
	ctx := context.Background()
	t.Run("rotates, and several callers ask once", func(t *testing.T) {
		g := testlogin.New(t)
		values, home, binding, old := kept(t, g)
		g.Change(func(r *testlogin.Rules) { r.ExpiresIn = 3600 })
		var running sync.WaitGroup
		results := make([]Login, 5)
		for i := range results {
			running.Go(func() {
				var err error
				if results[i], err = Refresh(ctx, values, home, binding, old); err != nil {
					t.Error(err)
				}
			})
		}
		running.Wait()
		now, _ := stored(t, values, binding)
		for _, result := range results {
			if result.Access != now.Access || result.Access == old.Access || now.Refresh == old.Refresh {
				t.Errorf("%+v", result)
			}
		}
		if _, refreshes := g.Counts(); refreshes != 1 {
			t.Errorf("%d refreshes", refreshes)
		}
		if now.Expired() || now.Due() {
			t.Error("the new token is due")
		}
		// The used refresh token is refused, so the stored one is the one that works.
		if _, err := Refresh(ctx, values, home, binding, now); err != nil {
			t.Error(err)
		}
		_, err := renew(ctx, old)
		has(t, err, "invalid_grant")
	})
	t.Run("keeps the refresh token without a new one", func(t *testing.T) {
		g := testlogin.New(t)
		values, home, binding, old := kept(t, g)
		g.Change(func(r *testlogin.Rules) { r.KeepRefresh = true })
		next, err := Refresh(ctx, values, home, binding, old)
		now, _ := stored(t, values, binding)
		if err != nil || next.Access == old.Access || now.Refresh != old.Refresh || now.Access != next.Access {
			t.Errorf("%v %+v", err, now)
		}
	})
	t.Run("fails, and the login stays", func(t *testing.T) {
		g := testlogin.New(t)
		values, home, binding, old := kept(t, g)
		fails := func(want error, parts ...string) {
			t.Helper()
			_, err := Refresh(ctx, values, home, binding, old)
			has(t, err, parts...)
			if !errors.Is(err, want) {
				t.Errorf("%v", err)
			}
			if now, ok := stored(t, values, binding); !ok || now.Access != old.Access {
				t.Error("the login changed")
			}
		}
		for _, status := range []int{http.StatusServiceUnavailable, http.StatusTooManyRequests} {
			g.Change(func(r *testlogin.Rules) { r.TokenStatus = status })
			fails(ErrUnreachable)
		}
		g.Change(func(r *testlogin.Rules) { r.TokenStatus, r.TokenError = http.StatusBadRequest, "invalid_grant" })
		fails(ErrNeeded, "status 400, invalid_grant")
		g.Change(func(r *testlogin.Rules) { *r = testlogin.Rules{} })
		g.Forget()
		fails(ErrNeeded, "invalid_grant")

		g.Change(func(r *testlogin.Rules) {
			r.First = func(http.ResponseWriter, *http.Request) bool { panic(http.ErrAbortHandler) }
		})
		fails(ErrUnreachable)
	})
	t.Run("without a refresh token", func(t *testing.T) {
		g := testlogin.New(t)
		g.Change(func(r *testlogin.Rules) { r.NoRefresh, r.ExpiresIn = true, 30 })
		values, home, binding, old := kept(t, g)
		if old.Due() {
			t.Error("a token that still works is due")
		}
		_, err := Refresh(ctx, values, home, binding, old)
		has(t, err, "no refresh token")
	})
	t.Run("of a login that was removed", func(t *testing.T) {
		g := testlogin.New(t)
		values, home, binding, old := kept(t, g)
		if err := values.Remove(ctx, func(secrets.Binding) bool { return true }); err != nil {
			t.Fatal(err)
		}
		_, err := Refresh(ctx, values, home, binding, old)
		has(t, err, "the login was removed")
		if _, refreshes := g.Counts(); refreshes != 0 {
			t.Error("the service was asked")
		}
	})
	t.Run("does not bring back a login that is removed meanwhile", func(t *testing.T) {
		g := testlogin.New(t)
		values, home, binding, old := kept(t, g)
		g.Change(func(r *testlogin.Rules) {
			r.First = func(http.ResponseWriter, *http.Request) bool {
				if err := values.Remove(ctx, func(secrets.Binding) bool { return true }); err != nil {
					t.Error(err)
				}
				return false
			}
		})
		if _, err := Refresh(ctx, values, home, binding, old); err != nil {
			t.Fatal(err)
		}
		if _, ok := stored(t, values, binding); ok {
			t.Error("the login is back")
		}
	})
	t.Run("gives the token that cannot be stored", func(t *testing.T) {
		g := testlogin.New(t)
		values, home, binding, old := kept(t, g)
		file := filepath.Join(home, "credentials.json")
		g.Change(func(r *testlogin.Rules) {
			r.First = func(http.ResponseWriter, *http.Request) bool {
				if err := errors.Join(os.Remove(file), os.Mkdir(file, 0o700)); err != nil {
					t.Error(err)
				}
				return false
			}
		})
		next, err := Refresh(ctx, values, home, binding, old)
		has(t, err, "not stored")
		if !errors.Is(err, ErrNotStored) || next.Access == "" || next.Access == old.Access {
			t.Errorf("%v %+v", err, next)
		}
	})
}
