package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/hooks"
)

// errDenied stops a call that a hook blocked. The answer of the call says why.
var errDenied = errors.New("a hook blocked the call")

// hookedCall is one call of a tool of Beech with the hooks around it.
type hookedCall struct {
	event hooks.ToolEvent
	// notes are the texts of the hooks for the agent.
	notes []string
	// replaced is what a hook gave in place of the content of the tool, or nil.
	replaced []mcp.Content
	// typed means that the client expects structured content in each result that is no error.
	typed bool
	// of says for a person whose call this is: a package, or a server that they added.
	of string
}

// aroundCall takes the session and the call ID that the client sends, and Beech never makes one.
func aroundCall(view catalog.View, request *mcp.CallToolRequest, tool string, input any) *hookedCall {
	meta := request.Params.GetMeta()
	text := func(name string) string {
		value, _ := meta[name].(string)
		return value
	}
	return &hookedCall{event: hooks.ToolEvent{
		View: view, Env: os.Environ(), Tool: tool, Input: input, OwnProjectHooks: inClaudeCode(view, request),
		Session: sessionOf(request), CallID: cmp.Or(text("claudecode/toolUseId"), text("callId")),
	}}
}

// sessionOf is the session that the client sends, or the one in which "beech hook" saw the call. It is "" for neither.
func sessionOf(request *mcp.CallToolRequest) string {
	meta := request.Params.GetMeta()
	for _, name := range []string{"sessionId", "ai.opencode/sessionID"} {
		if id, _ := meta[name].(string); id != "" {
			return id
		}
	}
	call, _ := meta["claudecode/toolUseId"].(string)
	return hooks.SessionOfCall(call)
}

// inClaudeCode reports whether the client is Claude Code, which runs the hooks of a project itself.
func inClaudeCode(view catalog.View, request *mcp.CallToolRequest) bool {
	if strings.HasPrefix(view.Profile, config.ClientClaude+"-") {
		return true
	}
	if request.Session == nil {
		return false
	}
	params := request.Session.InitializeParams()
	return params != nil && params.ClientInfo != nil && params.ClientInfo.Name == config.ClientClaude
}

// aroundItem is a load as the Skill or the Task tool of Claude Code.
func aroundItem(view catalog.View, request *mcp.CallToolRequest, item catalog.Item, arguments string) *hookedCall {
	name := item.Package + ":" + item.Info.Name
	if item.Info.Kind != "agent" {
		h := aroundCall(view, request, "Skill", map[string]any{"skill": name, "args": arguments})
		h.event.Fixed, h.of = true, item.PackageName()
		return h
	}
	task := func(agent string) map[string]any {
		return map[string]any{"subagent_type": agent, "description": "", "prompt": ""}
	}
	h := aroundCall(view, request, "Task", task(name))
	h.event.Fixed, h.event.Own, h.event.OwnInput = true, item.PackageName(), task(item.Info.Name)
	h.of = item.PackageName()
	return h
}

// loaded is the answer of load for what read found. The hooks run around an item, as around the Skill and Task tools
// of Claude Code.
func (s *session) loaded(ctx context.Context, view catalog.View, request *mcp.CallToolRequest, in loadInput,
	text string, item *catalog.Item, err error,
) *mcp.CallToolResult {
	var around *hookedCall
	// A host that starts helpers itself gets its own sentence: the agent must not act on the brief here.
	helper := item != nil && item.Info.Kind == "agent" && view.Session.Helper != ""
	switch {
	case helper:
		text = view.Session.Helper
	case item != nil:
		around = aroundItem(view, request, *item, in.Arguments)
		if _, denied := around.before(ctx); denied != nil {
			return denied
		}
		if in.File != "" {
			text, err = view.File(*item, in.File)
		} else {
			view.ClientSession = view.Session.ClientID(around.event.Session)
			text, err = view.Text(*item, in.Arguments)
		}
	}
	result := &mcp.CallToolResult{}
	var note string
	if err == nil && item != nil {
		recordItem(ctx, view, *item)
		// One supporting file does not start the item.
		if in.File == "" && !helper {
			note = hooks.StartItem(view, view.Session.ClientID(around.event.Session), *item)
		}
	}
	if err != nil {
		result.SetError(withProblems(err, view))
		markLogin(result, err)
	} else {
		result.Content = []mcp.Content{&mcp.TextContent{Text: text}}
	}
	if around != nil {
		result = around.after(ctx, result, text)
	}
	// A further block, so that the text of the item stays as it is.
	if note != "" {
		result.Content = append(result.Content, &mcp.TextContent{Text: note})
	}
	if err == nil && len(view.Problems) > 0 {
		result.Content = append(result.Content, &mcp.TextContent{Text: problemText(view)})
	}
	return result
}

// aroundShell is the start of a program as the Bash tool of Claude Code.
func aroundShell(view catalog.View, request *mcp.CallToolRequest, command []string) *hookedCall {
	h := aroundCall(view, request, "Bash", map[string]any{"command": catalog.ShellLine(command), "description": ""})
	h.event.Fixed = true
	return h
}

// guard runs the hooks before a call of the tool, once. It returns the answer of a call that must not start. The hooks
// of a waiting call ran at its start.
func (in *invocation) guard(ctx context.Context, view catalog.View, server catalog.Server, tool *mcp.Tool,
) *mcp.CallToolResult {
	name := server.ClaudePrefix() + catalog.ClaudeWord(tool.Name)
	if in.around != nil && (in.waiting != nil || in.around.event.Tool == name) {
		// A call that runs keeps the session that it started with.
		started := in.around.event.View.Session
		in.around.event.View = view
		in.around.event.View.Session = started
		return nil
	}
	in.around = aroundCall(view, in.request, name, in.arguments)
	in.around.of = cmp.Or(server.PackageName(), "a server that you added")
	changed, denied := in.around.before(ctx)
	if changed != nil {
		in.arguments, in.around.event.Input = changed, changed
	}
	return denied
}

// guardSaved is guard on the saved list, which needs no start of the server, so that a deny starts nothing.
func (in *invocation) guardSaved(ctx context.Context, view catalog.View, server catalog.Server,
	choose func([]*mcp.Tool) (*mcp.Tool, error),
) *mcp.CallToolResult {
	if in.waiting != nil {
		return nil
	}
	// reason: without a saved list that can be read, the live one decides
	tools, _, saved, _ := savedTools(view, server)
	if !saved {
		return nil
	}
	tool, err := choose(tools)
	if err != nil {
		return nil // reason: the live list decides what the caller gets
	}
	return in.guard(ctx, view, server, tool)
}

// ended runs the hooks after the call. A call that ends with a question has not ended.
func (in *invocation) ended(ctx context.Context, result *mcp.CallToolResult) *mcp.CallToolResult {
	if in.around == nil || result.InputRequests != nil || result.RequestState != "" {
		return result
	}
	return in.around.after(ctx, result, mcpResponse(result))
}

// before runs the hooks of PreToolUse. It returns the input that one of them changed, or the answer of a call that
// must not start.
func (h *hookedCall) before(ctx context.Context) (changed json.RawMessage, denied *mcp.CallToolResult) {
	h.event.Name = "PreToolUse"
	person, _ := ctx.Value(personKey{}).(*asking)
	if person != nil && person.approved != nil {
		return person.run(h)
	}
	h.event.Ask = person != nil && person.can(h.event.View)
	h.event.Call, _ = ctx.Value(toolsKey{}).(hooks.Caller)
	answer, err := hooks.RunTool(ctx, h.event)
	h.notes = answer.Notes
	var reason string
	switch {
	case ctx.Err() != nil:
		reason = "the call was cancelled"
	case err != nil:
		reason = "Beech cannot run the hooks of this call, so it blocked it."
	case answer.Denied != "":
		reason = answer.Denied
	case answer.Ask:
		return nil, person.question(h, answer)
	default:
		return json.RawMessage(answer.Input), nil
	}
	return nil, &mcp.CallToolResult{
		IsError: true, Content: append([]mcp.Content{&mcp.TextContent{Text: reason}}, blocks(h.notes)...),
	}
}

// gate is before for the start of a program. It keeps the answer of a call that must not start.
func (h *hookedCall) gate(ctx context.Context, denied **mcp.CallToolResult) func() error {
	return func() error {
		if _, *denied = h.before(ctx); *denied != nil {
			return errDenied
		}
		return nil
	}
}

// after runs the hooks of the end of the call, and returns the result with what they say. response is what the tool
// gave, for a call that worked.
func (h *hookedCall) after(ctx context.Context, result *mcp.CallToolResult, response any) *mcp.CallToolResult {
	// A cancelled call has no reader.
	if ctx.Err() != nil {
		return result
	}
	event := h.event
	event.Call, _ = ctx.Value(toolsKey{}).(hooks.Caller)
	if event.Name, event.Response = "PostToolUse", response; result.IsError {
		event.Name, event.Error = "PostToolUseFailure", textOf(result.Content)
	}
	answer, err := hooks.RunTool(ctx, event)
	if err != nil {
		answer.Notes = []string{"Beech cannot run the hooks after this call."}
	}
	h.notes = append(h.notes, answer.Notes...)
	if answer.Output != nil {
		h.replaced = contentOf(json.RawMessage(answer.Output))
		// A new result, so that nothing else of the old output stays.
		result = &mcp.CallToolResult{IsError: result.IsError || h.typed, Content: h.replaced}
	}
	if len(h.notes) > 0 {
		keepNotes(ctx, h.notes)
		next := *result
		next.Content = append(append([]mcp.Content{}, result.Content...), blocks(h.notes)...)
		result = &next
	}
	return result
}

func blocks(texts []string) []mcp.Content {
	var result []mcp.Content
	for _, text := range texts {
		result = append(result, &mcp.TextContent{Text: text})
	}
	return result
}

// contentOf reads the output that a hook gave: a text, a content list, or else its JSON as a text.
func contentOf(output json.RawMessage) []mcp.Content {
	var text string
	if json.Unmarshal(output, &text) == nil {
		return []mcp.Content{&mcp.TextContent{Text: text}}
	}
	var list mcp.CallToolResult
	data, err := json.Marshal(map[string]json.RawMessage{"content": output})
	if err == nil && json.Unmarshal(data, &list) == nil {
		return append([]mcp.Content{}, list.Content...)
	}
	return []mcp.Content{&mcp.TextContent{Text: string(output)}}
}

// textOf joins the texts of a content list.
func textOf(content []mcp.Content) string {
	var texts []string
	for _, block := range content {
		if found, ok := block.(*mcp.TextContent); ok {
			texts = append(texts, found.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// mcpResponse is what a hook gets as the response of a tool of a server.
func mcpResponse(result *mcp.CallToolResult) any {
	response := map[string]any{"content": append([]mcp.Content{}, result.Content...)}
	if result.StructuredContent != nil {
		response["structuredContent"] = result.StructuredContent
	}
	return response
}

// bashResponse is what a hook gets as the response of a program.
func bashResponse(out runOutput) any {
	return map[string]any{"stdout": out.Stdout, "stderr": out.Stderr, "interrupted": false, "isImage": false}
}
