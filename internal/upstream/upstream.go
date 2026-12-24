// Package upstream connects to MCP servers, and no error of it has a stored value or a filled-in text.
package upstream

import (
	"context"
	"errors"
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

	server  catalog.Server
	home    string
	stored  map[string]string
	expires map[string]string // by variable, only for the values that have a date

	lock  sync.Mutex
	tools []*mcp.Tool
	// broken means that a request found the connection lost.
	broken atomic.Bool

	client  *mcp.ClientSession
	process *launch.Process
	web     *web

	once    sync.Once
	stopped error
}

// Connect checks no rule and no role, because "server check" in a terminal needs none.
func Connect(ctx context.Context, view catalog.View, server catalog.Server) (*Session, error) {
	s := &Session{server: server}
	definition := server.Definition
	switch {
	case server.Broken != "":
		return nil, s.fail(Failed, "is broken: %s", server.Broken)
	case definition.Transport == servers.SSE:
		return nil, s.fail(Failed, "uses SSE, which is not supported yet")
	}
	home, err := store.Open()
	if err != nil {
		return nil, err
	}
	s.home = home.Dir()
	if err := s.readValues(ctx, view, home); err != nil {
		return nil, s.fail(CredentialMissing, "has stored values that cannot be read: %v", err)
	}
	has := func(name string) bool {
		_, ok := s.stored[name]
		return ok
	}
	if missing := definition.Missing(has); len(missing) > 0 {
		return nil, MissingError(server, missing)
	}
	filled, err := definition.Fill(server.Folders, func(name string) (string, bool) {
		value, ok := s.stored[name]
		return value, ok
	})
	if err != nil {
		return nil, s.fail(Failed, "cannot be used: %v", err)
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
	}
	return s, nil
}

func (s *Session) startupLimit() time.Duration {
	if limit := s.server.Definition.StartupTimeout; limit > 0 {
		return limit
	}
	return defaultStartup
}

// readValues reads the stored values of the server, and their dates.
func (s *Session) readValues(ctx context.Context, view catalog.View, home store.Store) error {
	// reason: the view has reported a broken file, and the last valid copy applies here too
	settings, _ := config.Load(view.Home)
	values := secrets.Open(home, settings.SecretStore)
	binding := bindingOf(s.server)
	var err error
	if s.stored, err = values.Values(ctx, binding); err != nil {
		return err
	}
	entries, err := values.Entries()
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
		transport = &mcp.IOTransport{Reader: io.NopCloser(s.process.Stdout), Writer: s.process.Stdin}
	} else {
		s.web = newWeb(filled.Headers)
		if filled.HeadersHelper != "" {
			s.web.helper = func(ctx context.Context) (http.Header, error) { return s.helperHeaders(ctx, view, filled) }
			if err := s.web.refresh(ctx); err != nil {
				return s.fail(Failed, "got no headers from its headersHelper: %s", s.redact(err.Error()))
			}
		}
		// Until the tools are read, the end of the startup time also ends each request.
		stop := context.AfterFunc(ctx, s.web.end)
		defer stop()
		transport = &mcp.StreamableClientTransport{
			Endpoint: filled.URL, HTTPClient: &http.Client{Transport: s.web, CheckRedirect: s.web.redirect},
			MaxRetries: 1, DisableStandaloneSSE: true,
		}
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "beech", Version: "0"},
		&mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}})
	client.AddSendingMiddleware(noCache)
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

// noCache takes the time to live from each tool list, so that the SDK never answers a list from its cache.
func noCache(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, request)
		if list, ok := result.(*mcp.ListToolsResult); ok && list != nil {
			list.TTLMs = 0
		}
		return result, err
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
	tools, err := s.redactTools(tools)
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
	limited, cancel := context.WithTimeout(ctx, limit)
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
		Values: s.stored, Env: filled.Env, Dir: filled.Dir,
	})
	if err == nil {
		s.Warnings = append(s.Warnings, command.Warnings...)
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
	case errors.As(err, &number):
		reason = number.Error()
	}
	return s.fail(NotReachable, "cannot be started as %q: %s", s.server.Definition.Command, reason)
}

// helperHeaders runs the headersHelper of the definition. Nothing of its output is in an error.
func (s *Session) helperHeaders(ctx context.Context, view catalog.View, filled servers.Definition) (http.Header, error) {
	values := maps.Clone(s.stored)
	if values == nil {
		values = map[string]string{}
	}
	values["CLAUDE_CODE_MCP_SERVER_NAME"], values["CLAUDE_CODE_MCP_SERVER_URL"] = s.server.Declared, filled.URL
	command, err := launch.PrepareServer(view, os.Environ(), launch.ServerProgram{
		Package: view.ServerPackage(s.server), Command: []string{shell, "-c", filled.HeadersHelper}, Values: values,
	})
	if err != nil {
		return nil, err
	}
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

// Call calls one tool.
func (s *Session) Call(ctx context.Context, tool string, arguments any) (*mcp.CallToolResult, error) {
	if !s.allows(tool) {
		return nil, s.fail(Filtered, "does not offer the tool %q: its definition leaves it out", tool)
	}
	limited, limit := ctx, s.server.Definition.ToolTimeout
	if limit > 0 {
		var cancel context.CancelFunc
		limited, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	seen := &probe{}
	result, err := s.client.CallTool(context.WithValue(limited, probeKey{}, seen),
		&mcp.CallToolParams{Name: tool, Arguments: arguments})
	if err != nil {
		return nil, s.lost(ctx, limited, limit, seen, err, seen.unreceived())
	}
	return result, nil
}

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

// Close returns only when nothing of the server runs any more.
func (s *Session) Close() error {
	s.once.Do(func() { s.stopped = s.close() })
	return s.stopped
}

func (s *Session) close() (err error) {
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
