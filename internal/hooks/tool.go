package hooks

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/valksor/beech/internal/catalog"
)

// ToolEvent is one event of a call that Beech makes itself for a client. The hooks see it in the form of Claude Code.
type ToolEvent struct {
	// View is what the caller of the call got, so that the call and its hooks follow the same rules.
	View catalog.View
	Env  []string
	// Name is "PreToolUse", "PostToolUse" or "PostToolUseFailure".
	Name string
	// Session and CallID are those of the client, and empty when it gave none.
	Session, CallID, Tool string
	Input                 any
	// Response is for PostToolUse, and Error for PostToolUseFailure.
	Response any
	Error    string
	// Call is that of a Request.
	Call Caller
	// Ask means that a person can be asked before the call. Without it an "ask" is a deny.
	Ask bool
	// Fixed means that a changed input would change the meaning of the call, so that it is a deny.
	Fixed bool
	// Own is a package whose hooks get OwnInput, because they compare with the short name of its agent.
	Own      string
	OwnInput any
	// OwnProjectHooks means that the client runs the hooks of the project itself, as Claude Code does.
	OwnProjectHooks bool
}

// ToolAnswer is what all hooks of the event say.
type ToolAnswer struct {
	// Denied is the reason of a deny before the call, and empty when the call goes on.
	Denied string
	// Input replaces the input of the call, and Output what the tool gave.
	Input, Output jsontext.Value
	// Notes are texts for the agent.
	Notes []string
	// Ask means that a person has to say yes before the call. Asked are the texts of the hooks for that person.
	Ask   bool
	Asked []string
}

// RunTool runs the hooks of the event. An error means that Beech cannot tell what the hooks allow.
func RunTool(ctx context.Context, call ToolEvent) (_ ToolAnswer, err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("a fault of Beech stopped the hooks")
		}
	}()
	directory := call.View.Directory
	ctx, cancel := context.WithTimeout(ctx, Limits(ClaudeCode, call.Name).Total)
	defer cancel()
	// Nobody reads what a failed hook printed, because the only one who reads here is the agent.
	request := Request{Client: ClaudeCode, Env: call.Env, Call: call.Call, Clean: func(string) string { return "" }}
	r := &runner{
		request: request, ending: ctx, project: call.View, projectDir: directory, directory: existing(directory),
		home: value(call.Env, "HOME"), fixed: call.Fixed, ownProjectHooks: call.OwnProjectHooks,
	}
	r.merge([]catalog.View{call.View})
	if len(r.hooks) == 0 && len(r.requirements) == 0 {
		return ToolAnswer{}, nil
	}
	call.Session = call.View.Session.ClientID(call.Session)
	if r.event, err = call.event(); err != nil {
		return ToolAnswer{}, err
	}
	if call.Own != "" {
		r.own = call.Own
		if r.ownInput, err = encode(call.OwnInput); err != nil {
			return ToolAnswer{}, err
		}
	}
	verdict, err := r.decide()
	if err != nil {
		return ToolAnswer{}, err
	}
	r.request.Ask = call.Ask && call.Name == "PreToolUse"
	r.refuseAsk(&verdict)
	result := ToolAnswer{Input: verdict.input, Notes: verdict.notes}
	switch {
	// A client stops its agent at "continue": false, so the call must not happen either.
	case beforeTool(call.Name) && (verdict.decision == deny || verdict.stop):
		result.Denied, result.Input = cmp.Or(joined(append(verdict.reasons, verdict.stopReasons...)), neutral), nil
	case verdict.decision == ask:
		result.Ask, result.Asked = true, verdict.asked
	case call.Name == "PostToolUse":
		result.Output = verdict.specific["updatedToolOutput"]
		if result.Output == nil && strings.HasPrefix(call.Tool, "mcp__") {
			result.Output = verdict.specific["updatedMCPToolOutput"]
		}
		if result.Output.Kind() == 'n' {
			result.Output = nil
		}
	}
	return result, nil
}

func encode(value any) (jsontext.Value, error) {
	result, err := json.Marshal(value, lenient, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("encode the event: %w", err)
	}
	return result, nil
}

// event writes the call as a client would send it.
func (c ToolEvent) event() (event, error) {
	members := map[string]any{
		"hook_event_name": c.Name, "cwd": c.View.Directory, "tool_name": c.Tool, "tool_input": c.Input,
	}
	if c.Session != "" {
		members["session_id"] = c.Session
	}
	if c.CallID != "" {
		members["tool_use_id"] = c.CallID
	}
	switch c.Name {
	case "PostToolUse":
		members["tool_response"] = c.Response
	case "PostToolUseFailure":
		members["error"] = c.Error
	}
	input, err := encode(members)
	if err != nil {
		return event{}, err
	}
	result, err := readEvent(ClaudeCode, input)
	if err != nil {
		return event{}, err
	}
	return result, result.split(ClaudeCode)
}

// notes are the texts that one run gives the agent of a call that Beech makes itself.
func (r *runner) notes(j job) []string {
	from, h := j.answer, j.hook
	if from.failure != nil {
		// A deny has its reason already, and the agent gets no names of a package that the role hides.
		if from.decision == deny || !h.Open {
			return nil
		}
		return []string{fmt.Sprintf("Beech: the hook %s of %s failed: %s", h.Name, h.Package, from.failure.Reason)}
	}
	texts := append([]string{}, from.context...)
	if from.stop {
		texts = append(texts, strings.TrimSpace("It asks you to stop your work. "+from.stopReason))
	}
	// A block after a call stops nothing, so its reason is a text.
	if from.decision == deny && !beforeTool(r.event.name) {
		texts = append(texts, cmp.Or(from.reason, neutral))
	}
	if h.Open {
		for i := range texts {
			texts[i] = "From a hook of " + h.Package + ":\n" + texts[i]
		}
	}
	return texts
}
