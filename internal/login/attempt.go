// Package login logs a person in to an HTTP server with OAuth, and renews that login. It has no terminal.
package login

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"

	"github.com/valksor/beech/internal/servers"
)

const (
	callbackPath = "/callback"
	localhost    = "localhost"
	// initialize is the first request of an MCP client, which a server with logins refuses without one.
	initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18",` +
		`"capabilities":{},"clientInfo":{"name":"beech","version":"0"}}}`
)

// Config is what an attempt needs to know.
type Config struct {
	// Server is the filled-in URL of the server, and Headers go only to it. They have no Authorization.
	Server  string
	Headers http.Header
	// Events means the older SSE transport, which is asked with a GET.
	Events bool
	// Scopes are asked instead of those that the server names, if there are any.
	Scopes []string
	// ClientID is empty when the login service has to register a client.
	ClientID, ClientSecret string
	// Callback is a declared callback address, or empty. Host and Port make one without it, and Port can be 0.
	Callback, Host string
	Port           int
	// Hidden are the values that no shown text may have.
	Hidden []string
}

// NoClientError means that the login service registered no client, so that a person has to give one.
type NoClientError struct {
	Reason string
	// Callback is the address to register. AnyPort means that its port is another one at each attempt.
	Callback string
	AnyPort  bool
}

func (e *NoClientError) Error() string {
	return "the login service did not register a client" + e.Reason
}

var (
	// ErrForeign is an answer that is not of this attempt, which goes on.
	ErrForeign = errors.New("that is not the answer of this login")
	errEnded   = errors.New("this login has ended")
	errNoLogin = errors.New("the server needs no login, and names no login service")
	// errChecked stops the token request that only had to show that the issuer of an error answer is right.
	errChecked = errors.New("the answer is an error")
)

// Attempt is one login. Start makes it, and Close has to end it.
type Attempt struct {
	// Address is what a person opens. Service is its origin, and Scopes are what it asks for.
	Address, Service string
	Scopes           []string

	config Config
	ways   guard
	// cancel ends the requests of the attempt, and done is closed when its result is set.
	cancel context.CancelFunc
	done   chan struct{}
	result Login
	err    error

	callback  *url.URL
	listeners []net.Listener
	server    *http.Server
	serving   sync.WaitGroup
	// asked is closed when Address can be opened.
	asked   chan struct{}
	answers chan url.Values

	// lock is for claimed: only one answer is taken.
	lock    sync.Mutex
	claimed bool
	state   string

	// These are of the goroutine that runs the flow.
	probed, open, named           bool
	registering, inHeader, issued bool
	exchanged                     bool
	resource                      string
	blocked, answered, redirected error
	clientConfig                  *oauth2.Config
	token                         *oauth2.Token
}

// Start finds the login service, gets a client and listens for the answer. It returns when Address can be opened.
func Start(ctx context.Context, config Config) (*Attempt, error) {
	server, err := url.Parse(config.Server)
	if err != nil {
		return nil, errors.New("the URL of the server cannot be read")
	}
	a := &Attempt{
		config: config, ways: guard{local: onThisComputer(server.Hostname())},
		done: make(chan struct{}), asked: make(chan struct{}), answers: make(chan url.Values, 1),
	}
	if err := a.listen(); err != nil {
		return nil, err
	}
	ctx, a.cancel = context.WithCancel(ctx)
	go func() {
		defer close(a.done)
		a.result, a.err = a.run(ctx)
	}()
	select {
	case <-a.asked:
		return a, nil
	case <-a.done:
		return nil, errors.Join(a.err, a.Close())
	}
}

// listen binds the callback address on this computer only.
func (a *Attempt) listen() error {
	host, port := a.config.Host, a.config.Port
	declared := a.config.Callback
	if declared != "" {
		parsed, err := url.Parse(declared)
		if err != nil {
			return errors.New("the declared callback address cannot be read")
		}
		a.callback, host = parsed, parsed.Hostname()
		if parsed.Port() != "" {
			if port, err = strconv.Atoi(parsed.Port()); err != nil {
				return errors.New("the declared callback address has no valid port")
			}
		}
	}
	// A browser takes each of the two addresses of "localhost".
	addresses := []string{host}
	if host == localhost {
		addresses = []string{"127.0.0.1", "::1"}
	}
	var failed error
	for _, address := range addresses {
		listener, err := net.Listen("tcp", net.JoinHostPort(address, strconv.Itoa(port)))
		if errors.Is(err, syscall.EADDRINUSE) {
			return errors.Join(fmt.Errorf("the callback port %d is in use", port), a.unlisten())
		}
		if err != nil {
			failed = err // the computer can lack one of the two
			continue
		}
		a.listeners = append(a.listeners, listener)
		if bound, ok := listener.Addr().(*net.TCPAddr); ok {
			port = bound.Port
		}
	}
	if len(a.listeners) == 0 {
		return fmt.Errorf("listen for the answer of the login: %w", failed)
	}
	with := net.JoinHostPort(host, strconv.Itoa(port))
	switch {
	case a.callback == nil:
		a.callback = &url.URL{Scheme: "http", Host: with, Path: callbackPath}
	case a.callback.Port() == "":
		a.callback.Host = with
	}
	return nil
}

func (a *Attempt) unlisten() error {
	var failed []error
	for _, listener := range a.listeners {
		if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			failed = append(failed, fmt.Errorf("close the callback address: %w", err))
		}
	}
	return errors.Join(failed...)
}

// run is the flow of the SDK, with one request without a login in front of it.
func (a *Attempt) run(ctx context.Context) (Login, error) {
	sender := client(a)
	// It is not followed, and does not end the flow: a server can redirect each path that it does not have, and the
	// metadata can be at the next address.
	sender.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		err := sameOrigin(request, via)
		if err != nil {
			a.redirected = err
		}
		return err
	}
	config := &auth.AuthorizationCodeHandlerConfig{
		RedirectURL: a.callback.String(), AuthorizationCodeFetcher: a.fetch, Client: sender,
		RequestRefreshToken: true,
		// An issuer that is named and right is no reason to refuse.
		AcceptUnadvertisedIss: true,
		ScopeFilter: func(found []string) []string {
			if len(a.config.Scopes) > 0 {
				return a.config.Scopes
			}
			return found
		},
		NewTokenSource: func(_ context.Context, config *oauth2.Config, token *oauth2.Token) (oauth2.TokenSource, error) {
			a.clientConfig, a.token = config, token
			return oauth2.StaticTokenSource(token), nil
		},
	}
	if a.config.ClientID != "" {
		config.PreregisteredClient = &oauthex.ClientCredentials{ClientID: a.config.ClientID}
		if a.config.ClientSecret != "" {
			config.PreregisteredClient.ClientSecretAuth = &oauthex.ClientSecretAuth{ClientSecret: a.config.ClientSecret}
		}
	} else {
		config.DynamicClientRegistrationConfig = &auth.DynamicClientRegistrationConfig{
			Metadata: &oauthex.ClientRegistrationMetadata{
				RedirectURIs: []string{a.callback.String()}, ClientName: "Beech", TokenEndpointAuthMethod: "none",
				GrantTypes: []string{"authorization_code", "refresh_token"}, ResponseTypes: []string{"code"},
			},
		}
	}
	handler, err := auth.NewAuthorizationCodeHandler(config)
	if err != nil {
		return Login{}, fmt.Errorf("the login cannot be prepared: %s", clean(err.Error(), a.hidden()))
	}
	request, response, err := a.probe(ctx)
	if err != nil {
		return Login{}, a.explain(ctx, err)
	}
	// The login service gets this address as the resource. That has no query, which can hold a value for the server.
	resource := request.Clone(ctx)
	resource.URL.RawQuery, resource.URL.ForceQuery = "", false
	if err := handler.Authorize(ctx, resource, response); err != nil {
		return Login{}, a.explain(ctx, err)
	}
	if a.token == nil {
		return Login{}, fmt.Errorf("the server answered %d, and no login was made", response.StatusCode)
	}
	return a.login()
}

func (a *Attempt) login() (Login, error) {
	if !sendable(a.token.AccessToken) {
		return Login{}, errors.New("the login service gave a token that cannot be sent")
	}
	scopes := a.Scopes
	if granted := grantedScopes(a.token); granted != nil {
		scopes = granted
	}
	return Login{
		Access: a.token.AccessToken, Refresh: a.token.RefreshToken, Expires: a.token.Expiry.UTC(),
		TokenURL: a.clientConfig.Endpoint.TokenURL, ClientID: a.clientConfig.ClientID,
		ClientSecret: a.clientConfig.ClientSecret, InHeader: a.inHeader, Resource: a.resource, Scopes: scopes,
		Server: servers.Origin(a.config.Server),
	}, nil
}

// probe asks the server without a login. Its answer says where the login is.
func (a *Attempt) probe(ctx context.Context) (*http.Request, *http.Response, error) {
	method, body := http.MethodPost, io.Reader(strings.NewReader(initialize))
	if a.config.Events {
		method, body = http.MethodGet, nil
	}
	request, err := http.NewRequestWithContext(ctx, method, a.config.Server, body)
	if err != nil {
		return nil, nil, errors.New("the URL of the server cannot be used")
	}
	for name, values := range a.config.Headers {
		request.Header[name] = slices.Clone(values)
	}
	if a.config.Events {
		request.Header.Set("Accept", "text/event-stream")
	} else {
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
	}
	response, err := client(a.ways).Do(request)
	if err != nil {
		if errors.Is(err, errRefused) {
			return nil, nil, fmt.Errorf("the server cannot be asked: %w", errors.Unwrap(err))
		}
		return nil, nil, errors.New("the server cannot be reached")
	}
	// An answer can be a stream without an end, and only its status and headers count.
	if err := response.Body.Close(); err != nil {
		return nil, nil, fmt.Errorf("end the first request: %w", err)
	}
	response.Body = http.NoBody
	switch {
	case response.StatusCode >= 200 && response.StatusCode < 300:
		a.open = true
	case response.StatusCode != http.StatusUnauthorized:
		return nil, nil, fmt.Errorf("the server answered %d %s", response.StatusCode, http.StatusText(response.StatusCode))
	}
	a.probed = true
	return request, response, nil
}

// refuse keeps why the flow cannot go on, because the SDK goes on to other addresses after many errors.
func (a *Attempt) refuse(err error) error {
	if a.blocked == nil {
		a.blocked = err
	}
	return a.blocked
}

// RoundTrip sends the requests of the SDK, and notes what they were.
func (a *Attempt) RoundTrip(request *http.Request) (*http.Response, error) {
	if a.blocked != nil {
		return nil, closing(request, a.blocked)
	}
	if request.Method == http.MethodPost {
		switch {
		case request.Header.Get("Content-Type") == "application/x-www-form-urlencoded":
			a.exchanged = true
			if a.answered != nil {
				a.issued = true
				return nil, closing(request, errChecked)
			}
			a.inHeader = request.Header.Get("Authorization") != ""
		case a.open && !a.named:
			return nil, closing(request, a.refuse(errNoLogin))
		default:
			a.registering = true
		}
	}
	response, err := a.ways.RoundTrip(request)
	if errors.Is(err, errRefused) {
		return nil, a.refuse(err)
	}
	if err != nil || request.Method != http.MethodGet || response.StatusCode != http.StatusOK {
		return response, err
	}
	return a.inspect(response)
}

func closing(request *http.Request, err error) error {
	if request.Body == nil {
		return err
	}
	return errors.Join(err, request.Body.Close())
}

// inspect checks each address that metadata names, so that none is left out without a word, or only fails after the
// person logged in.
func (a *Attempt) inspect(response *http.Response) (*http.Response, error) {
	data, err := io.ReadAll(response.Body)
	if err := errors.Join(err, response.Body.Close()); err != nil {
		return nil, fmt.Errorf("read the metadata of the login: %w", err)
	}
	response.Body = io.NopCloser(bytes.NewReader(data))
	var metadata struct {
		Services      []string `json:"authorization_servers"`
		Authorization string   `json:"authorization_endpoint"`
		Token         string   `json:"token_endpoint"`
		Registration  string   `json:"registration_endpoint"`
	}
	// reason: the SDK reports an answer that it cannot read
	if json.Unmarshal(data, &metadata) != nil {
		return response, nil
	}
	a.named = a.named || len(metadata.Services) > 0 || metadata.Authorization != ""
	for _, named := range append(metadata.Services, metadata.Authorization, metadata.Token, metadata.Registration) {
		if named == "" {
			continue
		}
		address, err := url.Parse(named)
		if err != nil {
			return nil, errors.Join(a.refuse(errors.New("the metadata of the login names an address that cannot be read")),
				response.Body.Close())
		}
		if err := a.ways.check(address); err != nil {
			return nil, errors.Join(a.refuse(err), response.Body.Close())
		}
	}
	return response, nil
}

// fetch gives Start the address to open, and waits for the answer.
func (a *Attempt) fetch(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
	if a.open && !a.named {
		return nil, a.refuse(errNoLogin)
	}
	address, err := url.Parse(args.URL)
	if err != nil {
		return nil, a.refuse(errors.New("the login service has an address that cannot be read"))
	}
	if err := a.ways.check(address); err != nil {
		return nil, a.refuse(err)
	}
	query := address.Query()
	a.state, a.resource = query.Get("state"), query.Get("resource")
	a.Address, a.Service = args.URL, address.Scheme+"://"+address.Host
	a.Scopes = slices.Sorted(slices.Values(strings.Fields(query.Get("scope"))))
	a.serve()
	close(a.asked)

	var answer url.Values
	select {
	case answer = <-a.answers:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	result := &auth.AuthorizationResult{Code: answer.Get("code"), State: answer.Get("state"), Iss: answer.Get("iss")}
	switch {
	case answer.Has("error"):
		text := "the login service did not log in: " + clean(answer.Get("error"), a.hidden())
		if description := answer.Get("error_description"); description != "" {
			text += " (" + clean(description, a.hidden()) + ")"
		}
		if result.Iss == "" {
			return nil, a.refuse(errors.New(text))
		}
		// The SDK checks the issuer, and then tries to get a token, which RoundTrip stops.
		a.answered, result.Code = errors.New(text), ""
	case result.Code == "":
		return nil, a.refuse(errors.New("the answer of the login service has no code"))
	}
	return result, nil
}

// hidden are what no shown text may have.
func (a *Attempt) hidden() []string {
	return append([]string{a.config.ClientSecret}, a.config.Hidden...)
}

// explain keeps the texts of the SDK out of an error after the answer, because they can quote what was sent.
func (a *Attempt) explain(ctx context.Context, err error) error {
	var registration *oauthex.ClientRegistrationError
	var token *oauth2.RetrieveError
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case a.blocked != nil:
		return a.blocked
	case a.issued:
		return a.answered
	case a.exchanged && a.answered == nil && errors.As(err, &token):
		return fmt.Errorf("the login service refused the code (%s)", refusal(token))
	case a.exchanged && a.answered == nil:
		return errors.New("the login service gave no token")
	case a.redirected != nil && !a.named:
		return fmt.Errorf("no login service was found: %w", a.redirected)
	case a.state != "":
		return errors.New("the answer names another login service (iss), or none where it has to: no login was made")
	case errors.As(err, &registration):
		return a.noClient(fmt.Sprintf(" (%s)", clean(registration.ErrorCode+" "+registration.ErrorDescription, a.hidden())))
	// The answer of a registration can have a secret, so no other text of it is shown.
	case a.registering, strings.Contains(err.Error(), "client registration methods"):
		return a.noClient("")
	case !a.probed:
		return err
	}
	return fmt.Errorf("the login cannot be prepared: %s", clean(err.Error(), a.hidden()))
}

func (a *Attempt) noClient(reason string) error {
	callback := *a.callback
	anyPort := a.config.Port == 0 && !declaredPort(a.config.Callback)
	if anyPort {
		callback.Host = a.callback.Hostname()
	}
	return &NoClientError{Reason: reason, Callback: callback.String(), AnyPort: anyPort}
}

func declaredPort(callback string) bool {
	parsed, err := url.Parse(callback)
	return err == nil && parsed.Port() != ""
}

const (
	pageRight   = "Beech has the answer. Close this page, and look at the terminal.\n"
	pageForeign = "This is not the answer that Beech waits for.\n"
)

// serve answers the callback address. The page has nothing of the request in it.
func (a *Attempt) serve() {
	a.server = &http.Server{Handler: a, ReadHeaderTimeout: 10 * time.Second}
	a.server.SetKeepAlivesEnabled(false)
	for _, listener := range a.listeners {
		a.serving.Go(func() {
			// reason: it ends when the listener is closed, and a person can still paste the address
			_ = a.server.Serve(listener)
		})
	}
}

func (a *Attempt) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || r.URL.Path != path(a.callback) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	query := r.URL.Query()
	if err := a.claim(query); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		// reason: a browser that is gone cannot get the page
		_, _ = io.WriteString(w, pageForeign)
		return
	}
	// reason: a browser that is gone cannot get the page, and the answer counts all the same
	_, _ = io.WriteString(w, pageRight)
	_ = http.NewResponseController(w).Flush()
	a.deliver(query)
}

func path(address *url.URL) string {
	if address.Path == "" {
		return "/"
	}
	return address.Path
}

// claim takes an answer of this attempt, once.
func (a *Attempt) claim(query url.Values) error {
	a.lock.Lock()
	defer a.lock.Unlock()
	select {
	case <-a.done:
		return errEnded
	default:
	}
	switch {
	case a.claimed:
		return errEnded
	case a.state == "" || query.Get("state") != a.state:
		return ErrForeign
	}
	a.claimed = true
	return nil
}

func (a *Attempt) deliver(query url.Values) {
	// reason: a listener that cannot be closed is closed with the server
	_ = a.unlisten()
	a.answers <- query
}

// Finish takes the address that the browser ended at, which a person pasted.
func (a *Attempt) Finish(pasted string) error {
	address, err := url.Parse(strings.TrimSpace(pasted))
	if err != nil || address.Scheme != a.callback.Scheme || !strings.EqualFold(address.Host, a.callback.Host) ||
		path(address) != path(a.callback) {
		return ErrForeign
	}
	query := address.Query()
	if err := a.claim(query); err != nil {
		return err
	}
	a.deliver(query)
	return nil
}

// Done is closed when the attempt has its result.
func (a *Attempt) Done() <-chan struct{} { return a.done }

// Wait gives the result of the attempt. The end of ctx ends the attempt.
func (a *Attempt) Wait(ctx context.Context) (Login, error) {
	select {
	case <-a.done:
		return a.result, a.err
	case <-ctx.Done():
		a.cancel()
		<-a.done
		return Login{}, ctx.Err()
	}
}

// Close ends the attempt, and nothing of it listens any more.
func (a *Attempt) Close() error {
	a.cancel()
	<-a.done
	failed := a.unlisten()
	if a.server != nil {
		if err := a.server.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			failed = errors.Join(failed, fmt.Errorf("close the callback address: %w", err))
		}
	}
	a.serving.Wait()
	return failed
}
