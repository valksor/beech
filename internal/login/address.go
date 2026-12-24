package login

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

const (
	answerLimit  = 1 << 20
	maxRedirects = 10
	textShown    = 200
)

// A test replaces these: the transport to reach a name that is not on this computer without a network.
var (
	Transport    = http.DefaultTransport
	requestLimit = 30 * time.Second
)

// onThisComputer reports a name or address that stays on this computer.
func onThisComputer(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

// guard sends the requests of a login and of a refresh, and only to the addresses that they may have.
type guard struct {
	// local means that the server is on this computer. A server on the network must not reach a program here.
	local bool
}

var errRefused = errors.New("an address that is refused")

// check names no more of an address than its origin, because the rest can have a value.
func (g guard) check(address *url.URL) error {
	origin := address.Scheme + "://" + address.Host
	here := onThisComputer(address.Hostname())
	var reason string
	switch {
	case address.User != nil:
		reason = "it has a user name"
	case address.Host == "":
		reason = "it has no host"
	case here && !g.local:
		reason = "it is on this computer, and the server is not"
	case address.Scheme == "https" || address.Scheme == "http" && here:
		return nil
	default:
		reason = "it is not https"
	}
	return fmt.Errorf("%w: %q, because %s", errRefused, origin, reason)
}

func (g guard) RoundTrip(request *http.Request) (*http.Response, error) {
	if err := g.check(request.URL); err != nil {
		if request.Body != nil {
			err = errors.Join(err, request.Body.Close())
		}
		return nil, err
	}
	response, err := Transport.RoundTrip(request)
	if err != nil {
		return nil, err
	}
	response.Body = struct {
		io.Reader
		io.Closer
	}{io.LimitReader(response.Body, answerLimit), response.Body}
	return response, nil
}

// client follows no redirect to another origin, and none that changes the method.
func client(transport http.RoundTripper) *http.Client {
	return &http.Client{Transport: transport, Timeout: requestLimit, CheckRedirect: sameOrigin}
}

func sameOrigin(request *http.Request, via []*http.Request) error {
	first := via[0]
	port := func(u *url.URL) string {
		switch {
		case u.Port() != "":
			return u.Port()
		case u.Scheme == "https":
			return "443"
		}
		return "80"
	}
	if len(via) < maxRedirects && request.URL.User == nil && request.Method == first.Method &&
		request.URL.Scheme == first.URL.Scheme && strings.EqualFold(request.URL.Hostname(), first.URL.Hostname()) &&
		port(request.URL) == port(first.URL) {
		return nil
	}
	return fmt.Errorf("%w: a redirect of %q to another origin or method", errRefused, first.URL.Scheme+"://"+first.URL.Host)
}

// clean is a text of a service as a person can see it: one line without control characters, and without what Beech
// keeps to itself.
func clean(text string, hidden []string) string {
	for _, secret := range hidden {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[redacted]")
		}
	}
	text = strings.Map(func(c rune) rune {
		if !unicode.IsPrint(c) {
			return -1
		}
		return c
	}, text)
	if runes := []rune(text); len(runes) > textShown {
		return string(runes[:textShown]) + "..."
	}
	return text
}
