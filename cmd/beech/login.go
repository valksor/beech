package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/login"
	"github.com/valksor/beech/internal/manage"
	"github.com/valksor/beech/internal/ui"
)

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
	m, err := openManager()
	if err != nil {
		return err
	}
	given := manage.LoginOptions{ClientID: options.clientID, Scopes: options.scopes, NoBrowser: options.noBrowser}
	if options.askSecret {
		given.Secret = func() (string, error) { return readHidden(ctx, "Client secret (the input is hidden): ") }
	}
	change, err := m.Login(ctx, view, name, given)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, change.Close()) }()
	printLines(os.Stdout, change.Lines)
	if err := confirm(ctx, change.Question); err != nil {
		return err
	}

	line(os.Stdout, "The address of the login:")
	line(os.Stdout, "%s", change.Attempt.Address)
	if !options.noBrowser {
		// The address is printed too, so a failed start loses nothing.
		if err := ui.OpenAddress(change.Attempt.Address); err != nil {
			line(os.Stdout, "The browser did not open: %v", err)
		}
	}
	result, err := awaitAnswer(ctx, change.Attempt)
	if err != nil {
		return err
	}
	if err := change.Save(ctx, result); err != nil {
		return err
	}
	line(os.Stdout, "Logged in to %s.", change.Server.Name)
	if _, err := report(ctx, os.Stdout, view, change.Server, true); err != nil {
		return fmt.Errorf("the login is stored, but the server cannot be checked: %w", err)
	}
	return nil
}

// awaitAnswer waits for the browser on this computer, and for a pasted address in the terminal. The first answer of
// this attempt wins.
func awaitAnswer(ctx context.Context, attempt *login.Attempt) (_ login.Login, err error) {
	limited, cancel := context.WithTimeout(ctx, manage.LoginLimit)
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
			return login.Login{}, fmt.Errorf("no answer in %g minutes: nothing changed", manage.LoginLimit.Minutes())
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
	return decide(ctx, func(m manage.Manager) (*manage.Change, error) { return m.Logout(ctx, name) })
}
