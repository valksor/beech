package ui

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/manage"
	"github.com/valksor/beech/internal/upstream"
)

// previewLimit is how many previews wait in memory. The oldest goes first.
const previewLimit = 16

// pending is a preview that the page got. It lives only in memory.
type pending struct {
	id     string
	change *manage.Change
	// login is the server of a login, which a person makes after the apply.
	login string
}

// loginState is a login that waits for the person, or that ended.
type loginState struct {
	// State is "waiting", "done" or "failed".
	State string `json:"state"`
	Error string `json:"error,omitzero"`
}

type runningLogin struct {
	loginState
	cancel context.CancelFunc
}

func (s *Server) manager() manage.Manager {
	return manage.Manager{Home: s.home, Caller: s.config.Caller}
}

// preview shows a change, and keeps it for the apply.
func (s *Server) preview(ctx context.Context, r *http.Request) (any, error) {
	run, ok := looks[r.PathValue("action")]
	if !ok {
		return nil, errors.New("there is no such change")
	}
	change, login, err := run(ctx, s, r)
	if err != nil {
		if change != nil {
			err = errors.Join(err, change.Close())
		}
		return nil, err
	}
	found := struct {
		ID      string         `json:"id"`
		Preview manage.Preview `json:"preview"`
	}{Preview: change.Preview}
	if change.Nothing {
		return found, change.Close()
	}
	found.ID = change.ID()
	s.keep(&pending{id: found.ID, change: change, login: login})
	return found, nil
}

// keep holds a preview, and lets go of the one with the same ID and of the oldest ones.
func (s *Server) keep(next *pending) {
	s.lock.Lock()
	var gone []*pending
	s.previews = slices.DeleteFunc(s.previews, func(p *pending) bool {
		if p.id == next.id {
			gone = append(gone, p)
			return true
		}
		return false
	})
	s.previews = append(s.previews, next)
	for len(s.previews) > previewLimit {
		gone, s.previews = append(gone, s.previews[0]), s.previews[1:]
	}
	s.lock.Unlock()
	forget(gone)
}

// forget removes what each preview holds, such as fetched files.
func forget(previews []*pending) {
	for _, p := range previews {
		_ = p.change.Close() // reason: no one waits for this preview, and the next cleanup removes what stays
	}
}

// takePreview gives a preview once.
func (s *Server) takePreview(id string) *pending {
	s.lock.Lock()
	defer s.lock.Unlock()
	at := slices.IndexFunc(s.previews, func(p *pending) bool { return p.id == id })
	if at < 0 {
		return nil
	}
	found := s.previews[at]
	s.previews = slices.Delete(s.previews, at, at+1)
	return found
}

// apply makes the change of a preview after the yes of the person, if a person would still see the same.
func (s *Server) apply(ctx context.Context, r *http.Request) (any, error) {
	var in struct {
		ID    string `json:"id"`
		Value string `json:"value"`
		Yes   bool   `json:"yes"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	found := s.takePreview(in.ID)
	if found == nil {
		return nil, errors.New("this preview is gone: look at the change again")
	}
	// A browser that goes away must not stop a change in the middle.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), workLimit)
	defer cancel()
	done, err := found.change.Confirm(ctx, in.ID, manage.Answer{Value: in.Value, Yes: in.Yes})
	if done.Wait == nil {
		if closed := found.change.Close(); closed != nil {
			done.Warnings = append(done.Warnings, closed.Error())
		}
	} else {
		s.await(found.login, done.Wait)
		if err := OpenAddress(done.Address); err != nil {
			done.Warnings = append(done.Warnings, "the browser did not open: "+err.Error())
		}
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"report": done}, nil
}

// await stores the login that the person makes, while the server runs. A newer one of the same server ends it.
func (s *Server) await(name string, wait func(context.Context) error) {
	ctx, cancel := context.WithCancel(s.base)
	next := &runningLogin{loginState: loginState{State: "waiting"}, cancel: cancel}
	s.lock.Lock()
	defer s.lock.Unlock()
	if before, ok := s.logins[name]; ok {
		before.cancel()
	}
	s.logins[name] = next
	// The caller is a request, so the count is above zero and the end of the server waits for this too.
	s.requests.Go(func() {
		defer cancel()
		err := wait(ctx)
		s.lock.Lock()
		defer s.lock.Unlock()
		next.State = "done"
		if err != nil {
			next.State, next.Error = "failed", err.Error()
		}
	})
}

// loginStates are those of the logins that this server started.
func (s *Server) loginStates() map[string]loginState {
	s.lock.Lock()
	defer s.lock.Unlock()
	states := map[string]loginState{}
	for _, name := range slices.Sorted(maps.Keys(s.logins)) {
		states[name] = s.logins[name].loginState
	}
	return states
}

// check starts a server and lists its tools, which also shows whether its stored values work.
func (s *Server) check(ctx context.Context, r *http.Request) (any, error) {
	var in server
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	view := catalog.Resolve(s.config.Caller)
	found, err := view.Server(in.Server, true)
	if err != nil {
		return nil, err
	}
	var result struct {
		Lines manage.Lines `json:"lines"`
		Error string       `json:"error,omitzero"`
		// Waiting are the read-only marks of this start that no person approved, so the page can offer that.
		Waiting []string `json:"waiting_marks,omitzero"`
	}
	for _, problem := range view.Problems {
		result.Lines = append(result.Lines, "problem: "+problem)
	}
	tools, err := manage.CheckServer(ctx, &result.Lines, view, found, true)
	if err != nil {
		result.Error = err.Error()
		return result, nil
	}
	// reason: the view has reported a broken file, and the last valid copy applies here too
	settings, _ := config.Load(view.Home)
	_, result.Waiting, _ = upstream.Marks(tools, settings.Approved(found.Ref(), found.Source))
	return result, nil
}
