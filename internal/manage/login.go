package manage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/login"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/upstream"
)

// LoginLimit is how long a person has to log in.
const LoginLimit = 10 * time.Minute

// LoginOptions are what a person gives in place of what the declaration says.
type LoginOptions struct {
	ClientID string
	// Secret asks for the secret of the client of ClientID, and is nil without one.
	Secret func() (string, error)
	Scopes []string
	// NoBrowser means that the person opens the address.
	NoBrowser bool
}

// Login is the change of a login. Its attempt runs, and Change.Close ends it.
type Login struct {
	*Change
	Server  catalog.Server
	Attempt *login.Attempt
	// Save stores what the attempt gave.
	Save func(context.Context, login.Login) error
}

// Login starts a login to a server of the view, and shows where it goes.
func (m Manager) Login(ctx context.Context, view catalog.View, name string, options LoginOptions) (*Login, error) {
	server, err := view.Server(name, true)
	if err != nil {
		return nil, err
	}
	target, err := upstream.LoginTarget(ctx, view, server)
	if err != nil {
		return nil, err
	}
	// reason: the view has reported a broken file, and the last valid copy applies here too
	settings, _ := config.Load(view.Home)
	values := secrets.Open(m.Home, settings.SecretStore)
	entries, err := values.Entries()
	if err != nil {
		return nil, err
	}
	// Before the browser, because a login that cannot be stored is lost.
	if err := values.Mismatch(entries); err != nil {
		return nil, err
	}
	binding := upstream.LoginBinding(server)
	attempt, err := startLogin(ctx, server, target, options)
	if err != nil {
		return nil, err
	}
	save := func(ctx context.Context, result login.Login) error {
		return login.Save(ctx, values, binding, attempt.Service, result)
	}

	change, err := holding(ctx, attempt.Close, func(context.Context) (*Change, error) {
		entries, err := values.Entries()
		if err != nil {
			return nil, err
		}
		var lines Lines
		line(&lines, "Login to the server %s (%s)", server.Name, ServerFrom(server.PackageName(), server.Declared))
		line(&lines, "  server: %s", server.Definition.Origin())
		line(&lines, "  login service: %s", attempt.Service)
		line(&lines, "  scopes: %s", Named(attempt.Scopes))
		for _, note := range upstream.LoginNotes(server, target, attempt.Service, entries) {
			line(&lines, "  note: %s", note)
		}
		question := "Type yes to open the login service in the browser: "
		if options.NoBrowser {
			question = "Type yes to get the address of the login: "
		}
		return &Change{
			Preview: Preview{Lines: lines, Question: question},
			basis:   []string{attempt.Address},
			apply: func(context.Context, Answer) (Report, error) {
				return Report{Address: attempt.Address, Wait: func(ctx context.Context) (err error) {
					defer func() { err = errors.Join(err, attempt.Close()) }()
					limited, cancel := context.WithTimeout(ctx, LoginLimit)
					defer cancel()
					result, err := attempt.Wait(limited)
					if err != nil {
						return err
					}
					// The login service gave the login already, so it is stored also when ctx ends now.
					return save(context.WithoutCancel(ctx), result)
				}}, nil
			},
		}, nil
	})
	if err != nil {
		return nil, err
	}
	return &Login{Change: change, Server: server, Attempt: attempt, Save: save}, nil
}

// startLogin asks for the client secret, and starts the attempt with what the options and the declaration say.
func startLogin(
	ctx context.Context, server catalog.Server, target upstream.Target, options LoginOptions,
) (*login.Attempt, error) {
	declared, given := server.Definition.OAuth, upstream.LoginConfig(server, target)
	if len(options.Scopes) > 0 {
		given.Scopes = options.Scopes
	}
	// A declared secret belongs to the declared client only.
	if options.ClientID != "" && options.ClientID != declared.ClientID {
		given.ClientSecret = ""
	}
	if options.ClientID != "" {
		given.ClientID = options.ClientID
	}
	if options.Secret != nil {
		secret, err := options.Secret()
		if err != nil {
			return nil, err
		}
		if secret == "" {
			return nil, errors.New("the client secret is empty: nothing changed")
		}
		given.ClientSecret = secret
	}
	attempt, err := login.Start(ctx, given)
	var noClient *login.NoClientError
	if !errors.As(err, &noClient) {
		if err != nil {
			return nil, fmt.Errorf("no login to the server %q: %w", server.Name, err)
		}
		return attempt, nil
	}
	port := ""
	if noClient.AnyPort {
		port = ", with any port (a service that wants one port needs \"oauth.callbackPort\" in the declaration)"
	}
	return nil, fmt.Errorf("no login to the server %q: %w. If it registers no clients itself, register one there with "+
		"the callback address %s%s, and give its ID: beech server login %s --client-id <id> [--client-secret]",
		server.Name, noClient, noClient.Callback, port, catalog.ShellWord(server.Name))
}

// LoginsOf are the stored logins of a server, also of an origin that it had before.
func LoginsOf(entries []secrets.Entry, server catalog.Server) []secrets.Entry {
	return slices.DeleteFunc(slices.Clone(entries), func(e secrets.Entry) bool {
		return !e.Login || e.Source != server.Source || e.Package != server.Package || e.Server != server.Declared
	})
}

// Logout removes each stored login of a server.
func (m Manager) Logout(ctx context.Context, name string) (*Change, error) {
	return repeatable(ctx, func(context.Context) (*Change, error) {
		server, err := catalog.Resolve(m.Caller).Server(name, true)
		if err != nil {
			return nil, err
		}
		entries, err := secrets.Open(m.Home, "").Entries()
		if err != nil {
			return nil, err
		}
		logins := LoginsOf(entries, server)
		if len(logins) == 0 {
			return nil, fmt.Errorf("no login is stored for the server %q", server.Name)
		}
		return m.removingValues(logins, "Type yes to remove the stored login: ",
			Lines{"The login service can still have the login. To end it there, use the page of that service."},
			fmt.Sprintf("Logged out of %s.", server.Name)), nil
	})
}
