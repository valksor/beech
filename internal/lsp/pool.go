package lsp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
)

// Pool keeps one process for each language server, from its first use to the end.
type Pool struct {
	report func(error)
	// life ends each start that runs.
	life    context.Context
	end     context.CancelFunc
	running sync.WaitGroup // the starts and the ends

	lock   sync.Mutex
	open   map[string]*entry
	closed bool
	failed []error
}

type entry struct {
	// fits is the digest of what the server was started with.
	fits string
	stop context.CancelFunc
	// ready is closed when session or err is set.
	ready   chan struct{}
	session *session
	err     error
}

func (e *entry) over() bool {
	select {
	case <-e.ready:
		return e.err != nil || e.session.over()
	default:
		return false
	}
}

// NewPool returns a pool without a server. report gets what is for a person. It has to be safe
// for calls at the same time, as servers can end together. The caller has to call Close.
func NewPool(report func(error)) *Pool {
	p := &Pool{report: report, open: map[string]*entry{}}
	p.life, p.end = context.WithCancel(context.Background())
	return p
}

// Ask starts the server if it does not run, and asks it.
func (p *Pool) Ask(
	ctx context.Context, view catalog.View, server catalog.LanguageServer, file File, q Query,
) (string, error) {
	fits, err := fingerprint(server)
	if err != nil {
		return "", err
	}
	ref := server.Ref()
	p.lock.Lock()
	if p.closed {
		p.lock.Unlock()
		return "", errors.New("beech is ending")
	}
	found := p.open[ref]
	if found != nil && (found.fits != fits || found.over()) {
		p.retire(ref)
		found = nil
	}
	if found == nil {
		found = p.start(view, server, fits)
		p.open[ref] = found
	}
	p.lock.Unlock()
	// The end of ctx stops only the wait, as others can wait too.
	select {
	case <-found.ready:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if found.err != nil {
		return "", found.err
	}
	return found.session.ask(ctx, file, q)
}

// start starts in the background. p.lock is held.
func (p *Pool) start(view catalog.View, server catalog.LanguageServer, fits string) *entry {
	ctx, stop := context.WithCancel(p.life)
	e := &entry{fits: fits, stop: stop, ready: make(chan struct{})}
	p.running.Go(func() {
		defer close(e.ready)
		defer stop()
		e.session, e.err = start(ctx, view, server, p.report)
	})
	return e
}

// Keep ends each server whose reference is not listed, also during a call: the caller does not get it any more.
func (p *Pool) Keep(refs []string) {
	p.lock.Lock()
	defer p.lock.Unlock()
	for ref := range p.open {
		if !slices.Contains(refs, ref) {
			p.retire(ref)
		}
	}
}

// retire ends a server in the background. p.lock is held.
func (p *Pool) retire(ref string) {
	e := p.open[ref]
	delete(p.open, ref)
	e.stop()
	p.running.Go(func() {
		<-e.ready
		if e.session == nil {
			return
		}
		if said := e.session.said(); e.session.over() && said != "" {
			p.report(fmt.Errorf("the language server %q ended: %s", e.session.name, said))
		}
		if err := e.session.close(); err != nil {
			p.lock.Lock()
			defer p.lock.Unlock()
			p.failed = append(p.failed, err)
		}
	})
}

// Close ends all servers at the same time, and returns when nothing of them runs any more.
func (p *Pool) Close() error {
	p.end()
	p.lock.Lock()
	p.closed = true
	for ref := range p.open {
		p.retire(ref)
	}
	p.lock.Unlock()
	p.running.Wait()
	p.lock.Lock()
	defer p.lock.Unlock()
	return errors.Join(p.failed...)
}

// fingerprint takes the stored options sealed, so that no call has to read the keychain to compare them.
func fingerprint(server catalog.LanguageServer) (string, error) {
	home, err := store.Open()
	if err != nil {
		return "", err
	}
	entries, err := secrets.Open(home, "").Entries()
	if err != nil {
		return "", fmt.Errorf("read the stored options of the language server %q: %w", server.Name, err)
	}
	entries = slices.DeleteFunc(entries, func(e secrets.Entry) bool {
		return !e.Option || e.Source != server.Package.Source || e.Package != server.Package.Name
	})
	data, err := json.Marshal(struct {
		Digest  string
		Package catalog.Package
		Folders servers.Folders
		Values  []secrets.Entry
	}{server.Digest, server.Package, server.Folders, entries}, json.Deterministic(true))
	if err != nil {
		return "", fmt.Errorf("compare the language server %q: %w", server.Name, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
