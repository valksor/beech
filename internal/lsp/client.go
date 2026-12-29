// Package lsp starts the language servers of packages and asks them about files of the project.
package lsp

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/valksor/beech/internal/buildinfo"
	"github.com/valksor/beech/internal/launch"
	"github.com/valksor/beech/internal/servers"
)

const (
	defaultStartup = 60 * time.Second
	defaultRequest = 60 * time.Second
	// shutdownLimit is the most that the end of Beech waits for the answer of one server.
	shutdownLimit = 5 * time.Second
	// attempts is how often a request is sent that the server gave up because a file changed.
	attempts = 3
)

// connection speaks the protocol with one program.
type connection struct {
	definition servers.Language
	process    *launch.Process
	name       string

	// writing is taken by who writes, so that each message stays whole. broken means that one did not get through, so
	// nothing more can.
	writing chan struct{}
	broken  atomic.Bool

	lock    sync.Mutex
	next    int
	waiting map[string]chan message
	// published are the diagnostics that the server sent on its own, by file. A file that changed has none until the
	// server sends the next.
	published map[string]notes
	// working are the tokens of what the server does, such as reading the project.
	working map[string]bool
	// last is when the server got a file or said something about its work, and changed is closed then.
	last    time.Time
	changed chan struct{}

	// gone is closed when nothing more can be read, or the program has ended.
	gone         chan struct{}
	leave        func()
	capabilities map[string]jsontext.Value
}

type notes struct {
	version int
	items   []diagnostic
}

func newConnection(name string, definition servers.Language, process *launch.Process) *connection {
	c := &connection{
		name: name, definition: definition, process: process, waiting: map[string]chan message{},
		published: map[string]notes{}, working: map[string]bool{}, changed: make(chan struct{}), gone: make(chan struct{}),
		writing: make(chan struct{}, 1),
	}
	c.leave = sync.OnceFunc(func() { close(c.gone) })
	go c.read()
	go func() {
		for !process.Exited(time.Hour) {
		}
		// What it wrote last can still be read. A child of it can hold its output open, and then the reader never ends.
		time.Sleep(lastWords)
		c.leave()
	}()
	return c
}

// lastWords is how long Beech still reads after the end of a server.
const lastWords = 200 * time.Millisecond

func (c *connection) read() {
	defer c.leave()
	from := bufio.NewReader(c.process.Stdout)
	for {
		m, err := readMessage(from)
		if err != nil {
			return // reason: each call that waits says that the server ended
		}
		switch {
		case m.Method == "":
			c.lock.Lock()
			if waits, ok := c.waiting[string(m.ID)]; ok {
				delete(c.waiting, string(m.ID))
				waits <- m
			}
			c.lock.Unlock()
		case m.ID == nil:
			c.notified(m)
		default:
			// Not here, because a server that waits for a reader would then stop both.
			go c.answer(m)
		}
	}
}

// happened wakes who waits for the server. c.lock is held.
func (c *connection) happened() {
	c.last = time.Now()
	close(c.changed)
	c.changed = make(chan struct{})
}

func (c *connection) notified(m message) {
	var params struct {
		URI         string         `json:"uri"`
		Version     *int           `json:"version"`
		Diagnostics []diagnostic   `json:"diagnostics"`
		Token       jsontext.Value `json:"token"`
		Value       struct {
			Kind string `json:"kind"`
		} `json:"value"`
	}
	// reason: a notification that cannot be read tells nothing
	if json.Unmarshal(m.Params, &params, lenient) != nil {
		return
	}
	c.lock.Lock()
	defer c.lock.Unlock()
	switch m.Method {
	case "textDocument/publishDiagnostics":
		path, ok := pathOf(params.URI)
		before, known := c.published[path]
		if !ok || !known || params.Version != nil && *params.Version < before.version {
			return // reason: Beech did not open the file, or it has changed since
		}
		c.published[path] = notes{before.version, append([]diagnostic{}, params.Diagnostics...)}
	case "$/progress":
		switch params.Value.Kind {
		case "begin":
			c.working[string(params.Token)] = true
		case "end":
			delete(c.working, string(params.Token))
		}
	default:
		return
	}
	c.happened()
}

// answer replies to a request of the server. Beech lets it change nothing.
func (c *connection) answer(m message) {
	reply := message{ID: m.ID, Result: jsontext.Value("null")}
	switch m.Method {
	case "workspace/configuration":
		reply.Result = c.configuration(m.Params)
	case "workspace/applyEdit":
		reply.Result = jsontext.Value(`{"applied":false,"failureReason":"Beech does not change files"}`)
	case "workspace/workspaceFolders":
		reply.Result = encode(c.folders())
	case "client/registerCapability", "client/unregisterCapability", "window/workDoneProgress/create",
		"window/showMessageRequest":
	default:
		reply.Result, reply.Error = nil, &problem{noMethod, "Beech does not support " + m.Method}
	}
	// reason: a server that cannot be written to has ended, which the reader sees
	_ = c.write(context.Background(), reply)
}

// configuration gives a part of the declared settings for each item that the server asks for.
func (c *connection) configuration(params jsontext.Value) jsontext.Value {
	var asked struct {
		Items []struct {
			Section string `json:"section"`
		} `json:"items"`
	}
	// reason: a request that cannot be read asks for nothing
	_ = json.Unmarshal(params, &asked, lenient)
	result := make([]jsontext.Value, 0, len(asked.Items))
	for _, item := range asked.Items {
		value := c.definition.Settings
		for key := range strings.SplitSeq(item.Section, ".") {
			if key == "" {
				continue
			}
			var inner map[string]jsontext.Value
			if json.Unmarshal(value, &inner, lenient) != nil {
				inner = nil
			}
			value = inner[key]
		}
		if value == nil {
			value = jsontext.Value("null")
		}
		result = append(result, value)
	}
	return encode(result)
}

func (c *connection) folders() []map[string]string {
	return []map[string]string{{"uri": uriOf(c.definition.Folder), "name": "project"}}
}

// encode writes a value of Beech, which always can be written.
func encode(value any) jsontext.Value {
	data, err := json.Marshal(value, lenient)
	if err != nil {
		return jsontext.Value("null")
	}
	return data
}

func (c *connection) requestLimit() time.Duration {
	if c.definition.Request > 0 {
		return c.definition.Request
	}
	return defaultRequest
}

// write ends with ctx. A message that did not get through can have left a part of it, so the server is of no more use.
func (c *connection) write(ctx context.Context, m message) (err error) {
	defer func() {
		if err != nil {
			c.broken.Store(true)
		}
	}()
	select {
	case c.writing <- struct{}{}:
		defer func() { <-c.writing }()
	case <-ctx.Done():
		return ctx.Err()
	}
	// A server that reads nothing more must not hold the call.
	if err := c.process.Stdin.SetWriteDeadline(time.Now().Add(c.requestLimit())); err != nil {
		return fmt.Errorf("write to the language server %q: %w", c.name, err)
	}
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(stopped)
		// reason: the file is closed, which ends the write too
		_ = c.process.Stdin.SetWriteDeadline(time.Now())
	})
	defer func() {
		if !stop() {
			<-stopped // so that it does not end the next write
		}
	}()
	return writeMessage(c.process.Stdin, m)
}

func (c *connection) notify(ctx context.Context, method string, params any) error {
	return c.write(ctx, message{Method: method, Params: encode(params)})
}

// call sends a request and reads its result into result, which can be nil.
func (c *connection) call(ctx context.Context, limit time.Duration, method string, params, result any) error {
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for attempt := 1; ; attempt++ {
		answer, err := c.ask(limited, method, params)
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, context.DeadlineExceeded):
			return fmt.Errorf("the language server %q did not answer %s within %s", c.name, method, limit)
		case err != nil:
			return err
		case answer.Error == nil:
			if result == nil || len(answer.Result) == 0 {
				return nil
			}
			if err := json.Unmarshal(answer.Result, result, lenient); err != nil {
				return fmt.Errorf("the language server %q gave an answer to %s that cannot be read: %w", c.name, method, err)
			}
			return nil
		case attempt < attempts && slices.Contains([]int64{contentModified, serverCancelled}, answer.Error.Code):
			// It read a change during the request.
			if _, err := c.quiet(limited, limit, nil); err != nil && ctx.Err() == nil && !errors.Is(err, context.DeadlineExceeded) {
				return err
			}
		default:
			return fmt.Errorf("the language server %q refused %s: %w", c.name, method, answer.Error)
		}
	}
}

func (c *connection) ask(ctx context.Context, method string, params any) (message, error) {
	waits := make(chan message, 1)
	c.lock.Lock()
	c.next++
	id := strconv.Itoa(c.next)
	c.waiting[id] = waits
	c.lock.Unlock()
	defer func() {
		c.lock.Lock()
		defer c.lock.Unlock()
		delete(c.waiting, id)
	}()
	request := message{ID: jsontext.Value(id), Method: method}
	if params != nil {
		request.Params = encode(params)
	}
	if err := c.write(ctx, request); err != nil {
		return message{}, cmp.Or(ctx.Err(), c.ended(err))
	}
	select {
	case answer := <-waits:
		return answer, nil
	case <-c.gone:
		// The answer can have come just before the end.
		select {
		case answer := <-waits:
			return answer, nil
		default:
			return message{}, c.ended(nil)
		}
	case <-ctx.Done():
		// Not with ctx, which has ended. reason: a server that is gone has nothing to cancel
		soon, cancel := context.WithTimeout(context.Background(), lastWords)
		defer cancel()
		_ = c.notify(soon, "$/cancelRequest", map[string]jsontext.Value{"id": jsontext.Value(id)})
		return message{}, ctx.Err()
	}
}

// ended is the error of a call when nothing more can be read or written.
func (c *connection) ended(err error) error {
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return fmt.Errorf("the language server %q reads nothing more", c.name)
	}
	return fmt.Errorf("the language server %q ended: ask again to start it once more", c.name)
}

// A test shortens these two.
var (
	// settle is how long a server says nothing before Beech takes its diagnostics as complete.
	settle = time.Second
	// workLimit is the most that a call waits for a server that still reads the project.
	workLimit = 20 * time.Second
)

// quiet waits until the server has done its work and said nothing for a moment, and until ready, which can be nil and
// gets the lock. It is false when limit ended first.
func (c *connection) quiet(ctx context.Context, limit time.Duration, ready func() bool) (bool, error) {
	started := time.Now()
	for {
		c.lock.Lock()
		changed, rest := c.changed, settle-time.Since(c.last)
		still := workLimit - time.Since(started)
		is := ready == nil || ready()
		if len(c.working) > 0 && still > 0 {
			rest = still
		}
		c.lock.Unlock()
		if is && rest <= 0 {
			return true, nil
		}
		wait := limit - time.Since(started)
		if wait <= 0 {
			return false, nil
		}
		if is {
			wait = min(wait, rest)
		}
		select {
		case <-changed:
		case <-time.After(wait):
		case <-c.gone:
			return false, c.ended(nil)
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
}

func (c *connection) busy() bool {
	c.lock.Lock()
	defer c.lock.Unlock()
	return len(c.working) > 0
}

// can reports whether the server said that it supports what the provider is for.
func (c *connection) can(provider string) bool {
	value := bytes.TrimSpace(c.capabilities[provider])
	return len(value) > 0 && string(value) != "false" && string(value) != "null"
}

// over reports that the server cannot take another call.
func (c *connection) over() bool {
	select {
	case <-c.gone:
		return true
	default:
		return c.broken.Load()
	}
}

func (c *connection) initialize(ctx context.Context) error {
	limit := c.definition.Startup
	if limit == 0 {
		limit = defaultStartup
	}
	root := uriOf(c.definition.Folder)
	params := map[string]any{
		// Not the ID of Beech: inside the sandbox it is not to be seen, and a server that looks for it would end.
		"processId":  nil,
		"clientInfo": map[string]string{"name": "beech", "version": buildinfo.Version},
		"rootPath":   c.definition.Folder, "rootUri": root, "workspaceFolders": c.folders(),
		"capabilities": map[string]any{
			"general": map[string]any{"positionEncodings": []string{"utf-16"}},
			"window":  map[string]any{"workDoneProgress": true},
			"workspace": map[string]any{
				"configuration": true, "workspaceFolders": true, "didChangeConfiguration": map[string]any{},
				"didChangeWatchedFiles": map[string]any{"dynamicRegistration": true}, "symbol": map[string]any{},
			},
			"textDocument": map[string]any{
				"synchronization":    map[string]any{"didSave": true},
				"publishDiagnostics": map[string]any{"versionSupport": true},
				"diagnostic":         map[string]any{},
				"definition":         map[string]any{"linkSupport": true},
				"references":         map[string]any{},
				"hover":              map[string]any{"contentFormat": []string{"markdown", "plaintext"}},
				"documentSymbol":     map[string]any{"hierarchicalDocumentSymbolSupport": true},
			},
		},
	}
	if c.definition.Options != nil {
		params["initializationOptions"] = c.definition.Options
	}
	var result struct {
		Capabilities map[string]jsontext.Value `json:"capabilities"`
	}
	if err := c.call(ctx, limit, "initialize", params, &result); err != nil {
		return err
	}
	c.capabilities = result.Capabilities
	if err := c.notify(ctx, "initialized", struct{}{}); err != nil {
		return c.ended(err)
	}
	if c.definition.Settings != nil {
		if err := c.notify(ctx, "workspace/didChangeConfiguration",
			map[string]jsontext.Value{"settings": c.definition.Settings}); err != nil {
			return c.ended(err)
		}
	}
	return nil
}

// close ends the server, first with its protocol.
func (c *connection) close() error {
	limit := shutdownLimit
	if declared := c.definition.Shutdown; declared > 0 {
		limit = min(limit, declared)
	}
	// The stop also ends a write that the server does not read.
	stop := time.AfterFunc(limit, func() { _ = c.process.Stop() }) // reason: the error comes again below
	defer stop.Stop()
	// reason: whatever the server answers, its process ends
	if !c.over() && c.call(context.Background(), limit, "shutdown", nil, nil) == nil {
		_ = c.notify(context.Background(), "exit", nil)
	}
	return c.process.Stop()
}
