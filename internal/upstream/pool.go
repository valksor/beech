package upstream

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
)

// Pool keeps one connection for each server, and shares it between calls.
type Pool struct {
	events Events
	// life ends each connect that runs.
	life    context.Context
	end     context.CancelFunc
	running sync.WaitGroup // the connects and the closes

	lock sync.Mutex
	// open are those that take new calls, by server reference. all also has those that still close or wait for it.
	open   map[string]*connection
	all    map[*connection]bool
	closed bool
	failed []error
}

type connection struct {
	// fits is the digest of what the connection was made of.
	fits string
	stop context.CancelFunc
	// ready is closed when session or err is set.
	ready   chan struct{}
	session *Session
	err     error

	users            int
	retired, closing bool
}

func (c *connection) ended() bool {
	select {
	case <-c.ready:
		return c.err != nil || c.session.Ended()
	default:
		return false
	}
}

// NewPool returns a pool without a connection. The caller has to call Close.
func NewPool(events Events) *Pool {
	p := &Pool{events: events, open: map[string]*connection{}, all: map[*connection]bool{}}
	p.life, p.end = context.WithCancel(context.Background())
	return p
}

// Use opens a connection if none fits, until release. The end of ctx stops only the wait, as others can wait too.
// A call that goes on keeps the connection open after release.
func (p *Pool) Use(ctx context.Context, view catalog.View, server catalog.Server, modes Modes) (*Session, func(), error) {
	fits, err := fingerprint(view, server, modes)
	if err != nil {
		return nil, nil, err
	}
	ref := server.Ref()
	p.lock.Lock()
	if p.closed {
		p.lock.Unlock()
		return nil, nil, errors.New("beech is ending")
	}
	found := p.open[ref]
	if found != nil && (found.fits != fits || found.ended()) {
		p.retire(ref)
		found = nil
	}
	if found == nil {
		found = p.start(view, server, modes, fits)
		p.open[ref] = found
	}
	release := p.take(found)
	p.lock.Unlock()
	select {
	case <-found.ready:
	case <-ctx.Done():
		release()
		return nil, nil, ctx.Err()
	}
	if found.err != nil {
		release()
		return nil, nil, found.err
	}
	return found.session, release, nil
}

// take counts one user of a connection, until the func that it returns is called. p.lock is held.
func (p *Pool) take(c *connection) func() {
	c.users++
	return sync.OnceFunc(func() {
		p.lock.Lock()
		defer p.lock.Unlock()
		c.users--
		p.settle(c)
	})
}

// start connects in the background. p.lock is held.
func (p *Pool) start(view catalog.View, server catalog.Server, modes Modes, fits string) *connection {
	ctx, stop := context.WithCancel(p.life)
	c := &connection{fits: fits, stop: stop, ready: make(chan struct{})}
	p.all[c] = true
	p.running.Go(func() {
		defer close(c.ready)
		defer stop()
		c.session, c.err = dial(ctx, view, server, link{
			modes: modes, events: p.events,
			hold: func() func() {
				p.lock.Lock()
				defer p.lock.Unlock()
				return p.take(c)
			},
			current: func() bool {
				p.lock.Lock()
				defer p.lock.Unlock()
				return !c.retired && !p.closed
			},
		})
	})
	return c
}

// Keep retires each connection whose server reference is not listed.
func (p *Pool) Keep(refs []string) {
	p.lock.Lock()
	defer p.lock.Unlock()
	for ref := range p.open {
		if !slices.Contains(refs, ref) {
			p.retire(ref)
		}
	}
}

// retire gives a connection no new call. p.lock is held.
func (p *Pool) retire(ref string) {
	c := p.open[ref]
	delete(p.open, ref)
	c.retired = true
	p.settle(c)
}

// settle closes a connection that is retired and that no call uses, or each one at the end. p.lock is held.
func (p *Pool) settle(c *connection) {
	if c.closing || !p.closed && (!c.retired || c.users > 0) {
		return
	}
	c.closing = true
	c.stop() // a connect that nothing waits for
	p.running.Go(func() {
		<-c.ready
		var err error
		if c.session != nil {
			err = c.session.Close()
		}
		p.lock.Lock()
		defer p.lock.Unlock()
		delete(p.all, c)
		if err != nil {
			p.failed = append(p.failed, err)
		}
	})
}

// Close closes all connections at the same time, and returns when nothing of a server runs any more.
func (p *Pool) Close() error {
	p.end()
	p.lock.Lock()
	p.closed = true
	clear(p.open)
	for c := range p.all {
		p.settle(c)
	}
	p.lock.Unlock()
	p.running.Wait()
	p.lock.Lock()
	defer p.lock.Unlock()
	return errors.Join(p.failed...)
}

// fingerprint takes the stored values sealed, so that no call has to read the keychain to compare them.
func fingerprint(view catalog.View, server catalog.Server, modes Modes) (string, error) {
	home, err := store.Open()
	if err != nil {
		return "", err
	}
	entries, err := secrets.Open(home, "").Entries()
	if err != nil {
		return "", newError(server, CredentialMissing, "has stored values that cannot be read: %v", err)
	}
	// A refresh changes the content of a login and not its date, so the connection stays.
	var loggedIn time.Time
	if i := slices.IndexFunc(entries, func(e secrets.Entry) bool { return e.Binding == LoginBinding(server) }); i >= 0 {
		loggedIn = entries[i].Set
	}
	binding := bindingOf(server)
	entries = slices.DeleteFunc(entries, func(e secrets.Entry) bool {
		binding.Variable = e.Variable
		// The plain options are in the package. A new sensitive one also needs a new connection.
		option := e.Option && !server.Own() && e.Source == server.Source && e.Package == server.Package
		return e.Binding != binding && !option
	})
	data, err := json.Marshal(struct {
		Source, Declaration string
		Package             catalog.Package
		Folders             servers.Folders
		Values              []secrets.Entry
		Login               time.Time
		Env                 map[string]string
		Modes               Modes
	}{server.Source, server.Digest, view.ServerPackage(server), server.Folders, entries, loggedIn, server.Env, modes},
		json.Deterministic(true))
	if err != nil {
		return "", fmt.Errorf("compare the connection of an MCP server: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
