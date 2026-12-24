package servers

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"slices"
	"strings"
)

const maxPort = 65535

// OAuth is what a declaration says about a login, in the keys of Claude Code and of Codex.
type OAuth struct {
	ClientID, ClientSecret string
	// CallbackPort is 0 for a free port, and CallbackURL is empty without a declared one that Beech can listen on.
	CallbackPort int
	CallbackURL  string
	Scopes       []string
}

// Shown is a declaration as a person sees it: without the client secret of a login, which is in the package and
// so no secret, but has no reason to be on a screen.
func Shown(declaration jsontext.Value) jsontext.Value {
	var keys, oauth map[string]jsontext.Value
	// What is no object has no such key.
	if json.Unmarshal(declaration, &keys) != nil || json.Unmarshal(keys["oauth"], &oauth) != nil {
		return declaration
	}
	found := false
	for _, name := range []string{"client_secret", "clientSecret"} {
		if _, ok := oauth[name]; ok {
			oauth[name], found = jsontext.Value(`"[redacted]"`), true
		}
	}
	if !found {
		return declaration
	}
	inner, err := json.Marshal(oauth, json.Deterministic(true))
	if err == nil {
		keys["oauth"] = inner
		var whole []byte
		if whole, err = json.Marshal(keys, json.Deterministic(true)); err == nil {
			return whole
		}
	}
	// reason: values that were just decoded can be encoded, and the secret must not show if they cannot
	return jsontext.Value(`"[redacted]"`)
}

// readOAuth takes the keys of a login. unread are the parts of them that Beech does not use.
func (d *Definition) readOAuth(take func(key string, target any)) (unread []string, problems []error) {
	var keys map[string]jsontext.Value
	var scopes []string
	var resource *string
	take("oauth", &keys)
	take("scopes", &scopes)
	take("oauth_resource", &resource)
	// The login asks for the resource of the server itself, so only another one is left unread.
	if resource != nil && *resource != d.URL && !strings.EqualFold(strings.TrimSuffix(*resource, "/"), d.Origin()) {
		unread = append(unread, "oauth_resource")
	}
	// read decodes the first of the spellings that is there, and returns it.
	read := func(target any, names ...string) (found string) {
		for _, name := range names {
			raw, ok := keys[name]
			if !ok {
				continue
			}
			delete(keys, name)
			switch {
			case found != "":
				problems = append(problems, fmt.Errorf(`"oauth" sets both %q and %q`, found, name))
			case raw.Kind() == 'n':
				problems = append(problems, fmt.Errorf(`"oauth.%s" is null`, name))
			default:
				if err := json.Unmarshal(raw, target); err != nil {
					problems = append(problems, fmt.Errorf(`"oauth.%s": %w`, name, err))
				}
			}
			found = name
		}
		return found
	}
	var port *int
	var callback, joined string
	read(&d.OAuth.ClientID, "clientId", "client_id")
	read(&d.OAuth.ClientSecret, "client_secret")
	portKey := read(&port, "callbackPort", "callback_port")
	callbackKey := read(&callback, "callbackUrl", "callback_url")
	read(&joined, "scopes")
	switch {
	case port == nil:
	case *port < 1 || *port > maxPort:
		problems = append(problems, fmt.Errorf(`"oauth.%s" is not a port`, portKey))
	default:
		d.OAuth.CallbackPort = *port
	}
	switch {
	case callbackKey == "":
	case loopbackCallback(callback):
		d.OAuth.CallbackURL = callback
	default:
		unread = append(unread, "oauth."+callbackKey)
	}
	if d.OAuth.Scopes = strings.Fields(joined); len(d.OAuth.Scopes) == 0 {
		d.OAuth.Scopes = scopes
	}
	for _, name := range slices.Sorted(maps.Keys(keys)) {
		unread = append(unread, "oauth."+name)
	}
	if slices.Contains(d.OAuth.Scopes, "") {
		problems = append(problems, errors.New(`"scopes" has an empty scope`))
	}
	return unread, problems
}

// loopbackCallback reports an address that the listener of a login can have.
func loopbackCallback(address string) bool {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "http" || parsed.User != nil || parsed.Fragment != "" {
		return false
	}
	ip := net.ParseIP(parsed.Hostname())
	return parsed.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
}

// DeclaresAuthorization reports a declaration that sets the header of a login itself.
func (d Definition) DeclaresAuthorization() bool {
	names := slices.AppendSeq(slices.Collect(maps.Keys(d.Headers)), maps.Keys(d.HeaderVariables))
	return d.BearerVariable != "" ||
		slices.ContainsFunc(names, func(name string) bool { return strings.EqualFold(name, "Authorization") })
}

// CallbackHost is the name of this computer in the callback address. A login service compares it exactly for a client
// that a person registered, so it is the one that the client of the layout uses.
func (d Definition) CallbackHost() string {
	// The layout of Claude Code is the empty one, and a server that a person added is read as in it.
	if d.OAuth.ClientID != "" && (d.layout == "" || d.layout == layoutOwn) {
		return "localhost"
	}
	return "127.0.0.1"
}
