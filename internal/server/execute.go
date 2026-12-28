package server

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/codemode"
	"github.com/valksor/beech/internal/launch"
)

const (
	executeName = "execute"
	// Codex shows only the first line.
	executeDescription = "Run a short JavaScript program that chains search, load and read-only calls, " +
		"when one answer decides the next call. It cannot write.\n" +
		"code is the body of an async function: await each call, and return the result. A failed call throws.\n" +
		"Functions: search({query, kind, limit}), load({name, arguments, file}) for the text of an item, " +
		"call(tool, arguments) for a read-only tool or program, which gives {text, content, structuredContent}, " +
		"console.log, text(value) and sleep(ms). There is no require, fetch, process, file or network.\n" +
		"Example:\n" +
		`const list = await call("garden__list_beds")` + "\n" +
		`return Promise.all(list.structuredContent.beds.map(bed => call("garden__look", {bed})))` + "\n" +
		"Limits: 60 seconds, 256 MB, 100 KB of output, 100 calls, 8 of them at a time."
	declined = "decline"
)

type executeInput struct {
	Code    string `json:"code" jsonschema:"the body of an async JavaScript function"`
	Timeout *int   `json:"timeout_seconds,omitempty" jsonschema:"time limit: 60 by default, from 1 to 300"`
}

type executeOutput struct {
	Result jsontext.Value `json:"result"`
	Output string         `json:"output,omitzero"`
}

func (s *session) addExecute() {
	mcp.AddTool(s.server, &mcp.Tool{
		Name: executeName, Description: executeDescription,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		Meta:        alwaysLoad(),
	}, s.execute)
}

// execute has no hooks of its own: each call inside has those of a normal one.
func (s *session) execute(ctx context.Context, request *mcp.CallToolRequest, in executeInput) (
	*mcp.CallToolResult, any, error,
) {
	limits := codemode.Defaults()
	if in.Timeout != nil {
		if *in.Timeout < 1 || *in.Timeout > codemode.MaxSeconds {
			return nil, nil, fmt.Errorf("timeout_seconds is %d: use 1 to %d", *in.Timeout, codemode.MaxSeconds)
		}
		limits.Time = time.Duration(*in.Timeout) * time.Second
	}
	if err := codemode.CheckCode(in.Code); err != nil {
		return nil, nil, err
	}
	view := s.look()
	worker, err := launch.StartWorker(view, codemode.WorkerCommand)
	if err != nil {
		return nil, nil, withProblems(err, view)
	}
	notes := &noted{}
	outcome, err := codemode.Run(context.WithValue(ctx, innerKey{}, notes), worker, in.Code, limits, s.inner(request))
	if err != nil {
		return nil, nil, err
	}
	result, err := executed(outcome)
	if err != nil {
		return nil, nil, err
	}
	result.Content = append(result.Content, blocks(notes.all())...)
	return result, nil, nil
}

// executed is the answer for a program that ran to its end.
func executed(outcome codemode.Outcome) (*mcp.CallToolResult, error) {
	if failed := outcome.Failure; failed != nil {
		text := "The program failed: " + failed.Message
		if failed.Line > 0 {
			text = fmt.Sprintf("The program failed at line %d: %s", failed.Line, failed.Message)
		}
		result := denial(text)
		if outcome.Output != "" {
			result.Content = append(result.Content, &mcp.TextContent{Text: "Output before that:\n" + outcome.Output})
		}
		return result, nil
	}
	out := executeOutput{Result: outcome.Result, Output: outcome.Output}
	if out.Result == nil {
		out.Result = jsontext.Value("null")
	}
	data, err := jsonv2.Marshal(out, jsontext.AllowInvalidUTF8(true))
	if err != nil {
		return nil, fmt.Errorf("encode the result: %w", err)
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}, StructuredContent: json.RawMessage(data),
	}, nil
}

// innerKey marks a call that a program makes. Nobody can be asked inside it.
type innerKey struct{}

// noted are the texts of hooks for the agent, which a program could drop, so the answer has them too.
type noted struct {
	lock  sync.Mutex
	texts []string
}

func (n *noted) all() []string {
	n.lock.Lock()
	defer n.lock.Unlock()
	return slices.Clone(n.texts)
}

func keepNotes(ctx context.Context, texts []string) {
	n, ok := ctx.Value(innerKey{}).(*noted)
	if !ok {
		return
	}
	n.lock.Lock()
	defer n.lock.Unlock()
	for _, text := range texts {
		if !slices.Contains(n.texts, text) {
			n.texts = append(n.texts, text)
		}
	}
}

// inner answers the functions of a program with the functions that serve the tools of the client, so that each call
// has the rules, role, session and hooks of a normal one.
func (s *session) inner(outer *mcp.CallToolRequest) codemode.Handler {
	return func(ctx context.Context, name string, args []jsontext.Value) (any, error) {
		switch name {
		case codemode.Search:
			var in searchInput
			if err := object(args, &in, `search takes {query, kind, limit}`); err != nil {
				return nil, err
			}
			_, out, err := s.search(ctx, innerRequest(outer, name, nil), in)
			return out, err
		case codemode.Load:
			var in loadInput
			if err := object(args, &in, `load takes {name, arguments, file, kind}`); err != nil {
				return nil, err
			}
			result, _, err := s.load(ctx, innerRequest(outer, name, nil), in)
			if err != nil {
				return nil, err
			}
			if result.IsError {
				return nil, errors.New(textOf(result.Content))
			}
			return textOf(result.Content), nil
		}
		return s.innerCall(ctx, outer, args)
	}
}

// object reads the one object that a function takes.
func object(args []jsontext.Value, into any, takes string) error {
	if len(args) == 0 || args[0].Kind() == 'n' {
		return nil
	}
	if err := jsonv2.Unmarshal(args[0], into, jsonv2.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("%s: %w", takes, err)
	}
	return nil
}

// innerRequest is a request of the client for one call of a program. It has no call ID, so that the hooks run for each
// call, and no token for progress.
func innerRequest(outer *mcp.CallToolRequest, tool string, arguments json.RawMessage) *mcp.CallToolRequest {
	meta := maps.Clone(outer.Params.GetMeta())
	for _, key := range []string{"progressToken", "claudecode/toolUseId", "callId", mcp.MetaKeyProtocolVersion} {
		delete(meta, key)
	}
	// The call ID named the session.
	if session := sessionOf(outer); session != "" {
		meta["sessionId"] = session
	}
	return &mcp.CallToolRequest{
		Session: outer.Session, Extra: outer.Extra,
		Params: &mcp.CallToolParamsRaw{Meta: meta, Name: tool, Arguments: arguments},
	}
}

// innerCall is call_read. A question of a server gets "decline", because the state of a call cannot be kept in a
// program.
func (s *session) innerCall(ctx context.Context, outer *mcp.CallToolRequest, args []jsontext.Value) (any, error) {
	var tool string
	if len(args) == 0 || jsonv2.Unmarshal(args[0], &tool) != nil || tool == "" {
		return nil, errors.New("call takes the name of a tool and its arguments")
	}
	call := map[string]any{"tool": tool}
	if len(args) > 1 && args[1].Kind() != 'n' {
		call["arguments"] = args[1]
	}
	arguments, err := jsonv2.Marshal(call, jsontext.AllowInvalidUTF8(true))
	if err != nil {
		return nil, fmt.Errorf("encode the call: %w", err)
	}
	request := innerRequest(outer, callRead, arguments)
	for {
		result, err := s.callRead(ctx, request)
		if err != nil {
			return nil, err
		}
		if result.InputRequests == nil && result.RequestState == "" {
			return answerOf(result)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		responses := mcp.InputResponseMap{}
		for key := range result.InputRequests {
			responses[key] = &mcp.ElicitResult{Action: declined}
		}
		request = innerRequest(outer, callRead, arguments)
		request.Params.RequestState, request.Params.InputResponses = result.RequestState, responses
	}
}

// answerOf is what call gives a program.
func answerOf(result *mcp.CallToolResult) (any, error) {
	if result.IsError {
		return nil, errors.New(textOf(result.Content))
	}
	answer := map[string]any{"text": textOf(result.Content)}
	// Through JSON of version 1, which writes the content as the protocol does.
	data, err := json.Marshal(map[string]any{
		"content": append([]mcp.Content{}, result.Content...), "structuredContent": result.StructuredContent,
	})
	if err != nil {
		return nil, fmt.Errorf("encode the answer of the call: %w", err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(data, &members); err != nil {
		return nil, fmt.Errorf("encode the answer of the call: %w", err)
	}
	for name, value := range members {
		answer[name] = jsontext.Value(value)
	}
	return answer, nil
}
