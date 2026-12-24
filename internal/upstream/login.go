package upstream

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/login"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
)

// authorization is the header of a login.
const authorization = "Authorization"

// bearer is the stored login of one connection.
type bearer struct {
	values  secrets.Store
	home    string
	binding secrets.Binding
	// report gets a new token that could not be stored.
	report func(error)
	// turn lets one refresh of the connection run at a time.
	turn chan struct{}

	lock    sync.Mutex
	current login.Login
	// retried means that a 401 was answered with a refresh, and no request was accepted since.
	retried bool
	// had are each token and secret of the connection, for redaction.
	had []string
}

func newBearer(values secrets.Store, home string, binding secrets.Binding, found login.Login) *bearer {
	return &bearer{
		values: values, home: home, binding: binding, turn: make(chan struct{}, 1), current: found, had: found.Secrets(),
	}
}

func (b *bearer) read() login.Login {
	b.lock.Lock()
	defer b.lock.Unlock()
	return b.current
}

func (b *bearer) secrets() []string {
	b.lock.Lock()
	defer b.lock.Unlock()
	return slices.Clone(b.had)
}

func (b *bearer) wait(ctx context.Context) (func(), error) {
	select {
	case b.turn <- struct{}{}:
		return func() { <-b.turn }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// token gives the token for the next request, and renews it first if it ends soon.
func (b *bearer) token(ctx context.Context) (string, error) {
	if found := b.read(); !found.Due() {
		return found.Access, nil
	}
	done, err := b.wait(ctx)
	if err != nil {
		return "", err
	}
	defer done()
	if found := b.read(); !found.Due() {
		return found.Access, nil
	}
	if err := b.renew(ctx); err != nil {
		return "", err
	}
	return b.read().Access, nil
}

// refused renews the token that the server answered 401 to. again means that the request can be sent once more.
func (b *bearer) refused(ctx context.Context, sent string) (again bool, err error) {
	done, err := b.wait(ctx)
	if err != nil {
		return false, err
	}
	defer done()
	b.lock.Lock()
	newer, retried := b.current.Access != sent, b.retried
	b.retried = true
	b.lock.Unlock()
	switch {
	case newer:
		return true, nil
	case retried:
		return false, nil
	}
	if err := b.renew(ctx); err != nil {
		return false, err
	}
	return true, nil
}

func (b *bearer) accepted() {
	b.lock.Lock()
	defer b.lock.Unlock()
	b.retried = false
}

func (b *bearer) renew(ctx context.Context) error {
	found := b.read()
	next, err := login.Refresh(ctx, b.values, b.home, b.binding, found)
	if next.Access == "" {
		return err
	}
	b.lock.Lock()
	b.current = next
	b.had = append(b.had, next.Secrets()...)
	b.lock.Unlock()
	// The call still runs, because the old token can be dead now.
	if err != nil {
		b.report(err)
	}
	return nil
}

// loginCommand is the command that logs a person in to a server, with the scopes to ask for.
func loginCommand(server catalog.Server, scopes ...string) string {
	command := "beech server login " + catalog.ShellWord(server.Name)
	for _, scope := range scopes {
		command += " --scope " + catalog.ShellWord(scope)
	}
	return command
}

// loginFailed is why the login of a server could not be used.
func (s *Session) loginFailed(err error) *Error {
	switch {
	case errors.Is(err, login.ErrNeeded):
		return s.fail(LoginNeeded, "cannot use its login: %s. A person logs in again with: %s",
			strings.ReplaceAll(s.redact(err.Error()), "\n", ": "), loginCommand(s.server))
	case errors.Is(err, login.ErrUnreachable):
		return s.fail(NotReachable, "cannot renew its login: %s. Try again later", err)
	}
	return s.fail(CredentialMissing, "has a stored login that cannot be used: %s", s.redact(err.Error()))
}

// scopesNeeded is the error for a token with too few scopes, or nil for another refusal.
func (s *Session) scopesNeeded(challenges []string) *Error {
	parsed, err := oauthex.ParseWWWAuthenticate(challenges)
	if err != nil {
		return nil
	}
	i := slices.IndexFunc(parsed, func(c oauthex.Challenge) bool {
		return c.Scheme == "bearer" && c.Params["error"] == "insufficient_scope"
	})
	if i < 0 {
		return nil
	}
	scopes := append(strings.Fields(parsed[i].Params["scope"]), s.web.login.read().Scopes...)
	// A scope is printable ASCII without quotes, and each other text of the server stays out of the command.
	scopes = slices.DeleteFunc(scopes, func(scope string) bool {
		return strings.ContainsFunc(scope, func(c rune) bool { return c <= ' ' || c > '~' || c == '"' || c == '\\' })
	})
	slices.Sort(scopes)
	return s.fail(CredentialRefused, "refused the request (403 Forbidden): the login has too few scopes. A person logs "+
		"in again with: %s", loginCommand(s.server, slices.Compact(scopes)...))
}

// LoginBinding is what the login to a server is bound to.
func LoginBinding(server catalog.Server) secrets.Binding {
	binding := bindingOf(server)
	binding.Login = true
	return binding
}

// LoginConfig is what a login to the server needs, as its declaration says.
func LoginConfig(server catalog.Server, target Target) login.Config {
	declared := server.Definition.OAuth
	return login.Config{
		Server: target.URL, Headers: target.Headers, Events: target.Events, Hidden: target.Hidden,
		Scopes:   declared.Scopes,
		ClientID: declared.ClientID, ClientSecret: declared.ClientSecret,
		Callback: declared.CallbackURL, Host: server.Definition.CallbackHost(), Port: declared.CallbackPort,
	}
}

// LoginNotes are what a person has to know before the login. entries are the stored values.
func LoginNotes(server catalog.Server, target Target, service string, entries []secrets.Entry) []string {
	notes := []string{}
	binding := LoginBinding(server)
	if i := slices.IndexFunc(entries, func(e secrets.Entry) bool { return e.Binding == binding }); i >= 0 &&
		entries[i].Service != service {
		notes = append(notes, "at the last login, the login service was "+entries[i].Service)
	}
	if len(target.InAddress) > 0 {
		notes = append(notes, "the login service gets the address of the server, with the stored values of: "+
			strings.Join(target.InAddress, ", "))
	}
	if target.Overridden {
		notes = append(notes, "its headersHelper prints an Authorization header, which wins: the server does not get "+
			"this login")
	}
	if unread := server.Definition.Unread; len(unread) > 0 {
		notes = append(notes, "Beech does not read these keys: "+strings.Join(unread, ", "))
	}
	return notes
}

// useLogin reads the stored login, which only this connection gets.
func (s *Session) useLogin(ctx context.Context, filled servers.Definition) error {
	if s.server.Definition.DeclaresAuthorization() {
		return nil
	}
	binding := LoginBinding(s.server)
	found, ok, err := login.Read(ctx, s.values, binding, servers.Origin(filled.URL))
	if err != nil {
		return s.fail(CredentialMissing, "has a stored login that cannot be read: %v", err)
	}
	if ok {
		s.web.login = newBearer(s.values, s.home, binding, found)
		s.web.login.report = s.problem
	}
	return nil
}

// problem tells a person about something that did not stop a call.
func (s *Session) problem(err error) {
	err = errors.New("the MCP server " + s.server.Name + ": " + err.Error())
	if s.link.events.Problem != nil {
		s.link.events.Problem(err)
		return
	}
	s.lock.Lock()
	defer s.lock.Unlock()
	s.Warnings = append(s.Warnings, err.Error())
}

// Target is what a login needs of a server.
type Target struct {
	// URL is filled in, and Headers go only to it. They have no Authorization.
	URL     string
	Headers http.Header
	// Events means the older SSE transport, which a client opens with a GET.
	Events bool
	// Overridden means that the headersHelper prints Authorization, which wins over a login.
	Overridden bool
	// Hidden are the values that no shown text may have.
	Hidden []string
	// InAddress are the variables whose stored values are in the part of URL that the login service gets
	// too, which is all but the query.
	InAddress []string
}

// LoginTarget checks that a person can log in to the server, and runs its headersHelper.
func LoginTarget(ctx context.Context, view catalog.View, server catalog.Server) (Target, error) {
	s := &Session{server: server, life: context.Background()}
	definition := server.Definition
	switch {
	case server.Broken == "" && definition.Transport == servers.Stdio:
		return Target{}, s.fail(Failed, "is a program on this computer, and only an HTTP server has a login")
	case server.Broken == "" && definition.DeclaresAuthorization():
		return Target{}, s.fail(Failed, "declares an Authorization header, which wins over a login")
	}
	home, err := store.Open()
	if err != nil {
		return Target{}, err
	}
	filled, err := s.prepare(ctx, view, home)
	if err != nil {
		return Target{}, err
	}
	target := Target{
		URL: filled.URL, Headers: http.Header{}, InAddress: s.storedNames(), Events: definition.Transport == servers.SSE,
	}
	address, _, _ := strings.Cut(definition.URL, "?")
	target.InAddress = slices.DeleteFunc(target.InAddress, func(name string) bool {
		return !strings.Contains(address, "${"+name+"}") && !strings.Contains(address, "${"+name+":-")
	})
	for name, value := range filled.Headers {
		target.Headers.Set(name, value)
	}
	if filled.HeadersHelper != "" {
		printed, err := s.helperHeaders(ctx, view, filled)
		if err != nil {
			return Target{}, s.fail(Failed, "got no headers from its headersHelper: %s", s.redact(err.Error()))
		}
		for name, values := range printed {
			target.Headers[name] = values
			target.Hidden = append(target.Hidden, values...)
		}
	}
	target.Overridden = target.Headers.Get(authorization) != ""
	target.Headers.Del(authorization)
	target.Hidden = append(target.Hidden, s.secretTexts()...)
	return target, nil
}
