package host

import (
	"context"
	"crypto/rand"
	"encoding/json/jsontext"
	"errors"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/login"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/upstream"
)

// loginLimit is how long a person has to log in. A test shortens it.
var loginLimit = 10 * time.Minute

// attempted is one login of this connection that runs.
type attempted struct {
	attempt *login.Attempt
	cancel  context.CancelFunc
	// settled is closed when the login is stored or has failed, and failed says why.
	settled chan struct{}
	failed  error
}

// confirmation says what the login is for, which "beech server login" asks a person to approve.
type confirmation struct {
	Server       string   `json:"server"`
	Address      string   `json:"address"`
	LoginService string   `json:"login_service"`
	Scopes       []string `json:"scopes"`
	Notes        []string `json:"notes"`
}

type started struct {
	Attempt string       `json:"attempt"`
	Address string       `json:"address"`
	Expires time.Time    `json:"expires"`
	Confirm confirmation `json:"confirm"`
}

// ended is the notice of the end of an attempt.
type ended struct {
	Attempt string `json:"attempt"`
	OK      bool   `json:"ok"`
	Reason  string `json:"reason"`
}

func (c *connection) login(ctx context.Context, params jsontext.Value) (any, error) {
	var in struct {
		Action  string `json:"action"`
		Server  string `json:"server"`
		Handle  string `json:"handle"`
		Key     string `json:"key"`
		Attempt string `json:"attempt"`
		Address string `json:"address"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	switch in.Action {
	case "start":
		if in.Server == "" || in.Attempt != "" || in.Address != "" {
			return nil, refused(codeBadRequest, `"start" takes "server", and "handle" and "key" of a session`)
		}
		return c.startLogin(ctx, in.Server, in.Handle, in.Key)
	case "finish", "cancel":
		if in.Attempt == "" || in.Server != "" || in.Handle != "" || in.Key != "" ||
			(in.Action == "finish") != (in.Address != "") {
			return nil, refused(codeBadRequest, `"finish" takes "attempt" and "address", and "cancel" only "attempt"`)
		}
	default:
		return nil, refused(codeBadRequest, `"action" must be start, finish or cancel`)
	}
	c.lock.Lock()
	running := c.attempts[in.Attempt]
	c.lock.Unlock()
	if running == nil {
		return nil, refused(codeLoginFailed, "no login has this attempt: it has ended, or was not started here")
	}
	if in.Action == "cancel" {
		running.cancel()
		<-running.settled
		return struct{}{}, nil
	}
	// The errors of the attempt have nothing of the pasted address.
	if err := running.attempt.Finish(in.Address); err != nil {
		return nil, refused(codeLoginFailed, "%s", c.clean(err.Error()))
	}
	select {
	case <-running.settled:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if running.failed != nil {
		return nil, refused(codeLoginFailed, "%s", c.clean(running.failed.Error()))
	}
	return struct{}{}, nil
}

// startLogin starts one attempt. It runs after the request, until it has an answer, its time ends, or the connection.
func (c *connection) startLogin(ctx context.Context, name, handle, key string) (any, error) {
	home, err := store.Open()
	if err != nil {
		return nil, err
	}
	view := catalog.Resolve(catalog.Caller{Dir: home.Dir(), Role: scope.DefaultRole})
	if handle != "" {
		_, content, err := c.open(home, handle, key)
		if err != nil {
			return nil, err
		}
		view = viewOf(content, content.Off)
	}
	server, err := view.Server(name, true)
	if err != nil {
		return nil, refused(codeUnknownItem, "%s", c.clean(err.Error()))
	}
	failed := func(err error) error { return refused(codeLoginFailed, "%s", c.clean(err.Error())) }
	target, err := upstream.LoginTarget(ctx, view, server)
	if err != nil {
		return nil, failed(err)
	}
	// reason: the view has reported a broken file, and the last valid copy applies here too
	settings, _ := config.Load(home.Dir())
	values := secrets.Open(home, settings.SecretStore)
	entries, err := values.Entries()
	if err == nil {
		// Before the browser, because a login that cannot be stored is lost.
		err = values.Mismatch(entries)
	}
	if err != nil {
		return nil, failed(err)
	}

	life, cancel := context.WithTimeout(c.life, loginLimit)
	stop := context.AfterFunc(ctx, cancel)
	attempt, err := login.Start(life, upstream.LoginConfig(server, target))
	if !stop() && err == nil {
		err = errors.Join(ctx.Err(), attempt.Close())
	}
	if err != nil {
		cancel()
		var noClient *login.NoClientError
		if errors.As(err, &noClient) {
			err = errors.New(noClient.Error() + `. Register one there, and run in a terminal: beech server login ` +
				catalog.ShellWord(server.Name) + " --client-id <id>")
		}
		return nil, failed(err)
	}
	deadline, _ := life.Deadline()
	id := "la_" + rand.Text()
	running := &attempted{attempt: attempt, cancel: cancel, settled: make(chan struct{})}
	c.lock.Lock()
	c.attempts[id] = running
	c.lock.Unlock()
	binding := upstream.LoginBinding(server)
	c.requests.Go(func() { c.awaitLogin(life, id, running, values, binding) })

	notes := upstream.LoginNotes(server, target, attempt.Service, entries)
	for i := range notes {
		notes[i] = c.clean(notes[i])
	}
	return started{
		Attempt: id, Address: attempt.Address, Expires: deadline.UTC().Truncate(time.Second),
		Confirm: confirmation{
			Server: server.Name, Address: server.Definition.Origin(), LoginService: attempt.Service,
			Scopes: append([]string{}, attempt.Scopes...), Notes: notes,
		},
	}, nil
}

// awaitLogin stores the answer of an attempt, and tells the host how it ended.
func (c *connection) awaitLogin(
	life context.Context, id string, running *attempted, values secrets.Store, binding secrets.Binding,
) {
	defer running.cancel()
	result, err := running.attempt.Wait(life)
	cause := life.Err()
	switch {
	case errors.Is(cause, context.DeadlineExceeded):
		err = errors.New("no answer came in time, so nothing changed")
	case cause != nil:
		err = errors.New("the login was cancelled, so nothing changed")
	case err == nil:
		// The login service gave the login already, so it is stored also when the connection ends now.
		err = login.Save(context.WithoutCancel(life), values, binding, running.attempt.Service, result)
	}
	running.failed = errors.Join(err, running.attempt.Close())
	c.lock.Lock()
	delete(c.attempts, id)
	c.lock.Unlock()
	close(running.settled)
	// The host that cancelled knows it, and one that is gone reads nothing.
	if c.life.Err() != nil || errors.Is(cause, context.Canceled) {
		return
	}
	told := ended{Attempt: id, OK: running.failed == nil}
	if running.failed != nil {
		told.Reason = c.clean(running.failed.Error())
	}
	c.notify("login", told)
}
