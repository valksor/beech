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
	helper                error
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

func (p *probe) read() (status int, unreached, redirected bool, helper error) {
	p.lock.Lock()
	defer p.lock.Unlock()
	return p.status, p.unreached, p.redirected, p.helper
}

func refusal(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden
}

// RoundTrip adds the headers. After a 401 or 403 the helper runs once more, and the request is tried once more.
func (w *web) RoundTrip(request *http.Request) (*http.Response, error) {
	seen := probeOf(request.Context())
	// Only a POST is a call. It is counted before it leaves, so that one without an answer counts too.
	post := request.Method == http.MethodPost
	if post {
		seen.set(func() { seen.pending++ })
	}
	response, err := w.send(request)
	// The end of a session is not tried again.
	if err == nil && refusal(response.StatusCode) && post && w.mayRefresh() {
		if helper := w.refresh(request.Context()); helper != nil {
			seen.set(func() { seen.helper = helper })
		} else {
			again := request.Clone(request.Context())
			if again.Body, err = request.GetBody(); err != nil {
				return nil, errors.Join(err, response.Body.Close())
			}
			if err := response.Body.Close(); err != nil {
				return nil, errors.Join(err, again.Body.Close())
			}
			response, err = w.send(again)
		}
	}
	if err != nil {
		seen.set(func() { seen.unreached = true })
		return nil, err
	}
	seen.set(func() {
		seen.status = response.StatusCode
		if post && response.StatusCode == http.StatusNotFound {
			seen.pending--
		}
	})
	if !refusal(response.StatusCode) {
		w.lock.Lock()
		w.stale = false
		w.lock.Unlock()
	}
	return response, nil
}

func (w *web) send(request *http.Request) (*http.Response, error) {
	if err := w.life.Err(); err != nil {
		return nil, err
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
	response, err := w.base.RoundTrip(out)
	if err != nil {
		release()
		return nil, err
	}
	if strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		response.Body = &tap{ReadCloser: response.Body, events: true, report: w.progress}
	}
	response.Body = &released{response.Body, release}
	return response, nil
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
