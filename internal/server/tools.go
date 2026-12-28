package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/upstream"
)

const (
	callRead    = "call_read"
	writePrefix = "write_"
)

// toolName is the name that search gives a tool.
func toolName(server catalog.Server, tool string) string { return server.Name + "__" + tool }

func offered(view catalog.View) []catalog.Server {
	return slices.DeleteFunc(slices.Clone(view.Servers), func(s catalog.Server) bool { return !s.Offered() })
}

func offeredByName(view catalog.View, name string) (catalog.Server, bool) {
	found := offered(view)
	if i := slices.IndexFunc(found, func(s catalog.Server) bool { return s.Name == name }); i >= 0 {
		return found[i], true
	}
	return catalog.Server{}, false
}

// target is one server that a name can mean, and the name of the tool there.
type target struct {
	server catalog.Server
	tool   string
}

// targets reads the name that Claude gives a tool of a server, or else "<server>__<tool>".
func targets(servers []catalog.Server, name string) []target {
	var found []target
	for _, s := range servers {
		if tool, ok := strings.CutPrefix(name, s.ClaudePrefix()); ok && tool != "" {
			found = append(found, target{s, tool})
		}
	}
	if len(found) > 0 {
		return found
	}
	// A public name has no "__" and does not end with "_", so the first "__" ends it.
	server, tool, ok := strings.Cut(name, "__")
	if i := slices.IndexFunc(servers, func(s catalog.Server) bool { return s.Name == server }); ok && tool != "" && i >= 0 {
		return []target{{servers[i], tool}}
	}
	return nil
}

func oneTarget(view catalog.View, name string) (target, error) {
	found := targets(offered(view), name)
	switch len(found) {
	case 0:
		return target{}, view.Unavailable(name)
	case 1:
		return found[0], nil
	}
	var names []string
	for _, t := range found {
		names = append(names, toolName(t.server, t.tool))
	}
	return target{}, fmt.Errorf("%q fits more than one server. Give one of these names: %s", name, strings.Join(names, ", "))
}

// pick tries each name as it is before Claude's replacement, so that an exact name always wins.
func pick(tools []*mcp.Tool, names ...string) []*mcp.Tool {
	for _, name := range names {
		if i := slices.IndexFunc(tools, func(t *mcp.Tool) bool { return t.Name == name }); i >= 0 {
			return tools[i : i+1]
		}
	}
	for _, name := range names {
		var found []*mcp.Tool
		for _, tool := range tools {
			if catalog.ClaudeWord(tool.Name) == catalog.ClaudeWord(name) {
				found = append(found, tool)
			}
		}
		if len(found) > 0 {
			return found
		}
	}
	return nil
}

// one is the tool that pick found. given is what the caller asked for.
func one(view catalog.View, server catalog.Server, found []*mcp.Tool, given string) (*mcp.Tool, error) {
	switch len(found) {
	case 0:
		return nil, view.Unavailable(given)
	case 1:
		return found[0], nil
	}
	var names []string
	for _, tool := range found {
		names = append(names, toolName(server, tool.Name))
	}
	return nil, fmt.Errorf("%q fits more than one tool. Give one of these names: %s", given, strings.Join(names, ", "))
}

// marked are the tools whose read-only mark counts: approved by a person, and still set by the server.
func marked(view catalog.View, server catalog.Server, tools []*mcp.Tool) []string {
	// reason: the view has reported a broken file, and the last valid copy applies here too
	settings, _ := config.Load(view.Home)
	counted, _, _ := upstream.Marks(tools, settings.Approved(server.Ref(), server.Source))
	return counted
}

// visible are the tools that the caller can know about: a role that may not write sees only the read-only ones, and a
// session can turn off each one.
func visible(view catalog.View, server catalog.Server, tools []*mcp.Tool, readOnly []string) []*mcp.Tool {
	tools = turnedOn(view, server, tools)
	if view.Write {
		return tools
	}
	return slices.DeleteFunc(slices.Clone(tools), func(t *mcp.Tool) bool { return !slices.Contains(readOnly, t.Name) })
}

// turnedOn are the tools that the session does not turn off.
func turnedOn(view catalog.View, server catalog.Server, tools []*mcp.Tool) []*mcp.Tool {
	return slices.DeleteFunc(slices.Clone(tools), func(t *mcp.Tool) bool { return view.ToolOff(server, t.Name) })
}

// callWith is the Beech tool that calls the tool.
func callWith(server catalog.Server, tool string, readOnly []string) string {
	if slices.Contains(readOnly, tool) {
		return callRead
	}
	return writePrefix + server.Name
}

// serving ends ctx also when the client is gone, so that no call keeps the server from its end.
func (s *session) serving(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.ending, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

// on runs do with the connection to a server. A request that the server did not get is sent once more.
func on(ctx context.Context, pool *upstream.Pool, view catalog.View, server catalog.Server, modes upstream.Modes,
	do func(*upstream.Session) error,
) error {
	for attempt := 0; ; attempt++ {
		connection, release, err := pool.Use(ctx, view, server, modes)
		if err != nil {
			return err
		}
		err = do(connection)
		release()
		if attempt > 0 || !upstream.Gone(err) {
			return err
		}
	}
}

// located adds the directory and the role to an error of a server.
func located(err error, view catalog.View) error {
	var failed *upstream.Error
	if errors.As(err, &failed) {
		return fmt.Errorf("%w (asked %s)", err, view.Where())
	}
	return err
}

var callSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"tool":      map[string]any{"type": "string", "description": "name of the tool, as search returns it"},
		"arguments": map[string]any{"type": "object", "description": "arguments of the tool"},
	},
	"required":             []string{"tool"},
	"additionalProperties": false,
}

var errNoObject = errors.New(`"arguments" must be an object`)

func isObject(arguments json.RawMessage) bool { return len(arguments) > 0 && arguments[0] == '{' }

// readCall keeps the arguments of the tool as they came.
func readCall(raw json.RawMessage) (tool string, arguments json.RawMessage, err error) {
	var fields map[string]json.RawMessage
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &fields); err != nil {
			return "", nil, fmt.Errorf("the input is not an object: %w", err)
		}
	}
	if err := json.Unmarshal(fields["tool"], &tool); err != nil || tool == "" {
		return "", nil, errors.New(`"tool" must be the name of a tool`)
	}
	arguments, given := fields["arguments"]
	switch {
	case !given:
		arguments = json.RawMessage("{}")
	case !isObject(arguments):
		return "", nil, errNoObject
	}
	delete(fields, "tool")
	delete(fields, "arguments")
	if len(fields) > 0 {
		return "", nil, fmt.Errorf(`the input has only "tool" and "arguments", not %q`, slices.Sorted(maps.Keys(fields)))
	}
	return tool, arguments, nil
}

// answered gives the result of the server as it is, or the error of Beech.
func answered(view catalog.View, result *mcp.CallToolResult, err error) *mcp.CallToolResult {
	if err != nil {
		failed := &mcp.CallToolResult{}
		failed.SetError(withProblems(located(err, view), view))
		markLogin(failed, err)
		return failed
	}
	// The name of the server in the result would name the wrong one: the client talks to Beech.
	meta := maps.Clone(result.Meta)
	delete(meta, mcp.MetaKeyServerInfo)
	return &mcp.CallToolResult{
		Meta: meta, Content: result.Content, StructuredContent: result.StructuredContent, IsError: result.IsError,
		InputRequests: result.InputRequests, RequestState: result.RequestState,
	}
}

// markLogin tells a host which login a failed call needs.
func markLogin(result *mcp.CallToolResult, err error) {
	var failed *upstream.Error
	if errors.As(err, &failed) && failed.Kind == upstream.LoginNeeded {
		result.Meta = mcp.Meta{"beech/error": map[string]any{
			"code": "login_needed", "server": failed.Server, "login": failed.Name,
		}}
	}
}

// readDispatch reads a call of call_read or write_<server>, which names the tool in its input.
func (s *session) readDispatch(request *mcp.CallToolRequest) (*invocation, error) {
	name, arguments, err := readCall(request.Params.Arguments)
	if err != nil {
		return nil, err
	}
	return s.readInvocation(request, name, arguments)
}

func (s *session) callRead(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ctx, request, refused := s.answeredAsk(ctx, request)
	if refused != nil {
		return refused, nil
	}
	// Before the look, which cancels the waiting calls of what is gone, so that the gates say why.
	in, err := s.readDispatch(request)
	view := s.look()
	if err != nil {
		return answered(view, nil, err), nil
	}
	defer in.drop()
	// The name of a tool of a server has "__", so it is never that of a program.
	if program, ok := view.Program(in.name); ok {
		return s.runDeclared(ctx, view, request, program, in.arguments), nil
	}
	found, err := oneTarget(view, in.name)
	if err != nil {
		return answered(view, nil, err), nil
	}
	listed := func(connection *upstream.Session) ([]*mcp.Tool, error) { return in.tools(ctx, connection) }
	return s.perform(ctx, view, found.server, in, listed, func(tools []*mcp.Tool) (*mcp.Tool, error) {
		readOnly := marked(view, found.server, tools)
		tool, err := one(view, found.server, pick(visible(view, found.server, tools, readOnly), found.tool), in.name)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(readOnly, tool.Name) {
			return nil, notReadOnly(view, found.server, tool, in.name)
		}
		return tool, nil
	}), nil
}

// perform sends the call to the tool that choose picks of the tools that list gives, as each form of a call does. The
// hooks run around it.
func (s *session) perform(ctx context.Context, view catalog.View, server catalog.Server, in *invocation,
	list func(*upstream.Session) ([]*mcp.Tool, error), choose func([]*mcp.Tool) (*mcp.Tool, error),
) *mcp.CallToolResult {
	denied := in.guardSaved(ctx, view, server, choose)
	if denied != nil {
		return denied
	}
	var result *mcp.CallToolResult
	err := on(ctx, s.pool, view, server, modesOf(in.request), func(connection *upstream.Session) error {
		tools, err := list(connection)
		if err != nil {
			return err
		}
		tool, err := choose(tools)
		if err != nil {
			return err
		}
		if denied = in.guard(ctx, view, server, tool); denied != nil {
			return errDenied
		}
		record(ctx, view, server.Ref()+"/"+tool.Name)
		in.around.typed = view.Direct && outputSchema(tool) != nil
		result, err = s.send(ctx, connection, server, tool.Name, in)
		return err
	})
	if denied != nil {
		return denied
	}
	return in.ended(ctx, answered(view, result, err))
}

func notReadOnly(view catalog.View, server catalog.Server, tool *mcp.Tool, name string) error {
	var approve string
	if tool.Annotations != nil && tool.Annotations.ReadOnlyHint {
		approve = ". It marks itself as read-only, and a person can approve that in a terminal with: " +
			"beech server approve " + server.Name
	}
	return fmt.Errorf("%q is not a read-only tool: call it with %s%s%s (asked %s)",
		name, writePrefix, server.Name, approve, view.Where())
}

func (s *session) write(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ctx, request, refused := s.answeredAsk(ctx, request)
	if refused != nil {
		return refused, nil
	}
	in, err := s.readDispatch(request)
	view := s.look()
	if err != nil {
		return answered(view, nil, err), nil
	}
	defer in.drop()
	server, ok := offeredByName(view, strings.TrimPrefix(request.Params.Name, writePrefix))
	if !ok || !view.Write {
		return answered(view, nil, view.Unavailable(in.name)), nil
	}
	var names []string
	for _, t := range targets([]catalog.Server{server}, in.name) {
		names = append(names, t.tool)
	}
	names = append(names, in.name) // the bare name
	listed := func(connection *upstream.Session) ([]*mcp.Tool, error) {
		tools := connection.Tools()
		if slices.ContainsFunc(tools, func(t *mcp.Tool) bool { return t.Name == names[0] }) {
			return tools, nil
		}
		return in.tools(ctx, connection)
	}
	return s.perform(ctx, view, server, in, listed, func(tools []*mcp.Tool) (*mcp.Tool, error) {
		return one(view, server, pick(turnedOn(view, server, tools), names...), in.name)
	}), nil
}

// writeDescription is the description of the tool that writes with a server.
func writeDescription(server catalog.Server) string {
	from := "of the package " + server.PackageName()
	if server.Own() {
		from = server.Of()
	}
	return fmt.Sprintf("Run a tool of the MCP server %s %s that can change something. Find its tools with search.",
		server.Name, from)
}

// registerCalls lists the tools that call those of servers: the direct ones, or else call_read and one write_<server>
// tool for each server that the caller can call.
func (s *session) registerCalls(view catalog.View, directs map[string]directTool) {
	var refs []string
	writers := map[string]string{}
	for _, server := range offered(view) {
		refs = append(refs, server.Ref())
		if view.Write {
			writers[writePrefix+server.Name] = writeDescription(server)
		}
	}
	s.pool.Keep(refs)
	if view.Direct {
		s.registerDirect(directs)
		return
	}
	s.cancelHeld(func(waiting *held) bool {
		_, writes := writers[waiting.via]
		return !slices.Contains(refs, waiting.target.Server) || waiting.via != callRead && !writes
	})
	s.listCallRead(len(refs) > 0 || len(offeredPrograms(view)) > 0)
	for name := range s.writers {
		if _, ok := writers[name]; !ok {
			s.server.RemoveTools(name)
		}
	}
	for name, description := range writers {
		if s.writers[name] != description {
			// No read-only mark and not always loaded, so that the client asks and shows the server.
			s.server.AddTool(&mcp.Tool{Name: name, Description: description, InputSchema: callSchema}, s.write)
		}
	}
	s.writers = writers
}

// listCallRead adds or removes call_read when that changes.
func (s *session) listCallRead(listed bool) {
	if listed == s.reading {
		return
	}
	s.reading = listed
	if !listed {
		s.server.RemoveTools(callRead)
		return
	}
	s.server.AddTool(&mcp.Tool{
		Name: callRead,
		Description: "Run a read-only tool of an MCP server, or a program that a person declared as read-only. " +
			"Find them with search, and give the name <server>__<tool> or program_<name> with the arguments.",
		InputSchema: callSchema,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Meta:        alwaysLoad(),
	}, s.callRead)
}
