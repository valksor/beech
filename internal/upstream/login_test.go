package upstream

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/login"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testlogin"
	"github.com/valksor/beech/internal/testrepo"
)

func stored(t *testing.T) secrets.Store {
	t.Helper()
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	return secrets.Open(home, "file")
}

// logIn logs in to a server as "beech server login" does, without a terminal and a browser.
func logIn(t *testing.T, view catalog.View, name string, scopes ...string) {
	t.Helper()
	ctx := context.Background()
	server := named(t, view, name)
	target, err := LoginTarget(ctx, view, server)
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := login.Start(ctx, login.Config{
		Server: target.URL, Headers: target.Headers, Scopes: scopes, Host: "127.0.0.1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := testlogin.Browse(attempt.Address); err != nil {
		t.Fatal(err)
	}
	result, err := attempt.Wait(ctx)
	if err := errors.Join(err, attempt.Close()); err != nil {
		t.Fatal(err)
	}
	if err := login.Save(ctx, stored(t), LoginBinding(server), attempt.Service, result); err != nil {
		t.Fatal(err)
	}
}

func logOut(t *testing.T) {
	t.Helper()
	if err := stored(t).Remove(context.Background(), func(b secrets.Binding) bool { return b.Login }); err != nil {
		t.Fatal(err)
	}
}

// unleaked fails when a text, or a file apart from credentials.json, has a token, a code or a secret.
func unleaked(t *testing.T, g *testlogin.Garden, texts ...string) {
	t.Helper()
	planted := g.Planted()
	check := func(where, text string) {
		for _, secret := range planted {
			if strings.Contains(text, secret) {
				t.Errorf("%s has %q", where, secret)
			}
		}
	}
	for _, text := range texts {
		check(text, text)
	}
	err := filepath.WalkDir(os.Getenv("HOME"), func(name string, found fs.DirEntry, err error) error {
		if err != nil || !found.Type().IsRegular() || found.Name() == "credentials.json" {
			return err
		}
		check(name, testrepo.Read(t, name))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// authorizations are the Authorization headers of the requests of the server, without the doubles.
func authorizations(g *testlogin.Garden) []string {
	headers, paths := g.Requests()
	var found []string
	for i, header := range headers {
		if paths[i] == "/mcp" {
			found = append(found, header.Get("Authorization"))
		}
	}
	slices.Sort(found)
	return slices.Compact(found)
}

func TestALoginGoesToItsServer(t *testing.T) {
	g := testlogin.New(t)
	view := shed(t, declarations{"almanac": remote(g.URL, nil)}, nil)
	before := failure(t, view, "almanac", LoginNeeded, "a person can log in with: beech server login almanac")
	logIn(t, view, "almanac")
	session := connect(t, view, "almanac")
	if got := call(t, session, "report"); got != "ran report" {
		t.Errorf("%q", got)
	}
	_, err := invoke(context.Background(), session, "boom", nil)
	_ = checked(t, err, Failed, "bad key Bearer [redacted]")
	tools := session.Tools()
	if tools[0].Description != "Uses Bearer [redacted]" || session.Name != "garden Bearer [redacted]" {
		t.Errorf("%q %q", tools[0].Description, session.Name)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	unleaked(t, g, before.Error(), err.Error(), session.Name, tools[0].Description, strings.Join(session.Warnings, " "))

	// No rule, "beech run" or headersHelper gets it as a value.
	server := named(t, view, "almanac")
	values, err := stored(t).Values(context.Background(), bindingOf(server))
	if err != nil || len(values) != 0 {
		t.Errorf("%v %v", values, err)
	}
}

func TestWhoGetsALogin(t *testing.T) {
	g := testlogin.New(t)
	helper := `printf '{"Authorization":"Bearer of-the-helper"}'`
	view := shed(t, declarations{
		"almanac": remote(g.URL, nil), "twin": remote(g.URL, nil),
		"declared": remote(g.URL, map[string]any{"headers": map[string]any{"authorization": "Bearer declared"}}),
		"helped":   remote(g.URL, map[string]any{"headersHelper": helper}),
		"plain":    remote(g.URL, map[string]any{"headersHelper": `printf '{"X-Beds":"two"}'`}),
		"filled": remote("${PLACE:-"+strings.TrimSuffix(g.URL, "/mcp")+"}/mcp",
			nil),
	}, nil)
	logIn(t, view, "almanac")

	without := func(server catalog.Server) {
		t.Helper()
		_, err := Connect(context.Background(), view, server)
		_ = checked(t, err, LoginNeeded)
	}
	without(named(t, view, "twin"))
	other := named(t, view, "almanac")
	other.Source = "/another/garden"
	without(other)
	own := named(t, view, "almanac")
	own.Source, own.Package = "", ""
	without(own)
	// A login of the origin that the URL had before.
	moved := named(t, view, "almanac")
	moved.Definition.URL = strings.Replace(g.URL, "127.0.0.1", "localhost", 1)
	without(moved)
	if got := authorizations(g); !slices.Equal(got, []string{""}) {
		t.Errorf("sent: %v", got)
	}

	// A login is not stored for a server that declares the header itself, and one that is there is not sent.
	_, err := LoginTarget(context.Background(), view, named(t, view, "declared"))
	_ = checked(t, err, Failed, "declares an Authorization header")
	declared := named(t, view, "almanac")
	declared.Definition = named(t, view, "declared").Definition
	declared.Definition.Headers = map[string]string{"authorization": "Bearer ${ABSENT:-declared}"}
	_, err = Connect(context.Background(), view, declared)
	_ = checked(t, err, CredentialRefused)

	// The header of a headersHelper wins.
	logIn(t, view, "plain")
	target, err := LoginTarget(context.Background(), view, named(t, view, "helped"))
	if err != nil || !target.Overridden || target.Headers.Get("Authorization") != "" || len(target.InAddress) != 0 {
		t.Errorf("%v %+v", err, target)
	}
	logIn(t, view, "helped")
	_, err = Connect(context.Background(), view, named(t, view, "helped"))
	_ = checked(t, err, CredentialRefused)
	got := authorizations(g)
	if !slices.Contains(got, "Bearer of-the-helper") || !slices.Contains(got, "Bearer declared") || len(got) != 3 {
		t.Errorf("sent: %v", got)
	}
	// Else the helper and the login are both sent.
	if got := call(t, connect(t, view, "plain"), "report"); got != "ran report" {
		t.Errorf("%q", got)
	}
	headers, _ := g.Requests()
	last := headers[len(headers)-1]
	if last.Get("X-Beds") != "two" || !strings.HasPrefix(last.Get("Authorization"), "Bearer "+testlogin.Access) {
		t.Errorf("%v", last)
	}

	// The filled-in origin counts too.
	logIn(t, view, "filled")
	connect(t, view, "filled")
	keep(t, view, "filled", "PLACE", strings.Replace(strings.TrimSuffix(g.URL, "/mcp"), "127.0.0.1", "localhost", 1), "")
	_, err = Connect(context.Background(), view, named(t, view, "filled"))
	_ = checked(t, err, CredentialRefused)
	target, err = LoginTarget(context.Background(), view, named(t, view, "filled"))
	if err != nil || !slices.Equal(target.InAddress, []string{"PLACE"}) {
		t.Errorf("%v %v", err, target.InAddress)
	}
}

func TestAnAddedServerHasItsOwnLogin(t *testing.T) {
	g := testlogin.New(t)
	view := shed(t, declarations{"almanac": remote(g.URL, nil)}, nil)
	logIn(t, view, "almanac")
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	testrepo.Write(t, home.Dir(), map[string]string{"config.json": `{"version":1,"secret_store":"file",` +
		`"own_servers":{"barn":{"type":"http","url":"` + g.URL + `"}},` +
		`"rules":[{"name":"r","global":true,"packages":["beds@shed"],"items":["server/barn"]}]}`})
	view = catalog.Resolve(catalog.Caller{Dir: testrepo.Dir(t), Role: scope.DefaultRole})
	_ = failure(t, view, "barn", LoginNeeded, "beech server login barn")
	logIn(t, view, "barn")
	connect(t, view, "barn")
	connect(t, view, "almanac")
}

func TestAPoolRenewsAndReconnects(t *testing.T) {
	g := testlogin.New(t)
	view := shed(t, declarations{"almanac": remote(g.URL, nil)}, nil)
	var problems []error
	var lock sync.Mutex
	pool := NewPool(Events{Problem: func(err error) {
		lock.Lock()
		defer lock.Unlock()
		problems = append(problems, err)
	}})
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Error(err)
		}
	})
	use := func() (*Session, error) {
		t.Helper()
		session, release, err := pool.Use(context.Background(), view, named(t, view, "almanac"), Modes{})
		if err == nil {
			release()
		}
		return session, err
	}
	used := func() *Session {
		t.Helper()
		session, err := use()
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	_, err := use()
	_ = checked(t, err, LoginNeeded)

	// The token of this login ends at once, so the connection renews it before its first request.
	g.Change(func(r *testlogin.Rules) { r.ExpiresIn = 1 })
	logIn(t, view, "almanac")
	g.Change(func(r *testlogin.Rules) { r.ExpiresIn = 3600 })
	session := used()
	if _, refreshes := g.Counts(); refreshes != 1 {
		t.Fatalf("%d refreshes", refreshes)
	}

	// The server answers 401 to a token that has not ended. Several calls renew it once.
	g.Revoke()
	var running sync.WaitGroup
	for range 4 {
		running.Go(func() {
			result, err := invoke(context.Background(), session, "report", map[string]any{})
			if err != nil || result.IsError {
				t.Errorf("%+v %v", result, err)
			}
		})
	}
	running.Wait()
	if _, refreshes := g.Counts(); refreshes != 2 {
		t.Errorf("%d refreshes", refreshes)
	}
	if used() != session {
		t.Error("another connection after a refresh")
	}
	tokens := slices.DeleteFunc(g.Planted(), func(text string) bool {
		return !strings.HasPrefix(text, testlogin.Access) && !strings.HasPrefix(text, testlogin.Refresh)
	})
	unleaked(t, g, session.redact(strings.Join(tokens, " ")))

	// After a logout, the next call has no token.
	logOut(t)
	_, err = use()
	_ = checked(t, err, LoginNeeded)
	logIn(t, view, "almanac")
	second := used()
	if second == session {
		t.Error("the same connection after a logout")
	}
	logIn(t, view, "almanac")
	if used() == second {
		t.Error("the same connection after a new login")
	}
	if len(problems) != 0 {
		t.Error(problems)
	}
}

func TestTooFewScopes(t *testing.T) {
	g := testlogin.New(t)
	g.Change(func(r *testlogin.Rules) { r.Scopes = []string{"beds"} })
	view := shed(t, declarations{"almanac": remote(g.URL, nil)}, nil)
	logIn(t, view, "almanac")
	_, err := invoke(context.Background(), connect(t, view, "almanac"), "dig", map[string]any{})
	_ = checked(t, err, CredentialRefused, "too few scopes",
		"beech server login almanac --scope beds --scope dig --scope offline_access")
	logIn(t, view, "almanac", "beds", "dig", "offline_access")
	if got := call(t, connect(t, view, "almanac"), "dig"); got != "ran dig" {
		t.Errorf("%q", got)
	}
}

func TestARefreshThatFails(t *testing.T) {
	g := testlogin.New(t)
	view := shed(t, declarations{"almanac": remote(g.URL, nil)}, nil)
	g.Change(func(r *testlogin.Rules) { r.ExpiresIn = 1 })
	logIn(t, view, "almanac")

	// Before the first request.
	g.Change(func(r *testlogin.Rules) { r.TokenStatus = http.StatusServiceUnavailable })
	err := failure(t, view, "almanac", NotReachable, "cannot renew its login", "the login stays")
	g.Change(func(r *testlogin.Rules) { r.TokenStatus, r.TokenError = http.StatusBadRequest, "invalid_grant" })
	refused := failure(t, view, "almanac", LoginNeeded, "invalid_grant", "beech server login almanac")
	unleaked(t, g, err.Error(), refused.Error())
	g.Change(func(r *testlogin.Rules) { *r = testlogin.Rules{ExpiresIn: 3600} })
	session := connect(t, view, "almanac")

	// After a 401, on an open connection.
	g.Change(func(r *testlogin.Rules) { r.TokenStatus = http.StatusServiceUnavailable })
	g.Revoke()
	_, failed := invoke(context.Background(), session, "report", map[string]any{})
	_ = checked(t, failed, NotReachable, "cannot renew its login")
	g.Change(func(r *testlogin.Rules) { r.TokenStatus = 0 })
	session = connect(t, view, "almanac")

	// A server that answers 401 to each token.
	_, before := g.Counts()
	g.Change(func(r *testlogin.Rules) {
		r.First = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path != "/mcp" {
				return false
			}
			w.WriteHeader(http.StatusUnauthorized)
			return true
		}
	})
	_, failed = invoke(context.Background(), session, "report", map[string]any{})
	_ = checked(t, failed, LoginNeeded, "to its login", "beech server login almanac")
	if _, after := g.Counts(); after != before+1 {
		t.Errorf("%d refreshes", after-before)
	}
	unleaked(t, g, failed.Error())
}

func TestANewTokenThatCannotBeStored(t *testing.T) {
	g := testlogin.New(t)
	view := shed(t, declarations{"almanac": remote(g.URL, nil)}, nil)
	g.Change(func(r *testlogin.Rules) { r.ExpiresIn = 1 })
	logIn(t, view, "almanac")
	file := filepath.Join(os.Getenv("BEECH_HOME"), "credentials.json")
	g.Change(func(r *testlogin.Rules) {
		r.ExpiresIn = 3600
		r.First = func(_ http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path == "/token" {
				if err := errors.Join(os.Remove(file), os.Mkdir(file, 0o700)); err != nil {
					t.Error(err)
				}
			}
			return false
		}
	})
	session := connect(t, view, "almanac")
	if got := call(t, session, "report"); got != "ran report" {
		t.Errorf("%q", got)
	}
	warnings := strings.Join(session.Warnings, " ")
	if !strings.Contains(warnings, "almanac: the new token is not stored") {
		t.Errorf("%q", warnings)
	}
	unleaked(t, g, warnings)
}
