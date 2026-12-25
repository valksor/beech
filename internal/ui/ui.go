// Package ui serves the page of Beech on this computer, to the browser that it opens and to nothing else.
package ui

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/store"
)

const (
	idleLimit = 30 * time.Minute
	// closeGrace is how long a running request gets after the server ends.
	closeGrace = 2 * time.Second
)

// now and tick are replaced by a test.
var (
	now  = time.Now
	tick = time.Second
)

//go:embed assets
var assets embed.FS

var index = template.Must(template.ParseFS(assets, "assets/index.html"))

// Config is what the server needs from the program that starts it. What the page reads is made there, because the
// commands of a terminal make the same.
type Config struct {
	// Caller is that of a command in a terminal.
	Caller    catalog.Caller
	State     func(context.Context) (any, error)
	Directory func(ctx context.Context, directory string, role *string) (any, error)
}

// Server is the page of Beech on one loopback port.
type Server struct {
	config Config
	home   store.Store
	host   string // "127.0.0.1:<port>"
	// cookieName, cookie and token are those that a used link gives.
	cookieName, cookie, token string

	routes *http.ServeMux
	// base ends with the server.
	base  context.Context
	http  *http.Server
	quit  chan struct{}
	quits sync.Once
	done  chan struct{}
	// requests are those that run, which the end waits for.
	requests sync.WaitGroup

	lock   sync.Mutex
	link   *link
	active int
	last   time.Time
	ended  bool
	// previews are the oldest first, and logins those of each server.
	previews []*pending
	logins   map[string]*runningLogin
}

// Start listens on a random port of 127.0.0.1. The server ends with ctx, after 30 minutes without a request, or when
// the page closes it.
func Start(ctx context.Context, config Config) (*Server, error) {
	home, err := store.Open()
	if err != nil {
		return nil, err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		// Without the address, which no answer of a host has.
		var failed *net.OpError
		if errors.As(err, &failed) {
			err = failed.Err
		}
		return nil, fmt.Errorf("listen on this computer: %w", err)
	}
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		return nil, errors.Join(errors.New("listen on this computer: not a TCP port"), listener.Close())
	}
	s := &Server{
		config: config, home: home, host: fmt.Sprintf("127.0.0.1:%d", address.Port),
		cookieName: fmt.Sprintf("beech-%d", address.Port), cookie: secret(), token: secret(),
		quit: make(chan struct{}), done: make(chan struct{}), last: now(), logins: map[string]*runningLogin{},
	}
	s.routes = s.newRoutes()
	base, cancel := context.WithCancel(ctx)
	s.base = base
	s.http = &http.Server{
		Handler:     s,
		BaseContext: func(net.Listener) context.Context { return base },
		// A preview can fetch a repository, so the time of an answer is longer than that of a request.
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: workLimit + time.Minute,
		IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 16 << 10,
		// A message of the server could quote a request, and the link is in one.
		ErrorLog: log.New(io.Discard, "", 0),
	}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = s.http.Serve(listener) // reason: it always ends with an error, also when the server ends it
		s.stop()
	}()
	go s.watch(base, cancel, served)
	return s, nil
}

// Done is closed when the server has ended and nothing of it runs any more.
func (s *Server) Done() <-chan struct{} { return s.done }

// Close ends the server and waits for it.
func (s *Server) Close() {
	s.stop()
	<-s.done
}

func (s *Server) stop() { s.quits.Do(func() { close(s.quit) }) }

// watch ends the server, at once or when it was not used for long.
func (s *Server) watch(base context.Context, cancel context.CancelFunc, served <-chan struct{}) {
	defer close(s.done)
	defer cancel()
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for running := true; running; {
		select {
		case <-base.Done():
			running = false
		case <-s.quit:
			running = false
		case <-ticker.C:
			running = !s.expire()
		}
	}
	s.lock.Lock()
	s.ended = true
	s.dropLink()
	s.lock.Unlock()

	grace, stop := context.WithTimeout(context.WithoutCancel(base), closeGrace)
	defer stop()
	if err := s.http.Shutdown(grace); err != nil {
		cancel()
		_ = s.http.Close() // reason: the server ends, and no one can act on a failed close
	}
	cancel()
	<-served
	s.requests.Wait()
	// No request runs, so no preview comes after this.
	s.lock.Lock()
	previews := s.previews
	s.previews = nil
	s.lock.Unlock()
	forget(previews)
}

// expire removes an old link, and reports whether the server is idle for too long.
func (s *Server) expire() bool {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.link != nil && !now().Before(s.link.expires) {
		s.dropLink()
	}
	return s.active == 0 && now().Sub(s.last) >= idleLimit
}

// used keeps the server for another idle time. The returned function ends the use.
func (s *Server) used() func() {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.active++
	return func() {
		s.lock.Lock()
		defer s.lock.Unlock()
		s.active--
		s.last = now()
	}
}

// enter counts a request, and refuses it when the server ends.
func (s *Server) enter() bool {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.ended {
		return false
	}
	s.requests.Add(1)
	return true
}
