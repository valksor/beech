// Package host serves a program that hosts agents, with one JSON object per line. docs/hosts.md has the protocol.
package host

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/valksor/beech/internal/ui"
)

// lineLimit is the longest line in each direction, without its end.
const lineLimit = 16 << 20

// The codes of the errors. A host can rely on them.
const (
	codeNoHello         = "no_hello"
	codeVersion         = "unsupported_version"
	codeBadRequest      = "bad_request"
	codeUnknownMethod   = "unknown_method"
	codeUnknownEvent    = "unknown_event"
	codeToolShape       = "unknown_tool_shape"
	codeUnknownSession  = "unknown_session"
	codeWrongKey        = "wrong_key"
	codeEndedSession    = "ended_session"
	codeUnknownRole     = "unknown_role"
	codeNotCovered      = "not_covered"
	codeRequiredHook    = "required_hook"
	codeUnknownItem     = "unknown_item"
	codeLoginFailed     = "login_failed"
	codeNotAllowed      = "not_allowed"
	codeSandboxNotReady = "sandbox_not_ready"
	codeNeedsSandbox    = "needs_sandbox"
	codeTooLarge        = "too_large"
	codeCancelled       = "cancelled"
	codeOpenFailed      = "open_failed"
	codeInternal        = "internal"
)

// failure is the error of an answer.
type failure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitzero"`
}

func (f *failure) Error() string { return f.Message }

func refused(code, format string, args ...any) *failure {
	return &failure{Code: code, Message: fmt.Sprintf(format, args...)}
}

// connection is one host. It can use each session that it made or attached without the key.
type connection struct {
	env   []string
	clean func(string) string
	// life ends each request, also when an answer cannot be written.
	life context.Context
	end  context.CancelCauseFunc
	// greeted is set by a good "hello". Only the reader of the lines uses it.
	greeted bool

	writing sync.Mutex
	out     io.Writer

	lock     sync.Mutex
	running  map[string]context.CancelFunc
	owned    map[string]bool
	requests sync.WaitGroup

	// noticing guards what the host was told, and keeps a notice out of a change that the host makes.
	noticing sync.Mutex
	followed map[string]*followed
	logins   map[string]loginState
	stamp    string
	// attempts are the logins that run, under lock.
	attempts map[string]*attempted

	// server shows the pages of Beech, and is nil before the first "open". showing guards it.
	pages   ui.Config
	showing sync.Mutex
	server  *ui.Server
}

// method answers one request. It runs beside the others.
type method func(*connection, context.Context, jsontext.Value) (any, error)

var methods = map[string]method{
	"session": (*connection).session,
	"catalog": (*connection).catalog,
	"hook":    (*connection).hook,
	"command": (*connection).command,
	"status":  (*connection).status,
	"login":   (*connection).login,
	"open":    (*connection).showPage,
}

// Run serves the host until it closes in or ctx ends. It returns when no program of a request runs any more. pages is
// what "open" shows.
func Run(
	ctx context.Context, env []string, clean func(string) string, pages ui.Config, in io.Reader, out io.Writer,
) error {
	life, end := context.WithCancelCause(ctx)
	defer end(nil)
	c := &connection{
		env: env, clean: clean, life: life, end: end, out: out, pages: pages,
		running: map[string]context.CancelFunc{}, owned: map[string]bool{}, followed: map[string]*followed{},
		attempts: map[string]*attempted{},
	}
	c.requests.Go(c.watch)
	lines := make(chan line)
	// A read cannot be stopped, so ctx ends the wait and then the process.
	go read(life, in, lines)
	var failed error
	for open := true; open; {
		select {
		case <-life.Done():
			open = false
		case next, more := <-lines:
			switch {
			case !more:
				open = false
			case next.err != nil:
				failed, open = fmt.Errorf("read a request: %w", next.err), false
			case next.tooLong:
				c.answer(nil, nil, refused(codeTooLarge, "the line is longer than %d bytes", lineLimit))
			default:
				c.take(next.data)
			}
		}
	}
	end(nil)
	c.requests.Wait()
	if c.server != nil {
		c.server.Close()
	}
	if cause := context.Cause(life); errors.Is(cause, errWrite) {
		return cause
	}
	return failed
}

type line struct {
	data    []byte
	tooLong bool
	err     error
}

// read sends each line of in. It keeps at most one line that is too long, and reads over the rest of it.
func read(ctx context.Context, in io.Reader, lines chan<- line) {
	defer close(lines)
	send := func(next line) bool {
		select {
		case lines <- next:
			return true
		case <-ctx.Done():
			return false
		}
	}
	reader := bufio.NewReader(in)
	var next line
	for {
		part, err := reader.ReadSlice('\n')
		if !next.tooLong {
			next.data = append(next.data, part...)
			if len(bytes.TrimSuffix(next.data, []byte("\n"))) > lineLimit {
				next = line{tooLong: true}
			}
		}
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case err == nil:
		case errors.Is(err, io.EOF):
			if len(next.data) > 0 || next.tooLong {
				send(next)
			}
			return
		default:
			send(line{err: err})
			return
		}
		if !send(next) {
			return
		}
		next = line{}
	}
}

// take reads one request, and answers it or starts it.
func (c *connection) take(data []byte) {
	if len(bytes.TrimSpace(data)) == 0 {
		return
	}
	var members map[string]jsontext.Value
	if err := json.Unmarshal(data, &members, jsontext.AllowInvalidUTF8(true)); err != nil || members == nil {
		c.answer(nil, nil, refused(codeBadRequest, "the line is not one JSON object"))
		return
	}
	id := members["id"]
	if kind := id.Kind(); kind != '"' && kind != '0' {
		c.answer(nil, nil, refused(codeBadRequest, `"id" must be a text or a number`))
		return
	}
	for key := range members {
		if key != "id" && key != "method" && key != "params" {
			c.answer(id, nil, refused(codeBadRequest, `a request has only "id", "method" and "params", not %q`, key))
			return
		}
	}
	var name string
	if err := json.Unmarshal(members["method"], &name); err != nil || name == "" {
		c.answer(id, nil, refused(codeBadRequest, `"method" must be a text`))
		return
	}
	c.lock.Lock()
	_, taken := c.running[string(id)]
	c.lock.Unlock()
	params := members["params"]
	switch {
	case taken:
		c.answer(id, nil, refused(codeBadRequest, `a request with this "id" runs now`))
	case name == "hello":
		result, err := c.hello(params)
		c.answer(id, result, err)
	case name == "cancel":
		result, err := c.cancel(params)
		c.answer(id, result, err)
	case !c.greeted:
		c.answer(id, nil, refused(codeNoHello, `send "hello" first`))
	case methods[name] != nil:
		c.start(id, methods[name], params)
	default:
		c.answer(id, nil, refused(codeUnknownMethod, "no method is %q", name))
	}
}

// start runs a request beside the others. A request that "cancel" stopped answers "cancelled", whatever it did.
func (c *connection) start(id jsontext.Value, run method, params jsontext.Value) {
	ctx, cancel := context.WithCancel(c.life)
	key := string(id)
	c.lock.Lock()
	c.running[key] = cancel
	c.lock.Unlock()
	c.requests.Go(func() {
		defer cancel()
		result, err := c.guarded(ctx, run, params)
		c.lock.Lock()
		if ctx.Err() != nil {
			err = refused(codeCancelled, "the request was stopped")
		}
		delete(c.running, key)
		c.lock.Unlock()
		c.answer(id, result, err)
	})
}

// guarded keeps a fault of one request from the others. The host refuses its call, as for each error.
func (c *connection) guarded(ctx context.Context, run method, params jsontext.Value) (result any, err error) {
	defer func() {
		if recover() != nil {
			err = refused(codeInternal, "a fault of Beech stopped the request")
		}
	}()
	return run(c, ctx, params)
}

func (c *connection) cancel(params jsontext.Value) (any, error) {
	var in struct {
		ID jsontext.Value `json:"id"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	if kind := in.ID.Kind(); kind != '"' && kind != '0' {
		return nil, refused(codeBadRequest, `"id" of "params" must be the "id" of a request`)
	}
	c.lock.Lock()
	defer c.lock.Unlock()
	stop, running := c.running[string(in.ID)]
	if running {
		stop()
	}
	return struct {
		Cancelled bool `json:"cancelled"`
	}{running}, nil
}

var errWrite = errors.New("write an answer to the host")

// notify writes one notice, which has no "id".
func (c *connection) notify(name string, params any) {
	data, err := json.Marshal(struct {
		Method string `json:"method"`
		Params any    `json:"params"`
	}{name, params})
	if err != nil || len(data) > lineLimit {
		return // reason: the host learns the same from its next request
	}
	c.send(data)
}

// answer writes one line. Without id it is "null", for a line that cannot be read.
func (c *connection) answer(id jsontext.Value, result any, failed error) {
	if id == nil {
		id = jsontext.Value("null")
	}
	data, err := encodeAnswer(id, result, failed)
	if err == nil && len(data) > lineLimit {
		data, err = encodeAnswer(id, nil, refused(codeTooLarge, "the answer is longer than %d bytes", lineLimit))
	}
	if err != nil {
		data, err = encodeAnswer(id, nil, refused(codeInternal, "Beech cannot write the answer"))
	}
	if err != nil {
		c.end(fmt.Errorf("%w: %w", errWrite, err))
		return
	}
	c.send(data)
}

func (c *connection) send(data []byte) {
	c.writing.Lock()
	defer c.writing.Unlock()
	if _, err := c.out.Write(append(data, '\n')); err != nil {
		c.end(fmt.Errorf("%w: %w", errWrite, err))
	}
}

func encodeAnswer(id jsontext.Value, result any, failed error) ([]byte, error) {
	answer := struct {
		ID     jsontext.Value `json:"id"`
		Result any            `json:"result,omitzero"`
		Error  *failure       `json:"error,omitzero"`
	}{ID: id, Result: result}
	if failed != nil {
		answer.Result = nil
		if !errors.As(failed, &answer.Error) {
			answer.Error = &failure{Code: codeInternal, Message: failed.Error()}
		}
	}
	return json.Marshal(answer, json.Deterministic(true), jsontext.AllowInvalidUTF8(true))
}

// decode reads the params strictly. No error quotes a value of them.
func decode(params jsontext.Value, into any) error {
	if params == nil {
		params = jsontext.Value("{}")
	}
	if params.Kind() != '{' {
		return refused(codeBadRequest, `"params" must be an object`)
	}
	err := json.Unmarshal(params, into, json.RejectUnknownMembers(true), jsontext.AllowInvalidUTF8(true))
	var semantic *json.SemanticError
	switch {
	case err == nil:
		return nil
	case !errors.As(err, &semantic):
		return refused(codeBadRequest, `"params" cannot be read`)
	case errors.Is(semantic.Err, json.ErrUnknownName):
		return refused(codeBadRequest, "the param %q is not known", semantic.JSONPointer.LastToken())
	}
	return refused(codeBadRequest, "the param %q has a wrong type", semantic.JSONPointer.LastToken())
}
