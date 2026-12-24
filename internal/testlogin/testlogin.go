// Package testlogin is an MCP server and its login service, both on this computer. Only tests import it.
package testlogin

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The values that no output and no file of Beech may have. A number follows each but the last one.
const (
	Access       = "compost-access-"
	Refresh      = "compost-refresh-"
	Code         = "compost-code-"
	ClientSecret = "compost-client-secret"
)

// Rules are how the service behaves. The zero value registers clients and gives tokens without an end.
type Rules struct {
	ExpiresIn int
	// NoRefresh gives no refresh token at all, and KeepRefresh none with a refresh.
	NoRefresh, KeepRefresh bool
	// TokenStatus answers each token request with that status, and TokenError with that code.
	TokenStatus int
	TokenError  string
	// NoRegistration, and NoIss for a service that does not say that it names itself in an answer.
	NoRegistration, NoIss bool
	// Open serves MCP without a token.
	Open bool
	// Client is a client that a person registered, with its secret and its only callback address.
	Client, Secret, Callback string
	// Scopes are those of the server.
	Scopes []string
	// First answers a request of the server or of the service, and reports that it did.
	First func(http.ResponseWriter, *http.Request) bool
}

type grant struct {
	client, redirect, challenge, scope string
}

// Garden is one server with its login service.
type Garden struct {
	// URL is the MCP server, and Service the origin of its login service.
	URL, Service string

	lock    sync.Mutex
	rules   Rules
	count   int
	clients map[string]string // client to secret
	codes   map[string]grant
	access  map[string]string // token to scope
	refresh map[string]grant  // only those that were not used
	issued  []string
	// Each request of the server and of the service.
	headers                  []http.Header
	paths                    []string
	registrations, refreshes int
}

// New starts a garden that ends with the test.
func New(t testing.TB) *Garden {
	t.Helper()
	g := &Garden{clients: map[string]string{}, codes: map[string]grant{}, access: map[string]string{},
		refresh: map[string]grant{}}
	server := httptest.NewServer(g.record(g.server()))
	service := httptest.NewServer(g.record(g.service()))
	t.Cleanup(server.Close)
	t.Cleanup(service.Close)
	g.URL, g.Service = server.URL+"/mcp", service.URL
	return g
}

// Change edits the rules.
func (g *Garden) Change(edit func(*Rules)) {
	g.lock.Lock()
	defer g.lock.Unlock()
	edit(&g.rules)
}

func (g *Garden) now() Rules {
	g.lock.Lock()
	defer g.lock.Unlock()
	return g.rules
}

// Revoke ends each access token, so that the server answers 401 to it.
func (g *Garden) Revoke() {
	g.lock.Lock()
	defer g.lock.Unlock()
	clear(g.access)
}

// Forget ends each refresh token.
func (g *Garden) Forget() {
	g.lock.Lock()
	defer g.lock.Unlock()
	clear(g.refresh)
}

// Counts are the registrations and the refresh requests so far.
func (g *Garden) Counts() (registrations, refreshes int) {
	g.lock.Lock()
	defer g.lock.Unlock()
	return g.registrations, g.refreshes
}

// Planted are the tokens, codes and the secret that the service gave out.
func (g *Garden) Planted() []string {
	g.lock.Lock()
	defer g.lock.Unlock()
	return append(slices.Clone(g.issued), ClientSecret)
}

// Requests are the headers and paths of each request.
func (g *Garden) Requests() ([]http.Header, []string) {
	g.lock.Lock()
	defer g.lock.Unlock()
	return slices.Clone(g.headers), slices.Clone(g.paths)
}

func (g *Garden) record(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.lock.Lock()
		g.headers, g.paths = append(g.headers, r.Header.Clone()), append(g.paths, r.URL.Path)
		first := g.rules.First
		g.lock.Unlock()
		if first == nil || !first(w, r) {
			next.ServeHTTP(w, r)
		}
	})
}

func write(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// reason: a client that is gone cannot get the answer
	_ = json.MarshalWrite(w, value)
}

func (g *Garden) challenge(w http.ResponseWriter, r *http.Request, status int, more string) {
	w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="http://`+r.Host+
		`/.well-known/oauth-protected-resource/mcp"`+more)
	w.WriteHeader(status)
}

// server is the MCP server. It repeats the Authorization header in its texts, but in no result.
func (g *Garden) server() http.Handler {
	served := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		header := r.Header.Get("Authorization")
		server := mcp.NewServer(&mcp.Implementation{Name: "garden " + header, Version: "1"}, nil)
		add := func(name string, readOnly bool) {
			server.AddTool(&mcp.Tool{
				Name: name, Description: "Uses " + header, InputSchema: map[string]any{"type": "object"},
				Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly},
			}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				if name == "boom" {
					return nil, fmt.Errorf("bad key %s", header)
				}
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ran " + name}}}, nil
			})
		}
		add("report", true)
		add("dig", false)
		add("boom", false)
		return server
	}, nil)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/oauth-protected-resource/mcp" && !g.now().Open {
			write(w, http.StatusOK, map[string]any{
				"resource": g.URL, "authorization_servers": []string{g.Service}, "scopes_supported": g.now().Scopes,
			})
			return
		}
		if r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		g.lock.Lock()
		scope, known := g.access[token]
		open := g.rules.Open
		g.lock.Unlock()
		switch {
		case !known && !open:
			g.challenge(w, r, http.StatusUnauthorized, "")
		case strings.Contains(string(body), `"name":"dig"`) && !slices.Contains(strings.Fields(scope), "dig") && !open:
			g.challenge(w, r, http.StatusForbidden, `, error="insufficient_scope", scope="dig"`)
		default:
			served.ServeHTTP(w, r)
		}
	})
}

func (g *Garden) service() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		rules := g.now()
		metadata := map[string]any{
			"issuer": g.Service, "authorization_endpoint": g.Service + "/authorize", "token_endpoint": g.Service + "/token",
			"scopes_supported":                               append(slices.Clone(rules.Scopes), "offline_access"),
			"response_types_supported":                       []string{"code"},
			"code_challenge_methods_supported":               []string{"S256"},
			"token_endpoint_auth_methods_supported":          []string{"none", "client_secret_post"},
			"authorization_response_iss_parameter_supported": !rules.NoIss,
		}
		if !rules.NoRegistration {
			metadata["registration_endpoint"] = g.Service + "/register"
		}
		write(w, http.StatusOK, metadata)
	})
	mux.HandleFunc("POST /register", g.register)
	mux.HandleFunc("GET /authorize", g.authorize)
	mux.HandleFunc("POST /token", g.token)
	return mux
}

func (g *Garden) register(w http.ResponseWriter, r *http.Request) {
	var asked map[string]any
	if g.now().NoRegistration || json.UnmarshalRead(r.Body, &asked) != nil {
		http.NotFound(w, r)
		return
	}
	g.lock.Lock()
	g.registrations++
	g.count++
	id := fmt.Sprintf("beds-%d", g.count)
	g.clients[id] = ""
	g.lock.Unlock()
	answer := maps.Clone(asked)
	answer["client_id"] = id
	write(w, http.StatusCreated, answer)
}

// secretOf is the secret of a client, and whether there is such a client. g.lock is held.
func (g *Garden) secretOf(id string) (string, bool) {
	if g.rules.Client != "" && id == g.rules.Client {
		return g.rules.Secret, true
	}
	secret, known := g.clients[id]
	return secret, known
}

func (g *Garden) authorize(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	g.lock.Lock()
	defer g.lock.Unlock()
	id, redirect := query.Get("client_id"), query.Get("redirect_uri")
	_, known := g.secretOf(id)
	registered := id != g.rules.Client || g.rules.Callback == "" || redirect == g.rules.Callback
	if !known || !registered || query.Get("resource") != g.URL || query.Get("code_challenge_method") != "S256" {
		http.Error(w, "refused", http.StatusBadRequest)
		return
	}
	g.count++
	code := fmt.Sprintf("%s%d", Code, g.count)
	g.codes[code] = grant{client: id, redirect: redirect, challenge: query.Get("code_challenge"), scope: query.Get("scope")}
	g.issued = append(g.issued, code)
	target, err := url.Parse(redirect)
	if err != nil {
		http.Error(w, "refused", http.StatusBadRequest)
		return
	}
	answer := target.Query()
	answer.Set("code", code)
	answer.Set("state", query.Get("state"))
	if !g.rules.NoIss {
		answer.Set("iss", g.Service)
	}
	target.RawQuery = answer.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

func (g *Garden) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		return
	}
	form := r.PostForm
	g.lock.Lock()
	defer g.lock.Unlock()
	if form.Get("grant_type") == "refresh_token" {
		g.refreshes++
	}
	refuse := func(status int, code string) {
		// The description quotes what was sent, as a careless service does.
		write(w, status, map[string]any{"error": code, "error_description": "got " + form.Encode()})
	}
	if g.rules.TokenStatus != 0 {
		refuse(g.rules.TokenStatus, g.rules.TokenError)
		return
	}
	id, secret := form.Get("client_id"), form.Get("client_secret")
	if user, password, basic := r.BasicAuth(); basic {
		id, secret = user, password
	}
	wanted, known := g.secretOf(id)
	if !known || secret != wanted {
		refuse(http.StatusUnauthorized, "invalid_client")
		return
	}
	if form.Get("resource") != g.URL {
		refuse(http.StatusBadRequest, "invalid_target")
		return
	}
	var given grant
	switch form.Get("grant_type") {
	case "authorization_code":
		found, ok := g.codes[form.Get("code")]
		delete(g.codes, form.Get("code"))
		sum := sha256.Sum256([]byte(form.Get("code_verifier")))
		if !ok || found.client != id || found.redirect != form.Get("redirect_uri") ||
			found.challenge != base64.RawURLEncoding.EncodeToString(sum[:]) {
			refuse(http.StatusBadRequest, "invalid_grant")
			return
		}
		given = found
	case "refresh_token":
		found, ok := g.refresh[form.Get("refresh_token")]
		if !ok || found.client != id {
			refuse(http.StatusBadRequest, "invalid_grant")
			return
		}
		if !g.rules.KeepRefresh {
			delete(g.refresh, form.Get("refresh_token"))
		}
		given = found
	default:
		refuse(http.StatusBadRequest, "unsupported_grant_type")
		return
	}
	g.count++
	access := fmt.Sprintf("%s%d", Access, g.count)
	g.access[access] = given.scope
	g.issued = append(g.issued, access)
	answer := map[string]any{"access_token": access, "token_type": "Bearer", "scope": given.scope}
	if g.rules.ExpiresIn != 0 {
		answer["expires_in"] = g.rules.ExpiresIn
	}
	if !g.rules.NoRefresh && (!g.rules.KeepRefresh || form.Get("grant_type") != "refresh_token") {
		next := fmt.Sprintf("%s%d", Refresh, g.count)
		g.refresh[next] = given
		g.issued = append(g.issued, next)
		answer["refresh_token"] = next
	}
	write(w, http.StatusOK, answer)
}

// Browse does what the browser of a person does: it opens the address, and follows it to the callback address. It
// returns the status and the page that the person would see. No browser is opened.
func Browse(address string) (int, string, error) {
	response, err := http.Get(address)
	if err != nil {
		return 0, "", fmt.Errorf("browse: %w", err)
	}
	page, err := io.ReadAll(response.Body)
	if err := response.Body.Close(); err != nil {
		return 0, "", err
	}
	return response.StatusCode, string(page), err
}

// Redirected is the callback address that the authorization page sends a browser to, without going there.
func Redirected(address string) (string, error) {
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Get(address)
	if err != nil {
		return "", fmt.Errorf("browse: %w", err)
	}
	if err := response.Body.Close(); err != nil {
		return "", err
	}
	if response.StatusCode != http.StatusFound {
		return "", fmt.Errorf("the authorization page answered %d", response.StatusCode)
	}
	return response.Header.Get("Location"), nil
}
