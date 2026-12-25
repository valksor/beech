package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/hooks"
)

// An "ask" of a hook is a question of Beech to the person, when a host said that there is one.

const (
	// askState starts the state of a call that waits for the answer to a question of Beech.
	askState = "ask."
	// approveField is the one field of the question.
	approveField = "approve"
	codex        = "codex-mcp-client"
)

// approval is one question of Beech about a call.
type approval struct {
	// fits is the digest of the request, and input that of the tool and the input that the hooks saw.
	fits, input string
	// final is the input that the person saw, and the only one that runs.
	final json.RawMessage
	notes []string
	// state and responses are those of the request that was asked about, for a server that asks in turn.
	state     string
	responses mcp.InputResponseMap
	expiry    *time.Timer
}

type personKey struct{}

// asking is what one call of a tool knows about the person.
type asking struct {
	s       *session
	request *mcp.CallToolRequest
	// approved is the yes of the person that this request has, for one call.
	approved *approval
}

// digestCall is of what a call must be when it comes back with an answer.
func digestCall(tool string, input json.RawMessage) (string, error) {
	if len(input) == 0 {
		input = json.RawMessage("{}")
	}
	return fits("ask", tool, input)
}

// answeredAsk reads the answer to a question of Beech, and returns the request that was asked about. refused is the
// answer of a call that must not run: everything but a yes to the same request.
func (s *session) answeredAsk(ctx context.Context, request *mcp.CallToolRequest) (
	context.Context, *mcp.CallToolRequest, *mcp.CallToolResult,
) {
	person := &asking{s: s, request: request}
	state := request.Params.RequestState
	// Nobody can be asked inside a program, so an "ask" of a hook is a deny there.
	if ctx.Value(innerKey{}) != nil {
		return ctx, request, nil
	}
	if !strings.HasPrefix(state, askState) {
		return context.WithValue(ctx, personKey{}, person), request, nil
	}
	s.waits.Lock()
	asked := s.asks[state]
	// One answer counts, whatever it is.
	delete(s.asks, state)
	s.waits.Unlock()
	if asked == nil {
		return ctx, request, denial(hooks.AskText)
	}
	asked.expiry.Stop()
	same, err := digestCall(request.Params.Name, request.Params.Arguments)
	answer, ok := request.Params.InputResponses[askState].(*mcp.ElicitResult)
	if err != nil || same != asked.fits || !ok || answer.Action != "accept" || answer.Content[approveField] != true {
		return ctx, request, denial(hooks.AskText)
	}
	params := *request.Params
	params.RequestState, params.InputResponses = asked.state, asked.responses
	next := *request
	next.Params = &params
	person.request, person.approved = &next, asked
	return context.WithValue(ctx, personKey{}, person), &next, nil
}

func denial(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

// can reports whether Beech can ask a person about this call: the host says that there is one, and the client is one
// that shows a question to the person.
func (a *asking) can(view catalog.View) bool {
	return view.Session.Folder != "" && view.Session.Person &&
		slices.Contains([]string{claudeCode, codex}, clientName(a.request)) && modesOf(a.request).Form
}

// run gives the call that the person said yes to, with the input that the person saw. It runs no hook again.
func (a *asking) run(h *hookedCall) (json.RawMessage, *mcp.CallToolResult) {
	asked := a.approved
	a.approved = nil
	input, err := json.Marshal(h.event.Input)
	if err == nil {
		var same string
		if same, err = digestCall(h.event.Tool, input); err == nil && same != asked.input {
			err = fmt.Errorf("it is another call")
		}
	}
	if err != nil {
		return nil, denial("The call changed after the person was asked, so Beech blocked it. " + callAgain + ".")
	}
	h.notes, h.event.Input = asked.notes, asked.final
	return asked.final, nil
}

// question keeps the call and asks the person. The client repeats the call with the answer.
func (a *asking) question(h *hookedCall, answer hooks.ToolAnswer) *mcp.CallToolResult {
	failed := denial("Beech cannot ask a person about this call, so it blocked it.")
	input, err := json.Marshal(h.event.Input)
	if err != nil {
		return failed
	}
	asked := &approval{
		final: json.RawMessage(answer.Input), notes: answer.Notes,
		state: a.request.Params.RequestState, responses: a.request.Params.InputResponses,
	}
	if asked.final == nil {
		asked.final = input
	}
	if asked.input, err = digestCall(h.event.Tool, input); err != nil {
		return failed
	}
	if asked.fits, err = digestCall(a.request.Params.Name, a.request.Params.Arguments); err != nil {
		return failed
	}
	message, err := questionText(h, asked.final, answer.Asked)
	if err != nil {
		return failed
	}

	state := askState + rand.Text()
	s := a.s
	s.waits.Lock()
	defer s.waits.Unlock()
	asked.expiry = time.AfterFunc(askLimit, func() {
		s.waits.Lock()
		defer s.waits.Unlock()
		delete(s.asks, state)
	})
	s.asks[state] = asked
	return &mcp.CallToolResult{RequestState: state, InputRequests: mcp.InputRequestMap{askState: &mcp.ElicitParams{
		Mode: "form", Message: message,
		RequestedSchema: map[string]any{
			"type": "object", "required": []string{approveField},
			"properties": map[string]any{approveField: map[string]any{"type": "boolean", "title": "Run this call"}},
		},
	}}}
}

// questionText names the call as it will run, and why a hook asks.
func questionText(h *hookedCall, input json.RawMessage, asked []string) (string, error) {
	var value any
	if err := jsonv2.Unmarshal(input, &value); err != nil {
		return "", err
	}
	shown, err := jsonv2.Marshal(value, jsonv2.Deterministic(true))
	if err != nil {
		return "", err
	}
	lines := []string{"Beech asks before this call.", "Tool: " + h.event.Tool, "Package: " + h.of, "Input: " + string(shown)}
	if len(asked) == 0 {
		asked = []string{"A hook asked for a person."}
	}
	return catalog.EscapeLines(strings.Join(append(lines, asked...), "\n")), nil
}

// dropAsks forgets each question at the end of the server.
func (s *session) dropAsks() {
	s.waits.Lock()
	defer s.waits.Unlock()
	for state, asked := range s.asks {
		asked.expiry.Stop()
		delete(s.asks, state)
	}
}
