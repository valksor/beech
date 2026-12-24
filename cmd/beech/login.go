package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/login"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/upstream"
)

// loginLimit is how long a person has to log in.
const loginLimit = 10 * time.Minute

// openAddress starts the program of the system that opens an address, without a shell. A test replaces it.
var openAddress = func(address string) error {
	program := "xdg-open"
	if runtime.GOOS == "darwin" {
		program = "/usr/bin/open"
	}
	command := exec.Command(program, address)
	if err := command.Start(); err != nil {
		return fmt.Errorf("start %s: %w", program, err)
	}
	go func() { _ = command.Wait() }() // reason: the address is printed too, so a failed start loses nothing
	return nil
}

type loginOptions struct {
	noBrowser bool
	clientID  string
	askSecret bool
	scopes    []string
}

// loginServer shows where a login goes, asks, and stores it.
func loginServer(ctx context.Context, name string, options loginOptions) (err error) {
	if err := requireTerminal(); err != nil {
		return err
	}
	if options.askSecret && options.clientID == "" {
		return errors.New("--client-secret is the secret of a client that --client-id names")
	}
	view := catalog.Resolve(callerFrom(nil))
	for _, problem := range view.Problems {
		line(os.Stdout, "problem: %s", problem)
	}
	server, err := view.Server(name, true)
	if err != nil {
		return err
	}
	target, err := upstream.LoginTarget(ctx, view, server)
	if err != nil {
		return err
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	// reason: the view has reported a broken file, and the last valid copy applies here too
	settings, _ := config.Load(view.Home)
	values := secrets.Open(home, settings.SecretStore)
	entries, err := values.Entries()
	if err != nil {
		return err
	}
	// Before the browser, because a login that cannot be stored is lost.
	if err := values.Mismatch(entries); err != nil {
		return err
	}
	binding := upstream.LoginBinding(server)
	attempt, err := startLogin(ctx, server, target, options)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, attempt.Close()) }()

	definition := server.Definition
	line(os.Stdout, "Login to the server %s (%s)", server.Name, serverFrom(server.PackageName(), server.Declared))
	line(os.Stdout, "  server: %s", definition.Origin())
	line(os.Stdout, "  login service: %s", attempt.Service)
	line(os.Stdout, "  scopes: %s", named(attempt.Scopes))
	if i := slices.IndexFunc(entries, func(e secrets.Entry) bool { return e.Binding == binding }); i >= 0 &&
		entries[i].Service != attempt.Service {
		line(os.Stdout, "  note: at the last login, the login service was %s", entries[i].Service)
	}
	if len(target.InAddress) > 0 {
		line(os.Stdout, "  note: the login service gets the address of the server, with the stored values of: %s",
			strings.Join(target.InAddress, ", "))
	}
	if target.Overridden {
		line(os.Stdout, "  note: its headersHelper prints an Authorization header, which wins: the server does not get "+
			"this login")
	}
	if len(definition.Unread) > 0 {
		line(os.Stdout, "  note: Beech does not read these keys: %s", strings.Join(definition.Unread, ", "))
	}
	question := "Type yes to open the login service in the browser: "
	if options.noBrowser {
		question = "Type yes to get the address of the login: "
	}
	if err := confirm(ctx, question); err != nil {
		return err
	}

	line(os.Stdout, "The address of the login:")
	line(os.Stdout, "%s", attempt.Address)
	if !options.noBrowser {
		if err := openAddress(attempt.Address); err != nil {
			line(os.Stdout, "The browser did not open: %v", err)
		}
	}
	result, err := awaitAnswer(ctx, attempt)
	if err != nil {
		return err
	}
	if err := login.Save(ctx, values, binding, attempt.Service, result); err != nil {
		return err
	}
	line(os.Stdout, "Logged in to %s.", server.Name)
	if _, err := report(ctx, os.Stdout, view, server, true); err != nil {
		return fmt.Errorf("the login is stored, but the server cannot be checked: %w", err)
	}
	return nil
}

// startLogin asks for the client secret, and starts the attempt with what the options and the declaration say.
func startLogin(
	ctx context.Context, server catalog.Server, target upstream.Target, options loginOptions,
) (*login.Attempt, error) {
	declared := server.Definition.OAuth
	given := login.Config{
		Server: target.URL, Headers: target.Headers, Events: target.Events, Hidden: target.Hidden, Scopes: options.scopes,
		ClientID: declared.ClientID, ClientSecret: declared.ClientSecret,
		Callback: declared.CallbackURL, Host: server.Definition.CallbackHost(), Port: declared.CallbackPort,
	}
	if len(given.Scopes) == 0 {
		given.Scopes = declared.Scopes
	}
	// A declared secret belongs to the declared client only.
	if options.clientID != "" && options.clientID != declared.ClientID {
		given.ClientSecret = ""
	}
	if options.clientID != "" {
		given.ClientID = options.clientID
	}
	if options.askSecret {
		secret, err := readHidden(ctx, "Client secret (the input is hidden): ")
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

// awaitAnswer waits for the browser on this computer, and for a pasted address in the terminal. The first answer of
// this attempt wins.
func awaitAnswer(ctx context.Context, attempt *login.Attempt) (_ login.Login, err error) {
	limited, cancel := context.WithTimeout(ctx, loginLimit)
	defer cancel()
	// Without an echo, because the address has the code.
	restore, err := hideInput("If the browser cannot reach this computer, paste the address that it ends at " +
		"(the input is hidden): ")
	if err != nil {
		return login.Login{}, err
	}
	defer func() { err = errors.Join(err, restore()) }()

	type typed struct {
		text string
		err  error
	}
	lines := make(chan typed)
	over := make(chan struct{})
	defer close(over)
	// A read cannot be stopped, so it ends with the process.
	go func() {
		for {
			text, err := hiddenLine(os.Stdin)
			select {
			case lines <- typed{text, err}:
			case <-over:
				return
			}
			// Only an error of the terminal wraps another one, and it does not go away.
			if errors.Unwrap(err) != nil {
				return
			}
		}
	}()
	for {
		select {
		case <-attempt.Done():
		case <-limited.Done():
		case got := <-lines:
			switch {
			case errors.Is(got.err, errNotApproved):
				return login.Login{}, errNotApproved
			case got.err != nil:
				say("%v", got.err)
			case attempt.Finish(got.text) != nil:
				say("That is not the answer of this login. Paste the whole address that the browser ends at.")
			}
			continue
		}
		result, err := attempt.Wait(limited)
		switch {
		case ctx.Err() != nil:
			return login.Login{}, errNotApproved
		case errors.Is(err, context.DeadlineExceeded):
			return login.Login{}, fmt.Errorf("no answer in %g minutes: nothing changed", loginLimit.Minutes())
		}
		return result, err
	}
}

// say writes a line while the terminal is raw, where a line break does not go back to the start.
func say(format string, args ...any) {
	// reason: a terminal that is gone cannot get an error either
	_, _ = fmt.Print("\r\n" + escape(fmt.Sprintf(format, args...)) + "\r\n")
}

// logoutServer removes each stored login of a server, also of an origin that it had before.
func logoutServer(ctx context.Context, name string) error {
	if err := requireTerminal(); err != nil {
		return err
	}
	server, err := catalog.Resolve(callerFrom(nil)).Server(name, true)
	if err != nil {
		return err
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	entries, err := secrets.Open(home, "").Entries()
	if err != nil {
		return err
	}
	logins := loginsOf(entries, server)
	if len(logins) == 0 {
		return fmt.Errorf("no login is stored for the server %q", server.Name)
	}
	printValues(os.Stdout, logins)
	line(os.Stdout, "The login service can still have the login. To end it there, use the page of that service.")
	if err := confirm(ctx, "Type yes to remove the stored login: "); err != nil {
		return err
	}
	if err := removeValues(ctx, home, logins); err != nil {
		return err
	}
	line(os.Stdout, "Logged out of %s.", server.Name)
	return nil
}

func loginsOf(entries []secrets.Entry, server catalog.Server) []secrets.Entry {
	var found []secrets.Entry
	for _, e := range entries {
		if e.Login && e.Source == server.Source && e.Package == server.Package && e.Server == server.Declared {
			found = append(found, e)
		}
	}
	return found
}
