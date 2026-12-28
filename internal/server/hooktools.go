package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/upstream"
)

// toolsKey has the hooks.Caller of a call that a client made.
type toolsKey struct{}

// HookTools calls tools of servers for hooks. A server starts at the first call.
type HookTools struct {
	pool *upstream.Pool
	// modes are those of the client that shares the pool, because other ones would start the server again.
	modes upstream.Modes
}

// NewHookTools has no server yet. The caller has to call Close.
func NewHookTools() HookTools { return HookTools{pool: upstream.NewPool(upstream.Events{})} }

// Close ends the servers.
func (t HookTools) Close() error { return t.pool.Close() }

// Call calls the tool as the agent of the view could, with the hooks around it.
func (t HookTools) Call(ctx context.Context, call hooks.ToolCall) (string, error) {
	// Nobody is asked about this call, its notes go to nobody, and no hook around it calls a tool.
	for _, key := range []any{personKey{}, innerKey{}, toolsKey{}} {
		ctx = context.WithValue(ctx, key, nil)
	}
	view := call.View
	servers := offered(view)
	i := slices.IndexFunc(servers, func(s catalog.Server) bool {
		return s.PackageName() == call.Package && s.Declared == call.Server
	})
	if i < 0 || view.ToolOff(servers[i], call.Tool) {
		return "", errors.New("its tool is not available here")
	}
	server := servers[i]
	// No Call, so that a hook of this call that calls a tool fails, and denies if a rule requires it.
	around := &hookedCall{event: hooks.ToolEvent{
		View: view, Env: call.Env, Tool: server.ClaudePrefix() + catalog.ClaudeWord(call.Tool), Input: call.Arguments,
		Session: call.Session, OwnProjectHooks: call.OwnProjectHooks,
	}}
	changed, denied := around.before(ctx)
	if denied != nil {
		return "", errors.New("a hook blocked its call")
	}
	arguments := json.RawMessage(call.Arguments)
	if changed != nil {
		arguments, around.event.Input = changed, changed
	}
	var result *mcp.CallToolResult
	err := on(ctx, t.pool, view, server, t.modes, func(connection *upstream.Session) error {
		tools, err := connection.List(ctx)
		if err != nil {
			return err
		}
		tools = visible(view, server, tools, marked(view, server, tools))
		if !slices.ContainsFunc(tools, func(tool *mcp.Tool) bool { return tool.Name == call.Tool }) {
			return errors.New("its tool is not available here")
		}
		running := connection.Start(upstream.Request{Tool: call.Tool, Arguments: arguments}, nil)
		var waiting bool
		if result, waiting, err = running.Next(ctx); err != nil {
			return err
		}
		if waiting || result.InputRequests != nil {
			running.Cancel()
			return errors.New("its tool asks a question, and nobody can answer one for a hook")
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("its server: %w", err)
	}
	// The result without the notes of the other hooks, which are no part of the answer.
	around.after(ctx, result, mcpResponse(result))
	if result.IsError {
		return "", errors.New("its tool failed")
	}
	if around.replaced != nil {
		return textOf(around.replaced), nil
	}
	return textOf(result.Content), nil
}
