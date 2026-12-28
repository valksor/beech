// Package server is the MCP server that a client starts.
package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/buildinfo"
	"github.com/valksor/beech/internal/catalog"
	profiles "github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/lsp"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/upstream"
)

const (
	defaultLimit = 20
	maxLimit     = 100
)

// A test shortens this.
var watchInterval = 2 * time.Second

type searchInput struct {
	Query string `json:"query,omitempty" jsonschema:"words that must all be in the name, package or description"`
	Kind  string `json:"kind,omitempty" jsonschema:"skill, command, agent, tool, server, program, resource or prompt"`
	Limit int    `json:"limit,omitempty" jsonschema:"most matches to return: 20 by default, at most 100"`
}

type match struct {
	Name            string   `json:"name"`
	Kind            string   `json:"kind"`
	Description     string   `json:"description"`
	Package         string   `json:"package"`
	ArgumentHint    string   `json:"argument_hint,omitempty"`
	AllowedTools    []string `json:"allowed_tools,omitempty"`
	DisallowedTools []string `json:"disallowed_tools,omitempty"`
	CallWith        string   `json:"call_with,omitempty" jsonschema:"the Beech tool that calls this tool or program"`
	InputSchema     any      `json:"input_schema,omitempty"`
	Tools           *int     `json:"tools,omitempty" jsonschema:"number of tools of a server with a saved list"`
	Note            string   `json:"note,omitempty"`
}

type searchOutput struct {
	Matches  []match  `json:"matches"`
	Total    int      `json:"total" jsonschema:"number of matches, also those above the limit"`
	Problems []string `json:"problems,omitempty"`
}

type loadInput struct {
	Name      string `json:"name" jsonschema:"name as search returns it: <package>:<name>, <server>__<tool>, a server, a program, or <server>__ with the address of a resource or the name of a prompt"`
	Arguments string `json:"arguments,omitempty" jsonschema:"arguments of the command or skill, as a person types them, or those of a prompt of a server as a JSON object"`
	File      string `json:"file,omitempty" jsonschema:"one supporting file of the item, instead of its text"`
	Kind      string `json:"kind,omitempty" jsonschema:"skill, command, agent, tool, server, program, resource or prompt, if two have the name"`
}

type session struct {
	caller      catalog.Caller
	server      *mcp.Server
	description string
	prompts     map[string]prompt
	runListed   bool
	// lock is for resolve, which the watcher and the calls run.
	lock sync.Mutex
	// seen is what the listed tools and prompts were made from.
	seen files
	pool *upstream.Pool
	// languages are the running language servers, and lspListed is the listed tool as text. lock is for it.
	languages *lsp.Pool
	lspListed string
	// reading means that call_read is listed, and writers has the description of each write_<server> tool.
	reading bool
	writers map[string]string
	// directs are the tools of servers that are listed as tools of Beech, by their names. lock is for it.
	directs map[string]directTool
	// natives are the listed resources and prompts of servers. lock is for it.
	natives map[string]native
	// shown is for shownWrite: whether the client got a tool as a write in its last answer that had it.
	shown      sync.Mutex
	shownWrite map[string]bool
	// ending is done when the server ends, so that its programs get only a short time.
	ending context.Context
	// waits is for held and asks, the waiting calls and the questions of Beech by their state.
	waits sync.Mutex
	held  map[string]*held
	asks  map[string]*approval
}

type prompt struct {
	kind, description string
	// personOnly is listed only for a client in which only a person can start it.
	personOnly bool
}

// input tells when nothing more can be read, which means that the client is gone.
type input struct {
	io.ReadCloser
	gone func()
}

func (i input) Read(p []byte) (int, error) {
	n, err := i.ReadCloser.Read(p)
	if err != nil {
		i.gone()
	}
	return n, err
}

// Run serves the caller until the client or ctx ends, and returns after each program that it started has ended.
// It contacts nothing and waits for nothing at startup, and a broken file is a problem in the answers of the tools.
func Run(ctx context.Context, caller catalog.Caller, in io.ReadCloser, out io.WriteCloser) error {
	return run(ctx, caller, in, out, true)
}

// run is Run. follow also checks the followed sources, which a client with only one call must not wait for.
func run(ctx context.Context, caller catalog.Caller, in io.ReadCloser, out io.WriteCloser, follow bool) error {
	started := time.Now()
	ending, end := context.WithCancel(ctx)
	defer end()
	s := &session{
		caller: caller, prompts: map[string]prompt{}, held: map[string]*held{}, asks: map[string]*approval{},
		ending: ending, shownWrite: map[string]bool{},
	}
	// Read before the view, so that a change between the two is seen at the next look.
	s.seen = watched(caller)
	view := catalog.Resolve(caller)
	// A server that changed its tools changes the count in the catalog.
	// Standard error is the log of the client.
	problem := func(err error) { fmt.Fprintln(os.Stderr, "beech:", err) }
	s.pool = upstream.NewPool(upstream.Events{ListChanged: func() { s.look() }, Completed: s.completed, Problem: problem})
	s.languages = lsp.NewPool(problem)
	s.server = mcp.NewServer(&mcp.Implementation{Name: "beech", Version: buildinfo.Version}, &mcp.ServerOptions{
		Instructions: describe(view),
		// A server that starts with no prompts can get some later.
		Capabilities: &mcp.ServerCapabilities{
			Tools:   &mcp.ToolCapabilities{ListChanged: true},
			Prompts: &mcp.PromptCapabilities{ListChanged: true},
		},
	})
	mcp.AddTool(s.server, &mcp.Tool{
		Name: "load",
		Description: "Read a skill or command, the brief of an agent, a tool, a program, a server with its tools, or a " +
			"resource or prompt of a server, by a name from search. With file, read one supporting file of an item.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Meta:        alwaysLoad(),
	}, s.load)
	// Not in the direct form, where a client approves or limits single tools, and a program would go around that.
	if !caller.Direct {
		s.addExecute()
	}
	s.register(view)
	s.server.AddReceivingMiddleware(s.endCalls)
	s.server.AddReceivingMiddleware(s.personPrompts)
	if caller.Direct {
		s.server.AddReceivingMiddleware(s.recordShown)
	}
	var recording sync.WaitGroup
	if caller.Profile != "" {
		s.server.AddReceivingMiddleware(recordStart(caller.Profile, started, &recording))
	}

	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	ticker := time.NewTicker(watchInterval)
	var checking sync.WaitGroup
	if follow {
		checking.Go(func() { keepFollowed(ending, caller) })
	}
	go func() {
		defer close(done)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.watch()
			}
		}
	}()
	err := s.server.Run(ctx, &mcp.IOTransport{Reader: input{in, end}, Writer: out})
	cancel()
	end()
	<-done
	s.cancelHeld(func(*held) bool { return true })
	s.dropAsks()
	closing := errors.Join(s.pool.Close(), s.languages.Close())
	checking.Wait()
	recording.Wait()
	return errors.Join(err, closing)
}

// endCalls ends each call also when the server ends, so that a question to the client cannot hold the end.
func (s *session) endCalls(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
		if method != "tools/call" {
			return next(ctx, method, request)
		}
		ctx, stop := s.serving(ctx)
		defer stop()
		if call, ok := request.(*mcp.CallToolRequest); ok {
			// The hooks of the call share its servers.
			ctx = context.WithValue(ctx, toolsKey{}, hooks.Caller(HookTools{s.pool, modesOf(call)}.Call))
		}
		return next(ctx, method, request)
	}
}

// look resolves the caller and lists what it gets, so that a call also follows a change at once.
func (s *session) look() catalog.View {
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.resolve()
}

// watch looks if something changed since the last look. A call also looks, so what it saw counts too: else a change
// that is taken back before the next tick would leave the lists of the call.
func (s *session) watch() {
	s.lock.Lock()
	defer s.lock.Unlock()
	if watched(s.caller) != s.seen {
		s.resolve()
	}
}

// resolve needs the lock.
func (s *session) resolve() catalog.View {
	s.seen = watched(s.caller) // before the view, as in Run
	view := catalog.Resolve(s.caller)
	s.register(view)
	return view
}

// recordStart keeps the start of a profile once, when a client has connected, and delays no answer.
func recordStart(profile string, started time.Time, recording *sync.WaitGroup) mcp.Middleware {
	var once sync.Once
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
			result, err := next(ctx, method, request)
			// Both protocols of MCP know the client after the first request that succeeds.
			client, ok := request.GetSession().(*mcp.ServerSession)
			if err != nil || !ok || client.InitializeParams() == nil {
				return result, err
			}
			once.Do(func() {
				start := profiles.Start{Time: started}
				if info := client.InitializeParams().ClientInfo; info != nil {
					start.Client, start.Version = info.Name, info.Version
				}
				recording.Go(func() {
					// reason: the server works without the record, and a read-only home cannot have it
					_ = profiles.Record(profile, start)
				})
			})
			return result, err
		}
	}
}

// alwaysLoad keeps Claude Code from hiding the tool behind its own tool search.
func alwaysLoad() mcp.Meta { return mcp.Meta{"anthropic/alwaysLoad": true} }

type files struct {
	location        scope.Location
	config, sources string
	// lists is when a list of a server was saved.
	lists time.Time
	// session is the file of the session of a host.
	session string
}

// watched is what can change the catalog: the two files, and the worktree link of the directory.
func watched(caller catalog.Caller) files {
	var result files
	if caller.DirErr == nil {
		// reason: a directory that cannot be resolved has no location, and the catalog reports why
		result.location, _ = scope.Locate(caller.Dir)
	}
	home, err := store.Open()
	if err != nil {
		return result
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(home.Dir(), name))
		if err != nil {
			return err.Error()
		}
		return string(data)
	}
	result.config, result.sources = read("config.json"), read("state.json")
	// Not Session, which would count as a use of the handle.
	if caller.SessionFile != "" {
		// reason: the catalog reports a session that cannot be read
		data, _ := os.ReadFile(caller.SessionFile)
		result.session = string(data)
	}
	// reason: without the folder no list is saved
	if info, err := os.Stat(upstream.ListFolder(home.Dir())); err == nil {
		result.lists = info.ModTime()
	}
	return result
}

// register changes the tools and the prompts only when they differ, because each change tells the client.
func (s *session) register(view catalog.View) {
	// Both are made before the first change, so that the client gets one notification for all of them.
	description := describe(view)
	var directs map[string]directTool
	if view.Direct {
		directs = directTools(view)
	}
	s.registerCalls(view, directs)
	if listed := s.caller.RunTool && view.MayRun(); listed != s.runListed {
		s.runListed = listed
		if listed {
			// No read-only mark, so that the client asks as for each tool that writes.
			mcp.AddTool(s.server, &mcp.Tool{Name: "run", Description: runDescription}, s.run)
		} else {
			s.server.RemoveTools("run")
		}
	}
	s.registerLSP(view)
	if description != s.description {
		s.description = description
		mcp.AddTool(s.server, &mcp.Tool{
			Name:        "search",
			Description: description,
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
			Meta:        alwaysLoad(),
		}, s.search)
	}
	s.registerNatives(view)
	next := prompts(view, s.caller.Profile)
	gone := slices.DeleteFunc(slices.Collect(maps.Keys(s.prompts)), func(name string) bool {
		_, ok := next[name]
		return ok
	})
	if len(gone) > 0 {
		s.server.RemovePrompts(gone...)
	}
	for name, added := range next {
		if s.prompts[name] != added {
			s.addPrompt(name, added)
		}
	}
	s.prompts = next
}

// promptWords is how many typed words a prompt accepts. Claude Code splits what a person types into words,
// gives one to each declared argument, and drops the rest.
// shortcut: a longer text loses its end here, but the model also sees the whole typed text. Raise it if that is not enough.
const promptWords = 20

func promptArguments() []*mcp.PromptArgument {
	result := []*mcp.PromptArgument{{Name: "arguments", Description: "all arguments, or the first word"}}
	// Short names, because Claude Code lists them all in its menu.
	for i := 2; i <= promptWords; i++ {
		result = append(result, &mcp.PromptArgument{Name: strconv.Itoa(i), Description: "one more word"})
	}
	return result
}

// typedText joins the words again.
func typedText(values map[string]string) string {
	var words []string
	for _, argument := range promptArguments() {
		if value, ok := values[argument.Name]; ok {
			words = append(words, value)
		}
	}
	return catalog.JoinArguments(words)
}

func (s *session) search(_ context.Context, _ *mcp.CallToolRequest, in searchInput) (
	*mcp.CallToolResult, searchOutput, error,
) {
	view := s.look()
	out := searchOutput{Matches: []match{}, Problems: view.Problems}
	if err := checkKind(in.Kind, otherKinds...); err != nil {
		return nil, out, withProblems(err, view)
	}
	words := strings.Fields(strings.ToLower(in.Query))
	contains := func(texts ...string) bool {
		all := strings.ToLower(strings.Join(texts, "\n"))
		return !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(all, word) })
	}
	var byName, others []match
	for _, item := range view.Items {
		if !item.Offered() || (in.Kind != "" && item.Info.Kind != in.Kind) ||
			!contains(item.Name, item.PackageName(), item.Info.Description) {
			continue
		}
		found := match{
			Name: item.Name, Kind: item.Info.Kind, Description: item.Info.Description, Package: item.PackageName(),
			ArgumentHint: item.Info.ArgumentHint,
			AllowedTools: item.Info.AllowedTools, DisallowedTools: item.Info.DisallowedTools,
		}
		if contains(item.Name) {
			byName = append(byName, found)
		} else {
			others = append(others, found)
		}
	}
	// The order is: items, tools, servers, resources and prompts, programs.
	more := searchServers(view, in.Kind, contains)
	out.Problems = append(out.Problems, more.problems...)
	var programs []match
	if in.Kind == "" || in.Kind == kindProgram {
		programs = programMatches(view, contains)
	}
	all := slices.Concat(byName, others, more.tools, more.servers, more.contents, programs)
	limit := in.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	out.Total = len(all)
	out.Matches = append(out.Matches, all[:min(limit, maxLimit, len(all))]...)
	more.showSchemas(out.Matches)
	return nil, out, nil
}

func (s *session) load(ctx context.Context, request *mcp.CallToolRequest, in loadInput) (*mcp.CallToolResult, any, error) {
	ctx, request, refused := s.answeredAsk(ctx, request)
	if refused != nil {
		return refused, nil, nil
	}
	view := s.look()
	if want, ok, err := wanted(view, in); ok {
		if err != nil {
			return answered(view, nil, err), nil, nil
		}
		return s.loadContent(ctx, view, request, want), nil, nil
	}
	text, item, err := s.read(ctx, view, modesOf(request), in)
	// The read can have saved the lists of a server, and what they have is listed before the answer.
	if item == nil {
		s.look()
	}
	return s.loaded(ctx, view, request, in, text, item, err), nil, nil
}

// read is the text of a tool, a server or a program, or the item that the name means. For one name, they win in this
// order: item, server, program.
func (s *session) read(ctx context.Context, view catalog.View, modes upstream.Modes, in loadInput) (
	text string, item *catalog.Item, err error,
) {
	if err := checkKind(in.Kind, otherKinds...); err != nil {
		return "", nil, err
	}
	switch in.Kind {
	case kindProgram:
		if program, ok := view.Program(in.Name); ok {
			text, err = loadProgram(ctx, view, program, in)
			return text, nil, err
		}
		return "", nil, view.Unavailable(in.Name)
	case kindTool:
		text, err = s.loadTool(ctx, view, modes, in)
		return text, nil, err
	case kindServer:
		server, ok := offeredByName(view, in.Name)
		if !ok {
			return "", nil, view.Unavailable(in.Name)
		}
		text, err = s.loadServer(ctx, view, server, modes, in)
		return text, nil, err
	}
	found, err := view.Find(in.Name, in.Kind)
	switch {
	case err == nil:
		return "", &found, nil
	case in.Kind == "":
		text, err = s.readOther(ctx, view, modes, in, err)
	}
	return text, nil, err
}

// readOther is for a name without a kind that is no item. notFound is the answer if it is nothing else either.
func (s *session) readOther(
	ctx context.Context, view catalog.View, modes upstream.Modes, in loadInput, notFound error,
) (string, error) {
	if server, ok := offeredByName(view, in.Name); ok {
		return s.loadServer(ctx, view, server, modes, in)
	}
	if program, ok := view.Program(in.Name); ok {
		return loadProgram(ctx, view, program, in)
	}
	if len(targets(offered(view), in.Name)) > 0 {
		return s.loadTool(ctx, view, modes, in)
	}
	return "", notFound
}

// otherKinds are what search and load know besides the items.
var otherKinds = []string{kindTool, kindServer, kindProgram, kindResource, kindPrompt}

// checkKind accepts the kinds of items, and the further ones that are given.
func checkKind(kind string, more ...string) error {
	kinds := append([]string{"skill", "command", "agent"}, more...)
	if kind == "" || slices.Contains(kinds, kind) {
		return nil
	}
	last := len(kinds) - 1
	return fmt.Errorf("%q is not a kind: use %s or %s", kind, strings.Join(kinds[:last], ", "), kinds[last])
}

func problemText(view catalog.View) string {
	return "Problems of Beech:\n- " + strings.Join(view.Problems, "\n- ")
}

func withProblems(err error, view catalog.View) error {
	if len(view.Problems) == 0 {
		return err
	}
	return errors.Join(err, errors.New(problemText(view)))
}
