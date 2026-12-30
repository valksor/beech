// Package upstream connects to MCP servers, and no error of it has a stored value or a filled-in text.
package upstream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/buildinfo"
	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/launch"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/servers"
	"github.com/valksor/beech/internal/store"
)

const (
	defaultStartup = 30 * time.Second
	shell          = "/bin/sh"
	// listDelay collects the notifications of a changed list that come close together.
	listDelay = 200 * time.Millisecond
)

// A test shortens these.
var (
	helperLimit = 10 * time.Second
	closeLimit  = 2 * time.Second
)

// Session is the connection to one server.
type Session struct {
	// Name and Version are what the server says about itself.
	Name, Version string
	// Warnings are for a person.
	Warnings []string

	server catalog.Server
	home   string
	values secrets.Store
	stored map[string]string
	// options are the userConfig values of the package by key, and secretOptions the sensitive ones of them.
	options       map[string]string
	secretOptions []string
	// optionLists are the single values of the options that can have several.
	optionLists map[string][]string
	expires     map[string]string // by variable, only for the values that have a date

	link link
	// life ends each call and each read of the list.
	life    context.Context
	end     context.CancelFunc
	running sync.WaitGroup // the calls and the reads of a changed list
	// opened is closed when the connection can be used.
	opened chan struct{}
	// rereading keeps an older list from being saved after a newer one.
	rereading sync.Mutex

	lock  sync.Mutex
	tools []*mcp.Tool
	// content is what this connection listed besides the tools, or nil.
	content *Content
	// calls are those that run, the oldest first, and asking counts the questions without an answer.
	calls           []*Call
	asking, started int
	// stale means that a read of the changed list will start.
	stale, closed bool
	// broken means that a request found the connection lost.
	broken atomic.Bool

	client  *mcp.ClientSession
	process *launch.Process
	web     *web

	once    sync.Once
	stopped error
}

// Events are what the servers tell outside of a call. Each func can be nil.
type Events struct {
	// ListChanged runs after a server changed its tools, and the new list is saved.
	ListChanged func()
	// Completed runs after a server said that a person is done at its address.
	Completed func(*mcp.ElicitationCompleteParams)
	// Problem gets what a person has to know, and what did not stop a call.
	Problem func(error)
}

// link is what a connection has of its pool and of the client of Beech. The zero value has nothing.
type link struct {
	modes  Modes
	events Events
	// hold keeps the connection open until the func that it returns is called.
	hold func() func()
	// current reports that the connection still takes new calls.
	current func() bool
}

// Connect checks no rule and no role, because "server check" in a terminal needs none.
func Connect(ctx context.Context, view catalog.View, server catalog.Server) (*Session, error) {
	return dial(ctx, view, server, link{})
}

func dial(ctx context.Context, view catalog.View, server catalog.Server, with link) (_ *Session, err error) {
	started := time.Now()
	defer func() { store.RecordActivityAt(view.Home, store.UpstreamConnect, store.ActivityResult(err), started) }()
	s := &Session{server: server, link: with, opened: make(chan struct{})}
	s.life, s.end = context.WithCancel(context.Background())
	ready := false
	defer func() {
		if !ready {
			s.end()
		}
	}()
	home, err := store.Open()
	if err != nil {
		return nil, err
	}
	filled, err := s.prepare(ctx, view, home)
	if err != nil {
		return nil, err
	}

	limit := s.startupLimit()
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	seen := &probe{}
	if err := s.open(context.WithValue(limited, probeKey{}, seen), view, filled); err != nil {
		var failed *Error
		if !errors.As(err, &failed) {
			failed = s.explain(ctx, limited, limit, seen, err)
		}
		closing := s.Close()
		if failed == nil {
			return nil, errors.Join(ctx.Err(), closing)
		}
		failed.Stderr = s.Stderr()
		return nil, errors.Join(failed, closing)
	}
	if err := saveList(s.home, server, s.tools); err != nil {
		s.Warnings = append(s.Warnings, "the tool list is not saved: "+err.Error())
	} else if err := s.noteContent(); err != nil { // beside the list, so a folder that fails is named once
		s.Warnings = append(s.Warnings, "the resources and prompts are not noted: "+err.Error())
	}
	ready = true
	close(s.opened)
	return s, nil
}

// prepare reads the stored values, and returns the definition with each value in place.
func (s *Session) prepare(ctx context.Context, view catalog.View, home store.Store) (servers.Definition, error) {
	var none servers.Definition
	definition := s.server.Definition
	switch {
	case s.server.Broken != "":
		return none, s.fail(Failed, "is broken: %s", s.server.Broken)
	case s.server.Lacks != "":
		return none, s.fail(CredentialMissing, "cannot start: %s", s.server.Lacks)
	}
	s.home = home.Dir()
	if err := s.readValues(ctx, view, home); err != nil {
		return none, s.fail(CredentialMissing, "has stored values that cannot be read: %v", err)
	}
	given := s.given()
	lookup := func(name string) (string, bool) {
		// Lacks has refused a key that the package does not declare, so a key without a value is optional.
		if key, ok := servers.OptionName(name); ok {
			return s.options[key], true
		}
		value, ok := given[name]
		return value, ok
	}
	if missing := definition.Missing(func(name string) bool {
		_, ok := given[name]
		return ok
	}); len(missing) > 0 {
		return none, MissingError(s.server, missing)
	}
	filled, err := definition.Spread(s.optionLists).Fill(s.server.Folders, lookup)
	if err != nil {
		return none, s.fail(Failed, "cannot be used: %v", err)
	}
	return filled, nil
}

func (s *Session) startupLimit() time.Duration {
	if limit := s.server.Definition.StartupTimeout; limit > 0 {
		return limit
	}
	return defaultStartup
}

// given are the values that fill the declaration and that its programs get: a stored one wins over one of a rule.
func (s *Session) given() map[string]string {
	values := maps.Clone(s.server.Env)
	if values == nil {
		values = map[string]string{}
	}
	maps.Copy(values, s.stored)
	return values
}

// programValues are what the programs of the server get in their environment.
func (s *Session) programValues() map[string]string {
	values := s.given()
	maps.Copy(values, launch.OptionEnv(s.options))
	return values
}

// readValues reads the stored values of the server, and their dates.
func (s *Session) readValues(ctx context.Context, view catalog.View, home store.Store) error {
	// reason: the view has reported a broken file, and the last valid copy applies here too
	settings, _ := config.Load(view.Home)
	s.values = secrets.Open(home, settings.SecretStore)
	binding := bindingOf(s.server)
	var err error
	if s.stored, err = s.values.Values(ctx, binding); err != nil {
		return err
	}
	pkg := view.ServerPackage(s.server)
	if s.options, s.optionLists, err = launch.OptionValues(ctx, home, settings.SecretStore, pkg); err != nil {
		return err
	}
	s.secretOptions = nil
	for _, option := range pkg.Options {
		if option.Sensitive {
			s.secretOptions = append(append(s.secretOptions, s.options[option.Key]), s.optionLists[option.Key]...)
		}
	}
	entries, err := s.values.Entries()
	if err != nil {
		return err
	}
	s.expires = map[string]string{}
	for _, entry := range entries {
		binding.Variable = entry.Variable
		if entry.Binding == binding && entry.Expires != "" {
			s.expires[entry.Variable] = entry.Expires
		}
	}
	return nil
}

// open connects, and reads the tools.
func (s *Session) open(ctx context.Context, view catalog.View, filled servers.Definition) error {
	var transport mcp.Transport
	if filled.Transport == servers.Stdio {
		if err := s.start(view, filled); err != nil {
			return err
		}
		// The end of the input is the first step of Stop, and it must not close what the program still writes to.
		reader := &tap{ReadCloser: io.NopCloser(s.process.Stdout), report: s.progressed}
		transport = &mcp.IOTransport{Reader: reader, Writer: s.process.Stdin}
	} else {
		s.web = newWeb(filled.Headers)
		s.web.progress = s.progressed
		if err := s.useLogin(ctx, filled); err != nil {
			return err
		}
		if filled.HeadersHelper != "" {
			s.web.helper = func(ctx context.Context) (http.Header, error) { return s.helperHeaders(ctx, view, filled) }
			if err := s.web.refresh(ctx); err != nil {
				return s.fail(Failed, "got no headers from its headersHelper: %s", s.redact(err.Error()))
			}
		}
		// Until the tools are read, the end of the startup time also ends each request.
		stop := context.AfterFunc(ctx, s.web.end)
		defer stop()
		var err error
		if transport, err = s.webTransport(filled); err != nil {
			return err
		}
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "beech", Version: buildinfo.Version}, s.clientOptions())
	client.AddSendingMiddleware(noCache)
	client.AddReceivingMiddleware(s.noOtherRequests)
	var err error
	if s.client, err = client.Connect(ctx, transport, nil); err != nil {
		return err
	}
	initialized := s.client.InitializeResult()
	if info := initialized.ServerInfo; info != nil {
		s.Name, s.Version = s.redact(info.Name), s.redact(info.Version)
	}
	_, err = s.list(ctx)
	return err
}

// clientOptions tell a server what the client of Beech can do, and nothing more: no roots and no sampling.
func (s *Session) clientOptions() *mcp.ClientOptions {
	options := &mcp.ClientOptions{
		Capabilities: &mcp.ClientCapabilities{},
		// A question of a server with the new protocol goes on to the client of Beech, so the SDK must not answer it.
		MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	}
	if modes := s.link.modes; modes != (Modes{}) {
		asks := &mcp.ElicitationCapabilities{}
		if modes.Form {
			asks.Form = &mcp.FormElicitationCapabilities{}
		}
		if modes.URL {
			asks.URL = &mcp.URLElicitationCapabilities{}
		}
		options.Capabilities.Elicitation, options.ElicitationHandler = asks, s.elicit
	}
	// With this handler, the SDK also subscribes to the changes of a server with the new protocol.
	if s.link.events.ListChanged != nil {
		options.ToolListChangedHandler = func(context.Context, *mcp.ToolListChangedRequest) { s.listChanged() }
	}
	if completed := s.link.events.Completed; completed != nil {
		options.ElicitationCompleteHandler = func(_ context.Context, request *mcp.ElicitationCompleteNotificationRequest) {
			completed(request.Params)
		}
	}
	return options
}

// listChanged reads the list once for all notifications that come before the read starts.
func (s *Session) listChanged() {
	s.lock.Lock()
	defer s.lock.Unlock()
	if s.stale || s.closed {
		return
	}
	s.stale = true
	s.running.Go(s.reread)
}

func (s *Session) reread() {
	select {
	case <-s.life.Done():
		return
	case <-time.After(listDelay):
	}
	select {
	case <-s.life.Done():
		return
	case <-s.opened:
	}
	s.rereading.Lock()
	defer s.rereading.Unlock()
	s.lock.Lock()
	s.stale = false
	s.lock.Unlock()
	// A connection that is replaced must not save the list of its old declaration.
	if s.link.current != nil && !s.link.current() {
		return
	}
	// reason: nobody waits for this read, and a call reports a server that fails
	if _, err := s.List(s.life); err == nil {
		s.link.events.ListChanged()
	}
}

// noCache takes the time to live from each list and resource, so that the SDK never answers from its cache.
func noCache(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, request)
		if err != nil {
			return result, err
		}
		switch found := result.(type) {
		case *mcp.ListToolsResult:
			found.TTLMs = 0
		case *mcp.ListResourcesResult:
			found.TTLMs = 0
		case *mcp.ListResourceTemplatesResult:
			found.TTLMs = 0
		case *mcp.ListPromptsResult:
			found.TTLMs = 0
		case *mcp.ReadResourceResult:
			found.TTLMs = 0
		}
		return result, nil
	}
}

// list reads each page of the tools from the server.
func (s *Session) list(ctx context.Context) ([]*mcp.Tool, error) {
	if capabilities := s.client.InitializeResult().Capabilities; capabilities == nil || capabilities.Tools == nil {
		return nil, nil
	}
	var tools []*mcp.Tool
	for tool, err := range s.client.Tools(ctx, nil) {
		if err != nil {
			return nil, err
		}
		if s.allows(tool.Name) {
			tools = append(tools, tool)
		}
	}
	tools, err := redactIn(s, tools)
	if err != nil {
		return nil, err
	}
	s.lock.Lock()
	defer s.lock.Unlock()
	s.tools = tools
	return tools, nil
}

// List reads the tools as the server has them now, and saves them.
func (s *Session) List(ctx context.Context) ([]*mcp.Tool, error) {
	limit := s.startupLimit()
	s.lock.Lock()
	busy := len(s.calls) > 0
	s.lock.Unlock()
	limited, cancel := context.WithCancel(ctx)
	// A server that does one thing at a time lists its tools only after the calls that run.
	if !busy {
		limited, cancel = context.WithTimeout(ctx, limit)
	}
	defer cancel()
	seen := &probe{}
	tools, err := s.list(context.WithValue(limited, probeKey{}, seen))
	if err != nil {
		// A list changes nothing, so a server that forgot the session can always be asked again.
		return nil, s.lost(ctx, limited, limit, seen, err, true)
	}
	// reason: a list that cannot be saved is no error for a call
	_ = saveList(s.home, s.server, tools)
	return tools, nil
}

// start starts the program of a stdio server.
func (s *Session) start(view catalog.View, filled servers.Definition) error {
	command, err := launch.PrepareServer(view, os.Environ(), launch.ServerProgram{
		Package: view.ServerPackage(s.server), Command: append([]string{filled.Command}, filled.Args...),
		Values: s.programValues(), Env: filled.Env, Dir: filled.Dir,
	})
	if err == nil {
		s.Warnings = append(s.Warnings, command.Warnings...)
		command.Report = s.report
		s.process, err = command.Start()
	}
	if err == nil {
		return nil
	}
	// The error can name the program and the folder as they were filled in, so only the reason is kept.
	var number syscall.Errno
	reason := s.redact(err.Error())
	switch {
	case errors.Is(err, launch.ErrNotOnPath):
		reason = launch.ErrNotOnPath.Error()
	case errors.Is(err, launch.ErrSandbox):
		// Kept whole, also when it wraps an error of the system.
	case errors.As(err, &number):
		reason = number.Error()
	}
	return s.fail(NotReachable, "cannot be started as %q: %s", s.server.Definition.Command, reason)
}

// report puts into the log of the server what the sandbox keeps from its program. It can come at any time, so it does
// not go into Warnings, which the caller reads.
func (s *Session) report(text string) {
	problem := fmt.Errorf("the server %q: %s", s.server.Name, text)
	if s.link.events.Problem != nil {
		s.link.events.Problem(problem)
		return
	}
	fmt.Fprintln(os.Stderr, "beech: warning:", problem)
}

// helperHeaders runs the headersHelper of the definition. Nothing of its output is in an error.
func (s *Session) helperHeaders(ctx context.Context, view catalog.View, filled servers.Definition) (http.Header, error) {
	values := s.programValues()
	values["CLAUDE_CODE_MCP_SERVER_NAME"], values["CLAUDE_CODE_MCP_SERVER_URL"] = s.server.Declared, filled.URL
	command, err := launch.PrepareServer(view, os.Environ(), launch.ServerProgram{
		Package: view.ServerPackage(s.server), Command: []string{shell, "-c", filled.HeadersHelper}, Values: values,
	})
	if err != nil {
		return nil, err
	}
	command.Report = s.report
	output, err := command.Output(ctx, helperLimit)
	if err != nil {
		return nil, err
	}
	return parseHeaders(output)
}

// Tools are the tools that the filter of the definition lets through, as the server last listed them.
func (s *Session) Tools() []*mcp.Tool {
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.tools
}

// Ended reports that the connection cannot take another call.
func (s *Session) Ended() bool { return s.broken.Load() || s.process != nil && s.process.Exited(0) }

// allows applies "enabled_tools" and "disabled_tools". A disabled tool wins.
func (s *Session) allows(tool string) bool {
	definition := s.server.Definition
	return !slices.Contains(definition.DisabledTools, tool) &&
		(definition.EnabledTools == nil || slices.Contains(definition.EnabledTools, tool))
}

// Stderr is the end of standard error of a stdio server. It is for a person only.
func (s *Session) Stderr() string {
	if s.process == nil {
		return ""
	}
	return lastPart(s.redact(s.process.Stderr()))
}

// Close cancels the calls that run, and returns only when nothing of the server runs any more.
func (s *Session) Close() error {
	s.once.Do(func() { s.stopped = s.close() })
	return s.stopped
}

func (s *Session) close() (err error) {
	s.lock.Lock()
	s.closed = true
	s.lock.Unlock()
	s.end()
	// After the program and the client, which a write to a program that reads nothing holds.
	defer s.running.Wait()
	if s.web != nil {
		// A server that does not answer must not hold the end for long.
		timer := time.AfterFunc(closeLimit, s.web.end)
		defer timer.Stop()
		defer s.web.close()
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		if s.client != nil {
			// reason: its error can have the full URL, and there is nothing to lose when the session ends
			_ = s.client.Close()
		}
	}()
	if s.process != nil {
		// At the same time, so that a program that reads nothing cannot hold the client.
		err = s.process.Stop()
	}
	<-closed
	return err
}
