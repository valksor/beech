package server

import (
	"context"
	"fmt"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	profiles "github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/store"
)

// personMark starts the description of a prompt of an item that only a person may run.
const personMark = "Only a person can start this. "

// claudeCode is the name of Claude Code in the handshake. Only a person can start a prompt there.
const claudeCode = "claude-code"

// prompts are the items that a person can start by name. Without a profile, no client gets the person-only ones.
func prompts(view catalog.View, profile string) map[string]prompt {
	result := map[string]prompt{}
	for _, item := range view.Items {
		if !item.Invocable() || item.Info.PersonOnly && profile == "" {
			continue
		}
		added := prompt{kind: item.Info.Kind, description: item.Info.Description, personOnly: item.Info.PersonOnly}
		if added.personOnly {
			added.description = personMark + added.description
		}
		result[item.Name] = added
	}
	return result
}

// personPrompts keeps the person-only prompts away from each client in which an agent could start them. Such a client
// gets the answer that an unknown name gets.
func (s *session) personPrompts(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
		if method != "prompts/list" && method != "prompts/get" {
			return next(ctx, method, request)
		}
		offered := s.offersPersonPrompts(request)
		if params, ok := request.GetParams().(*mcp.GetPromptParams); ok && !offered && s.isPersonOnly(params.Name) {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("unknown prompt %q", params.Name)}
		}
		result, err := next(ctx, method, request)
		if list, ok := result.(*mcp.ListPromptsResult); ok && err == nil && !offered {
			kept := *list
			kept.Prompts = slices.DeleteFunc(slices.Clone(list.Prompts), func(p *mcp.Prompt) bool {
				return s.isPersonOnly(p.Name)
			})
			return &kept, nil
		}
		return result, err
	}
}

// offersPersonPrompts reports whether only a person can start a prompt of this client, and the hooks see it.
func (s *session) offersPersonPrompts(request mcp.Request) bool {
	if s.caller.Profile == "" || clientName(request) != claudeCode {
		return false
	}
	home, err := store.Open()
	if err != nil {
		return false
	}
	hooked, _ := profiles.PersonPrompts(home.Dir(), s.caller.Profile)
	return hooked
}

func clientName(request mcp.Request) string {
	client, ok := request.GetSession().(*mcp.ServerSession)
	if !ok || client.InitializeParams() == nil || client.InitializeParams().ClientInfo == nil {
		return ""
	}
	return client.InitializeParams().ClientInfo.Name
}

func (s *session) isPersonOnly(name string) bool {
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.prompts[name].personOnly
}

func (s *session) addPrompt(name string, added prompt) {
	s.server.AddPrompt(&mcp.Prompt{
		Name:        name,
		Description: added.description,
		Arguments:   promptArguments(),
	}, func(ctx context.Context, request *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		view := catalog.Resolve(s.caller)
		find := func() (catalog.Item, error) { return view.Find(name, added.kind) }
		if added.personOnly {
			find = func() (catalog.Item, error) { return view.ForPerson(name) }
		}
		item, err := find()
		var text string
		if err == nil {
			text, err = view.Text(item, typedText(request.Params.Arguments))
		}
		if err != nil {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: withProblems(err, view).Error()}
		}
		recordItem(ctx, view, item)
		return &mcp.GetPromptResult{
			Description: added.description,
			Messages:    []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: text}}},
		}, nil
	})
}
