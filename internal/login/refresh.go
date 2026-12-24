package login

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
)

// endsSoon is how long before its end a token is renewed.
const endsSoon = time.Minute

// Login is what Beech keeps of one login. Its tokens and its client secret are in no text of Beech.
type Login struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token,omitempty"`
	// Expires is zero when the login service named no end.
	Expires  time.Time `json:"expires,omitzero"`
	TokenURL string    `json:"token_url"`
	ClientID string    `json:"client_id"`
	// ClientSecret is empty for a client without one, and InHeader says how the client authenticates.
	ClientSecret string   `json:"client_secret,omitempty"`
	InHeader     bool     `json:"in_header,omitzero"`
	Resource     string   `json:"resource"`
	Scopes       []string `json:"scopes,omitempty"`
	// Server is the origin of the filled-in URL of the server, which a value in it can change.
	Server string `json:"server"`
}

// Secrets are the parts of the login that no text may have.
func (l Login) Secrets() []string { return []string{l.Access, l.Refresh, l.ClientSecret} }

// Expired reports that the token has ended.
func (l Login) Expired() bool { return !l.Expires.IsZero() && !time.Now().Before(l.Expires) }

// Due reports that the token has to be renewed before the next request.
func (l Login) Due() bool {
	// Without a refresh token, the token is used until it ends.
	if l.Refresh == "" {
		return l.Expired()
	}
	return !l.Expires.IsZero() && time.Until(l.Expires) < endsSoon
}

// The ways a refresh can end without a new token. ErrNotStored comes with one.
var (
	ErrNeeded      = errors.New("a new login is needed")
	ErrUnreachable = errors.New("the login service is not reachable, and the login stays")
	ErrNotStored   = errors.New("the new token is not stored, so a new login can be needed later")
)

// Read gives the login of one server, whose URL is filled in with that origin.
func Read(ctx context.Context, values secrets.Store, binding secrets.Binding, origin string) (Login, bool, error) {
	_, found, ok, err := read(ctx, values, binding)
	// A login of another origin is none, as a stored value of another one is.
	if err != nil || !ok || found.Server != origin {
		return Login{}, false, err
	}
	return found, true, nil
}

func read(ctx context.Context, values secrets.Store, binding secrets.Binding) (secrets.Entry, Login, bool, error) {
	entry, value, ok, err := values.Login(ctx, binding)
	if err != nil || !ok {
		return secrets.Entry{}, Login{}, false, err
	}
	var found Login
	// reason: the message of the decoder can quote the value
	if json.Unmarshal([]byte(value), &found) != nil {
		return secrets.Entry{}, Login{}, false, fmt.Errorf("the stored login of the server %q is not readable: "+
			"remove it with \"beech server logout\", and log in again", binding.Server)
	}
	return entry, found, true, nil
}

// Save stores a login. service is the origin of the login service.
func Save(ctx context.Context, values secrets.Store, binding secrets.Binding, service string, l Login) error {
	data, err := json.Marshal(l)
	if err != nil {
		return fmt.Errorf("encode the login: %w", err)
	}
	return values.SetLogin(ctx, binding, service, string(data))
}

// Refresh gives a login with another token than the stale one. One refresh of a login runs at a time, in this
// process and in others, and a refresh that another one made is used.
func Refresh(
	ctx context.Context, values secrets.Store, home string, binding secrets.Binding, stale Login,
) (_ Login, err error) {
	name, err := json.Marshal(binding, json.Deterministic(true))
	if err != nil {
		return Login{}, fmt.Errorf("name the lock of the login: %w", err)
	}
	sum := sha256.Sum256(name)
	// Not the lock of the store, because the network can be slow.
	unlock, err := store.Flock(ctx, filepath.Join(home, "login-"+hex.EncodeToString(sum[:16])+".lock"))
	if err != nil {
		return Login{}, err
	}
	defer func() {
		if closing := unlock(); closing != nil {
			err = errors.Join(err, fmt.Errorf("unlock the login: %w", closing))
		}
	}()

	// The service can have rotated the refresh token, so its answer is read and stored also when the caller is gone.
	kept := context.WithoutCancel(ctx)
	entry, stored, ok, err := read(kept, values, binding)
	switch {
	case err != nil:
		return Login{}, err
	case !ok || stored.Server != stale.Server:
		return Login{}, fmt.Errorf("%w: the login was removed", ErrNeeded)
	case stored.Access != stale.Access && !stored.Expired():
		return stored, nil
	case stored.Refresh == "":
		return Login{}, ended(kept, values, entry, fmt.Errorf("%w: it has no refresh token", ErrNeeded))
	}
	next, err := renew(kept, stored)
	if errors.Is(err, ErrNeeded) {
		err = ended(kept, values, entry, err)
	}
	if err != nil {
		return Login{}, err
	}
	// Its own limit, so that a slow service leaves time to store its answer.
	saving, cancel := context.WithTimeout(kept, requestLimit)
	defer cancel()
	data, err := json.Marshal(next)
	if err == nil {
		err = values.Renew(saving, entry, string(data))
	}
	if err != nil {
		return next, fmt.Errorf("%w: %w", ErrNotStored, err)
	}
	return next, nil
}

// ended records that only a person can bring the login back, so that "status" can say so. why is the error.
func ended(ctx context.Context, values secrets.Store, entry secrets.Entry, why error) error {
	if err := values.End(ctx, entry); err != nil {
		return errors.Join(why, fmt.Errorf("record the end of the login: %w", err))
	}
	return why
}

// errorCode is the form of a code of a login service that is shown.
var errorCode = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// renew asks the stored token service for a new token. No error has its answer.
func renew(ctx context.Context, l Login) (Login, error) {
	address, err := url.Parse(l.TokenURL)
	server, serverErr := url.Parse(l.Server)
	if err != nil || serverErr != nil {
		return Login{}, fmt.Errorf("%w: its stored address cannot be read", ErrNeeded)
	}
	ways := guard{local: onThisComputer(server.Hostname())}
	if err := ways.check(address); err != nil {
		return Login{}, fmt.Errorf("%w: %w", ErrNeeded, err)
	}
	config := &oauth2.Config{ClientID: l.ClientID, ClientSecret: l.ClientSecret, Endpoint: oauth2.Endpoint{
		TokenURL: l.TokenURL, AuthStyle: oauth2.AuthStyleInParams,
	}}
	if l.InHeader {
		config.Endpoint.AuthStyle = oauth2.AuthStyleInHeader
	}
	// Exchange sends an empty "code", which a service has to treat as left out.
	token, err := config.Exchange(context.WithValue(ctx, oauth2.HTTPClient, client(ways)), "",
		oauth2.SetAuthURLParam("grant_type", "refresh_token"), oauth2.SetAuthURLParam("refresh_token", l.Refresh),
		oauth2.SetAuthURLParam("resource", l.Resource))
	if err != nil {
		var refused *oauth2.RetrieveError
		if !errors.As(err, &refused) || refused.Response.StatusCode >= http.StatusInternalServerError ||
			refused.Response.StatusCode == http.StatusTooManyRequests {
			return Login{}, ErrUnreachable
		}
		return Login{}, fmt.Errorf("%w: the login service refused the refresh (%s)", ErrNeeded, refusal(refused))
	}
	if !sendable(token.AccessToken) {
		return Login{}, fmt.Errorf("%w: the login service gave a token that cannot be sent", ErrNeeded)
	}
	l.Access, l.Expires = token.AccessToken, token.Expiry.UTC()
	if token.RefreshToken != "" {
		l.Refresh = token.RefreshToken
	}
	if granted := grantedScopes(token); granted != nil {
		l.Scopes = granted
	}
	return l, nil
}

// refusal is the status of a refused token request, with its code. The rest of the answer can quote a secret.
func refusal(refused *oauth2.RetrieveError) string {
	text := fmt.Sprintf("status %d", refused.Response.StatusCode)
	if errorCode.MatchString(refused.ErrorCode) {
		text += ", " + refused.ErrorCode
	}
	return text
}

func grantedScopes(token *oauth2.Token) []string {
	text, _ := token.Extra("scope").(string)
	if fields := strings.Fields(text); len(fields) > 0 {
		return fields
	}
	return nil
}

// sendable reports a token that a header can have.
func sendable(token string) bool {
	return token != "" && !strings.ContainsFunc(token, func(c rune) bool { return c <= ' ' || c > '~' })
}
