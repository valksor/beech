package upstream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/servers"
)

// Kind says what a person or an agent can do about an error.
type Kind string

// The kinds of an error.
const (
	CredentialMissing Kind = "credential missing"
	CredentialRefused Kind = "credential refused or expired"
	LoginNeeded       Kind = "login needed"
	NotReachable      Kind = "not reachable"
	Ended             Kind = "ended"
	Filtered          Kind = "refused by the filter"
	// Failed is each other error, such as one that the server answered.
	Failed Kind = "failed"
)

// Error is why a server did not do what was asked.
type Error struct {
	Kind Kind
	// Stderr is the end of standard error of a server that did not connect. It is for a person only.
	Stderr  string
	message string
	// Server is the reference of the server, and Name its public name, which "beech server login" takes.
	Server, Name string
	// gone means that the server forgot the session and did not get the request.
	gone bool
}

func (e *Error) Error() string { return string(e.Kind) + ": " + e.message }

// Gone reports that the request can be sent again on a new connection, because the server did not get it.
func Gone(err error) bool {
	var failed *Error
	return errors.As(err, &failed) && failed.gone
}

func newError(server catalog.Server, kind Kind, format string, args ...any) *Error {
	return &Error{Kind: kind, Server: server.Ref(), Name: server.Name,
		message: fmt.Sprintf("the MCP server %q %s ", server.Name, server.Of()) + fmt.Sprintf(format, args...)}
}

func (s *Session) fail(kind Kind, format string, args ...any) *Error {
	return newError(s.server, kind, format, args...)
}

// setCommand is the command that stores one value of a server.
func setCommand(server catalog.Server, variable string) string {
	target := server.PackageName() + ":" + server.Declared
	if server.Own() {
		target = server.Name
	}
	return "beech secret set " + catalog.ShellWord(target) + " " + catalog.ShellWord(variable)
}

// Missing are the variables of a server that have no stored value, no value of a rule and no default.
func Missing(server catalog.Server, entries []secrets.Entry) []string {
	if server.Broken != "" {
		return nil
	}
	binding := bindingOf(server)
	return server.Definition.Missing(func(name string) bool {
		binding.Variable = name
		if _, ok := server.Env[name]; ok {
			return true
		}
		return slices.ContainsFunc(entries, func(e secrets.Entry) bool { return e.Binding == binding })
	})
}

// bindingOf is what each stored value of a server is bound to, without the variable.
func bindingOf(server catalog.Server) secrets.Binding {
	return secrets.Binding{
		Source: server.Source, Package: server.Package, Server: server.Declared, Origin: server.Definition.Origin(),
	}
}

// MissingError says how a person gives the values.
func MissingError(server catalog.Server, names []string) *Error {
	var commands []string
	for _, name := range names {
		if secrets.CheckName(name) != nil {
			commands = append(commands, fmt.Sprintf("Beech does not fill %s, and no value can be stored for it", name))
			continue
		}
		commands = append(commands, "a person can set it in a terminal with: "+setCommand(server, name))
	}
	return newError(server, CredentialMissing, "has no value for %s: %s",
		strings.Join(names, ", "), strings.Join(commands, "; "))
}

// lost is the error of a request on an open connection. unreceived means that the server did not get the request.
func (s *Session) lost(
	parent, limited context.Context, limit time.Duration, seen *probe, err error, unreceived bool,
) error {
	failed := s.explain(parent, limited, limit, seen, err)
	if failed == nil {
		return parent.Err()
	}
	// An answer of the server, a time limit and a request that did not leave for its login leave the connection as it
	// was. A refusal of the server ends the session of the SDK.
	status, _, _, _ := seen.read()
	_, _, loginErr := seen.authorization()
	if unsent := loginErr != nil && !refusal(status); failed.Kind != Failed && limited.Err() == nil && !unsent {
		s.broken.Store(true)
	}
	failed.gone = unreceived && errors.Is(err, mcp.ErrSessionMissing)
	return failed
}

// refused is the error for a 401 or a 403.
func (s *Session) refused(status int, helper error, bearer bool, challenges []string) *Error {
	if bearer {
		if failed := s.loginRefused(status, challenges); failed != nil {
			return failed
		}
	}
	sent := bearer || len(s.stored) > 0 || len(s.web.declared) > 0 || s.web.printedAny()
	if status == http.StatusUnauthorized && !sent {
		return s.noCredential()
	}
	var more strings.Builder
	if helper != nil {
		fmt.Fprintf(&more, ". Its headersHelper failed: %s", s.redact(helper.Error()))
	}
	for _, name := range s.storedNames() {
		if date := s.expires[name]; date != "" {
			verb := "expires"
			if (secrets.Entry{Expires: date}).Expired() {
				verb = "expired"
			}
			fmt.Fprintf(&more, ". The value of %s %s on %s", name, verb, date)
		}
	}
	for _, name := range s.storedNames() {
		fmt.Fprintf(&more, ". To set it again: %s", setCommand(s.server, name))
	}
	return s.fail(CredentialRefused, "refused the request (%d %s)%s", status, http.StatusText(status), more.String())
}

// loginRefused is nil for a 403 that does not ask for other scopes.
func (s *Session) loginRefused(status int, challenges []string) *Error {
	if status == http.StatusUnauthorized {
		return s.fail(LoginNeeded, "answered 401 Unauthorized to its login. A person logs in again with: %s",
			loginCommand(s.server))
	}
	return s.scopesNeeded(challenges)
}

// noCredential is the error for a 401 to a request that had none.
func (s *Session) noCredential() *Error {
	way := "it declares an Authorization header, which gets no value"
	if !s.server.Definition.DeclaresAuthorization() {
		way = "a person can log in with: " + loginCommand(s.server)
	}
	return s.fail(LoginNeeded, "answered 401 Unauthorized, and no stored value, login or header goes to it: %s", way)
}

func (s *Session) storedNames() []string {
	var names []string
	for name := range s.stored {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// explain keeps no text of the SDK error, which can have the full URL and what was filled in.
func (s *Session) explain(
	parent, limited context.Context, limit time.Duration, seen *probe, err error,
) *Error {
	if parent.Err() != nil {
		return nil
	}
	result := s.classify(limited, limit, seen, err)
	if s.process != nil && result.Kind != Failed {
		result.message += ". To see its standard error, run in a terminal: beech server check " + s.server.Name
	}
	return result
}

func (s *Session) classify(limited context.Context, limit time.Duration, seen *probe, err error) *Error {
	status, unreached, redirected, helper := seen.read()
	bearer, challenges, loginErr := seen.authorization()
	closed := errors.Is(err, mcp.ErrConnectionClosed) || errors.Is(err, mcp.ErrSessionMissing) || errors.Is(err, io.EOF)
	var wire *jsonrpc.Error
	switch {
	case seen.namedElsewhere():
		return s.fail(NotReachable, "names another origin than %s for its messages, and Beech sends nothing there",
			servers.Origin(s.server.Definition.URL))
	case loginErr != nil:
		return s.loginFailed(loginErr)
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return s.refused(status, helper, bearer, challenges)
	case redirected:
		return s.fail(NotReachable, "redirects out of the origin %s, or changes the request, and Beech does not follow that",
			servers.Origin(s.server.Definition.URL))
	case errors.Is(context.Cause(limited), context.DeadlineExceeded):
		return s.fail(NotReachable, "did not answer in %g seconds", limit.Seconds())
	case unreached:
		return s.fail(NotReachable, "cannot be reached at %s", servers.Origin(s.server.Definition.URL))
	case status >= http.StatusMultipleChoices:
		return s.fail(NotReachable, "answered %d %s", status, http.StatusText(status))
	// A program also ends because Beech closed its input after a wrong answer, so the two cannot be told apart.
	case closed || errors.Is(err, syscall.EPIPE) || s.process != nil && s.process.Exited(0):
		return s.fail(Ended, "ended, or sent something that is not MCP")
	case errors.As(err, &wire):
		return s.fail(Failed, "answered with an error: %s", s.redact(wire.Message))
	}
	return s.fail(NotReachable, "did not answer as an MCP server does")
}
