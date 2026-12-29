package server

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/upstream"
)

const (
	// maxDirectName keeps "mcp__beech__<name>" at the 64 characters that some model APIs allow.
	maxDirectName = 52
	nameHash      = 8
)

// directName is the name of a tool of a server as a tool of Beech. It depends only on the two names.
func directName(server catalog.Server, tool string) string {
	plain := toolName(server, tool)
	if len(plain) <= maxDirectName && catalog.ClaudeWord(plain) == plain {
		return plain
	}
	sum := sha256.Sum256([]byte(tool))
	end := "_" + hex.EncodeToString(sum[:])[:nameHash]
	start := toolName(server, catalog.ClaudeWord(tool))
	return start[:min(len(start), maxDirectName-len(end))] + end
}

// directForm is what a tool of a server is as a tool of Beech. left says why it is none.
type directForm struct{ name, left string }

// directForms gives each tool its form, by the name of the tool.
func directForms(server catalog.Server, tools []*mcp.Tool) map[string]directForm {
	// A name that is the one of its tool wins over a short form, so those tools come first.
	rank := func(tool *mcp.Tool) int {
		if directName(server, tool.Name) == toolName(server, tool.Name) {
			return 0
		}
		return 1
	}
	ordered := slices.SortedFunc(slices.Values(tools), func(a, b *mcp.Tool) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.Name, b.Name))
	})
	forms, holders := map[string]directForm{}, map[string]string{}
	for _, tool := range ordered {
		name := directName(server, tool.Name)
		holder, taken := holders[name]
		switch reason := unservable(tool); {
		case reason != "":
			forms[tool.Name] = directForm{name, reason}
		case taken && holder != tool.Name: // a server can list one tool twice
			forms[tool.Name] = directForm{toolName(server, tool.Name), fmt.Sprintf("the tool %q has the name %s", holder, name)}
		default:
			holders[name] = tool.Name
			forms[tool.Name] = directForm{name: name}
		}
	}
	// A tool that is left out must not show the name of a listed one.
	for tool, form := range forms {
		if holder, taken := holders[form.name]; taken && holder != tool {
			forms[tool] = directForm{toolName(server, tool), form.left}
		}
	}
	return forms
}

// unservable says why Beech cannot list the tool, or nothing. The SDK panics for a tool that it cannot serve, and a
// server that no client has shows that.
func unservable(tool *mcp.Tool) (reason string) {
	defer func() {
		if found := recover(); found != nil {
			_, reason, _ = strings.Cut(fmt.Sprint(found), ": ")
		}
	}()
	trial := mcp.NewServer(&mcp.Implementation{Name: "beech", Version: "0"}, nil)
	trial.AddTool(&mcp.Tool{Name: "t", InputSchema: tool.InputSchema}, nil)
	return ""
}

// outputSchema is the one of the tool, or nothing if it is not for an object: a client can refuse the whole list for
// such a one, and the tool works without it.
func outputSchema(tool *mcp.Tool) any {
	if schema, ok := tool.OutputSchema.(map[string]any); ok && schema["type"] == "object" {
		return schema
	}
	return nil
}

// directTool is one tool of Beech that is a tool of a server, or a declared program.
type directTool struct {
	server, tool string // the reference of the server, and the name of the tool there; empty for a program
	listed       *mcp.Tool
	// form is the listed tool as JSON, which shows a change.
	form string
}

// addDirect keeps the tool under its name.
func addDirect(result map[string]directTool, server, tool string, listed *mcp.Tool) {
	data, err := json.Marshal(listed)
	if err != nil {
		return // reason: unservable has written the schemas already, and those of programs are plain
	}
	result[listed.Name] = directTool{server: server, tool: tool, listed: listed, form: string(data)}
}

// directTools are the declared programs and the tools of the saved lists that the caller can know about, by their
// names in Beech.
func directTools(view catalog.View) map[string]directTool {
	result := map[string]directTool{}
	for _, program := range offeredPrograms(view) {
		addDirect(result, "", "", &mcp.Tool{
			Name: program.Tool(), Description: programDescription(program), InputSchema: programSchema(program),
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		})
	}
	for _, server := range offered(view) {
		// reason: search reports a list that cannot be read
		tools, readOnly, _, _ := savedTools(view, server)
		forms := directForms(server, tools)
		for _, tool := range tools {
			form := forms[tool.Name]
			if form.left != "" {
				continue
			}
			listed := &mcp.Tool{
				Name: form.name, Title: tool.Title, Description: tool.Description,
				InputSchema: tool.InputSchema, OutputSchema: outputSchema(tool),
				// No other hint: one of a server that nobody approved can make a client skip its question to the person.
				Annotations: &mcp.ToolAnnotations{},
			}
			if slices.Contains(readOnly, tool.Name) {
				listed.Annotations = tool.Annotations
			}
			addDirect(result, server.Ref(), tool.Name, listed)
		}
	}
	return result
}

// registerDirect changes only the tools that differ, and cancels the waiting calls of those that go. It needs the lock.
func (s *session) registerDirect(next map[string]directTool) {
	s.cancelHeld(func(waiting *held) bool {
		_, listed := next[waiting.via]
		return !listed
	})
	for name := range s.directs {
		if _, ok := next[name]; !ok {
			s.server.RemoveTools(name)
		}
	}
	for name, added := range next {
		if s.directs[name].form != added.form {
			s.server.AddTool(added.listed, s.callDirect)
		}
	}
	s.directs = next
}

func (s *session) lookDirect(name string) (catalog.View, directTool, bool) {
	s.lock.Lock()
	defer s.lock.Unlock()
	view := s.resolve()
	found, ok := s.directs[name]
	return view, found, ok
}

// announce tells the client to fetch its tool list, also when the list is as it was.
func (s *session) announce(name string) {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.resolve() // the list that the call read can have another mark
	if found, ok := s.directs[name]; ok {
		s.server.AddTool(found.listed, s.callDirect)
	}
}

// recordShown keeps from each answer to tools/list which tools the client got as writes. A person can take a mark
// back at any time, and a client that got it does not ask.
func (s *session) recordShown(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, request)
		if list, ok := result.(*mcp.ListToolsResult); ok && err == nil {
			s.shown.Lock()
			defer s.shown.Unlock()
			for _, tool := range list.Tools {
				s.shownWrite[tool.Name] = tool.Annotations == nil || !tool.Annotations.ReadOnlyHint
			}
		}
		return result, err
	}
}

// staleMark is the error for a tool that the client has as read-only, and that is not any more.
func staleMark(view catalog.View, name string) error {
	return fmt.Errorf("%q can change something now: fetch the tool list of Beech again, then call it. "+
		"If your client does not fetch it, start the client again (asked %s)", name, view.Where())
}

func (s *session) gotAsWrite(name string) bool {
	s.shown.Lock()
	defer s.shown.Unlock()
	return s.shownWrite[name]
}

// readDirect reads a call of a direct tool, whose input is the arguments of the tool.
func (s *session) readDirect(request *mcp.CallToolRequest) (*invocation, error) {
	arguments := request.Params.Arguments
	switch {
	case len(arguments) == 0 || string(arguments) == "null":
		arguments = json.RawMessage("{}")
	case !isObject(arguments):
		return nil, errNoObject
	}
	return s.readInvocation(request, request.Params.Name, arguments)
}

func (s *session) callDirect(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ctx, request, refused := s.answeredAsk(ctx, request)
	if refused != nil {
		return refused, nil
	}
	name := request.Params.Name
	// Before the look, as in callRead.
	in, err := s.readDirect(request)
	view, direct, listed := s.lookDirect(name)
	if err != nil {
		return answered(view, nil, err), nil
	}
	defer in.drop()
	if program, ok := view.Program(name); ok {
		return s.runDeclared(ctx, view, request, program, in.arguments), nil
	}
	servers := offered(view)
	i := slices.IndexFunc(servers, func(server catalog.Server) bool { return server.Ref() == direct.server })
	if !listed || i < 0 {
		return answered(view, nil, view.Unavailable(name)), nil
	}
	server := servers[i]
	stale := false
	all := func(connection *upstream.Session) ([]*mcp.Tool, error) { return in.tools(ctx, connection) }
	result := s.perform(ctx, view, server, in, all, func(tools []*mcp.Tool) (*mcp.Tool, error) {
		readOnly := marked(view, server, tools)
		known := visible(view, server, tools, readOnly)
		j := slices.IndexFunc(known, func(tool *mcp.Tool) bool { return tool.Name == direct.tool })
		if j < 0 {
			return nil, view.Unavailable(name)
		}
		if stale = !slices.Contains(readOnly, direct.tool) && !s.gotAsWrite(name); stale {
			return nil, staleMark(view, name)
		}
		return known[j], nil
	})
	// Not in the choice, which also reads the saved list.
	if stale {
		s.announce(name)
	}
	return result, nil
}
