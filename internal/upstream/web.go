package upstream

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const maxRedirects = 10

var errRedirect = errors.New("a redirect that is not followed")

// web follows no redirect to another origin, so that no other origin gets the headers.
type web struct {
	base     *http.Transport
	declared http.Header
	// helper gives the headers of the headersHelper, or is nil.
	helper func(context.Context) (http.Header, error)
	// login is the stored login of the server, or nil.
	login *bearer
	// only is set for the older SSE transport, whose server names the address for messages. Each request has to be
	// at its origin. ended runs when the stream of the server ends.
	only  *url.URL
	ended func()
	// progress gets the progress messages of the answers.
	progress func(*mcp.ProgressNotificationParams)
	// life ends each request that runs, and refuses each new one.
	life context.Context
	end  context.CancelFunc

	running sync.WaitGroup // the runs of the helper
	lock    sync.Mutex
	printed http.Header
	// stale means that the helper ran again, and the server has refused each request since.
	stale   bool
	secrets []string
}

func newWeb(headers map[string]string) *web {
	w := &web{base: http.DefaultTransport.(*http.Transport).Clone(), declared: http.Header{}}
	for name, value := range headers {
		w.declared.Set(name, value)
	}
	w.life, w.end = context.WithCancel(context.Background())
	return w
}

// close ends what still runs.
func (w *web) close() {
	w.lock.Lock()
	w.end()
	w.lock.Unlock()
	w.running.Wait()
	w.base.CloseIdleConnections()
}

// probe is what the requests of one operation met.
type probe struct {
	lock                  sync.Mutex
	status                int
	unreached, redirected bool
	// elsewhere means that the server named another origin for its messages.
	elsewhere bool
	helper    error
	// bearer means that the last request had the token of a login, login is why it could not be used, and
	// challenges are those of a 403.
	bearer     bool
	login      error
	challenges []string
	// pending counts the requests that the server can have got: each one that it did not answer with 404.
	pending int
}

// unreceived reports that the server got no request, or refused each one because it has no such session.
func (p *probe) unreceived() bool {
	p.lock.Lock()
	defer p.lock.Unlock()
	return p.pending == 0
}

type probeKey struct{}

func probeOf(ctx context.Context) *probe {
	if found, ok := ctx.Value(probeKey{}).(*probe); ok {
		return found
	}
	return &probe{}
}

func (p *probe) set(edit func()) {
	p.lock.Lock()
	defer p.lock.Unlock()
	edit()
}

func (p *probe) namedElsewhere() bool {
	p.lock.Lock()
	defer p.lock.Unlock()
	return p.elsewhere
}

// authorization are what the requests met of a login.
func (p *probe) authorization() (bearer bool, challenges []string, login error) {
	p.lock.Lock()
	defer p.lock.Unlock()
	return p.bearer, p.challenges, p.login
}

func (p *probe) read() (status int, unreached, redirected bool, helper error) {
	p.lock.Lock()
	defer p.lock.Unlock()
	return p.status, p.unreached, p.redirected, p.helper
}

// failed notes a request without an answer.
func (p *probe) failed(err error, post bool) {
	var unsent *loginError
	p.set(func() {
		if !errors.As(err, &unsent) {
			p.unreached = true
			return
		}
		// The request did not leave.
		p.login = unsent.err
		if post {
			p.pending--
		}
	})
}

func (p *probe) answered(response *http.Response, bearer, post bool) {
	p.set(func() {
		p.status, p.bearer = response.StatusCode, bearer
		if response.StatusCode == http.StatusForbidden {
			p.challenges = response.Header.Values("Www-Authenticate")
		}
		if post && response.StatusCode == http.StatusNotFound {
			p.pending--
		}
	})
}

func refusal(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden
}

// refuseElsewhere ends a request before it gets a header or a token.
func refuseElsewhere(seen *probe, request *http.Request) error {
	seen.set(func() { seen.elsewhere = true })
	if request.Body != nil {
		return errors.Join(errElsewhere, request.Body.Close())
	}
	return errElsewhere
}

// RoundTrip adds the headers. After a 401 or 403 the helper runs once more, and after a 401 the token of a login is
// renewed. Then the request is tried once more.
func (w *web) RoundTrip(request *http.Request) (*http.Response, error) {
	seen := probeOf(request.Context())
	if w.only != nil && (!sameOrigin(w.only, request.URL) || request.URL.User != nil) {
		return nil, refuseElsewhere(seen, request)
	}
	// Only a POST is a call. It is counted before it leaves, so that one without an answer counts too. The GET of
	// SSE opens the session, so it gets a new token as a call does.
	post := request.Method == http.MethodPost
	opening := w.only != nil && request.Method == http.MethodGet
	if post {
		seen.set(func() { seen.pending++ })
	}
	response, sent, err := w.send(request)
	// The end of a session is not tried again.
	if err == nil && (post || opening) && refusal(response.StatusCode) &&
		w.renewed(request.Context(), seen, response.StatusCode, sent) {
		response, sent, err = w.resend(request, response)
	}
	if err != nil {
		seen.failed(err, post)
		return nil, err
	}
	seen.answered(response, sent != "", post)
	if !refusal(response.StatusCode) {
		w.lock.Lock()
		w.stale = false
		w.lock.Unlock()
		if sent != "" {
			w.login.accepted()
		}
	}
	return response, nil
}

// resend sends a refused request once more, in the place of its answer.
func (w *web) resend(request *http.Request, refused *http.Response) (*http.Response, string, error) {
	again := request.Clone(request.Context())
	if request.GetBody == nil { // the GET of SSE has no body
		if err := refused.Body.Close(); err != nil {
			return nil, "", err
		}
		return w.send(again)
	}
	body, err := request.GetBody()
	if err != nil {
		return nil, "", errors.Join(err, refused.Body.Close())
	}
	again.Body = body
	if err := refused.Body.Close(); err != nil {
		return nil, "", errors.Join(err, body.Close())
	}
	return w.send(again)
}

// renewed gets new credentials for a request that was refused, and reports that it can be sent once more.
func (w *web) renewed(ctx context.Context, seen *probe, status int, sent string) bool {
	again := false
	if status == http.StatusUnauthorized && sent != "" {
		renewing, done := w.alive(ctx)
		retry, err := w.login.refused(renewing, sent)
		done()
		if err != nil {
			seen.set(func() { seen.login = err })
			return false
		}
		again = retry
	}
	if w.mayRefresh() {
		if err := w.refresh(ctx); err != nil {
			seen.set(func() { seen.helper = err })
			return false
		}
		again = true
	}
	return again
}

// alive ends ctx also when the connection is closed.
func (w *web) alive(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(w.life, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

// loginError is a request that did not leave, because the login could not be used.
type loginError struct{ err error }

func (e *loginError) Error() string { return "the login cannot be used" }

// send returns also the token of the login that the request had, or nothing.
func (w *web) send(request *http.Request) (*http.Response, string, error) {
	if err := w.life.Err(); err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithCancel(request.Context())
	stop := context.AfterFunc(w.life, cancel)
	release := func() {
		stop()
		cancel()
	}
	out := request.Clone(ctx)
	maps.Copy(out.Header, w.declared)
	w.lock.Lock()
	// The headers of the helper win.
	maps.Copy(out.Header, w.printed)
	w.lock.Unlock()
	sent := ""
	if w.login != nil && out.Header.Get(authorization) == "" {
		var err error
		// Only a POST is worth a refresh. The end of a session takes the token that is there.
		if out.Method == http.MethodPost || w.only != nil {
			sent, err = w.login.token(ctx)
		} else {
			sent = w.login.read().Access
		}
		if err != nil {
			release()
			return nil, "", &loginError{err}
		}
		out.Header.Set(authorization, "Bearer "+sent)
	}
	response, err := w.base.RoundTrip(out)
	if err != nil {
		release()
		return nil, "", err
	}
	if strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		response.Body = &tap{ReadCloser: response.Body, events: true, report: w.progress}
	}
	if w.ended != nil && request.Method == http.MethodGet && response.StatusCode == http.StatusOK {
		response.Body = &endOfStream{response.Body, w.ended}
	}
	response.Body = &released{response.Body, release}
	return response, sent, nil
}

// released gives back what a request holds, when its answer is read.
type released struct {
	io.ReadCloser
	release func()
}

func (r *released) Close() error {
	defer r.release()
	return r.ReadCloser.Close()
}

var errElsewhere = errors.New("an address of another origin")

// endOfStream reports when the stream of an SSE server ends, so that the next call gets a new connection.
type endOfStream struct {
	io.ReadCloser
	ended func()
}

func (e *endOfStream) Read(p []byte) (int, error) {
	n, err := e.ReadCloser.Read(p)
	if err != nil {
		e.ended()
	}
	return n, err
}

// redirect refuses a redirect to another origin, and one that changes the method, which loses the message.
func (w *web) redirect(request *http.Request, via []*http.Request) error {
	first := via[0]
	if len(via) < maxRedirects && sameOrigin(first.URL, request.URL) && request.Method == first.Method &&
		request.URL.User == nil {
		return nil
	}
	seen := probeOf(request.Context())
	seen.set(func() { seen.redirected = true })
	return errRedirect
}

func sameOrigin(a, b *url.URL) bool {
	port := func(u *url.URL) string {
		switch {
		case u.Port() != "":
			return u.Port()
		case strings.EqualFold(u.Scheme, "https"):
			return "443"
		}
		return "80"
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b)
}

func (w *web) mayRefresh() bool {
	w.lock.Lock()
	defer w.lock.Unlock()
	return w.helper != nil && !w.stale
}

// refresh runs the helper and keeps its headers. The first run is before the first request.
func (w *web) refresh(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	w.lock.Lock()
	if err := w.life.Err(); err != nil {
		w.lock.Unlock()
		return err
	}
	w.stale = w.printed != nil
	w.running.Add(1)
	w.lock.Unlock()
	defer w.running.Done()
	stop := context.AfterFunc(w.life, cancel)
	defer stop()

	headers, err := w.helper(ctx)
	if err != nil {
		return err
	}
	w.lock.Lock()
	defer w.lock.Unlock()
	w.printed = headers
	for _, values := range headers {
		for _, value := range values {
			w.secrets = append(w.secrets, value)
			// The token alone, as in "Bearer <token>".
			if _, token, found := strings.Cut(value, " "); found {
				w.secrets = append(w.secrets, token)
			}
		}
	}
	return nil
}

func (w *web) printedAny() bool {
	w.lock.Lock()
	defer w.lock.Unlock()
	return len(w.printed) > 0
}

// printedTexts are the values that each run of the helper printed.
func (w *web) printedTexts() []string {
	w.lock.Lock()
	defer w.lock.Unlock()
	return slices.Clone(w.secrets)
}

// parseHeaders reads the output of a headersHelper. The error quotes none of it.
func parseHeaders(output string) (http.Header, error) {
	var values map[string]string
	if err := json.Unmarshal([]byte(output), &values); err != nil || values == nil {
		return nil, errors.New("it did not print one JSON object of texts")
	}
	headers := http.Header{}
	for name, value := range values {
		headers.Set(name, value)
	}
	return headers, nil
}
