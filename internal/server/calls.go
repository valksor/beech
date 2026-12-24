package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/upstream"
)

const (
	// The start of a state says where the call is: it runs at its server, or the server ended it with a question.
	waitState = "wait."
	passState = "pass."

	// newProtocol is the first version of MCP in which a server cannot ask during a call.
	newProtocol = "2026-07-28"

	callAgain = "call the tool again"
)

// A test shortens this.
var askLimit = time.Hour

// callTarget is what a call goes to.
type callTarget struct {
	Server string `json:"server"`
	Source string `json:"source"`
	Tool   string `json:"tool"`
}

// held is a call that runs at its server and waits for the answer of a person.
type held struct {
	call *upstream.Call
	// via is the Beech tool, and fits the digest of what a repeated call must be.
	via, fits string
	target    callTarget
	expiry    *time.Timer
	unwatch   func() bool // of the request of a client with the old protocol
	around    *hookedCall
}

func (h *held) release() {
	h.expiry.Stop()
	if h.unwatch != nil {
		h.unwatch()
	}
}

// passed is the state for a server with the new protocol, which keeps the call itself. Beech keeps nothing.
type passed struct {
	Fits   string     `json:"fits"`
	Target callTarget `json:"target"`
	State  string     `json:"state"`
}

// invocation is one request of the client to call a tool of a server.
type invocation struct {
	request   *mcp.CallToolRequest
	name      string
	arguments json.RawMessage
	fits      string
	// waiting and passed are from the state of a repeated call. waiting is nil after its server got the answer.
	waiting *held
	passed  *passed
	// around has the hooks of the call. A waiting call keeps it.
	around *hookedCall
}

// fits is the digest of the Beech tool, the name and the arguments, which a state is for.
func fits(via, name string, arguments json.RawMessage) (string, error) {
	// Decoded and encoded again, so that the order of keys does not count, and numbers stay as they are.
	decoder := json.NewDecoder(bytes.NewReader(arguments))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return "", fmt.Errorf("read the arguments: %w", err)
	}
	data, err := json.Marshal([]any{via, name, value})
	if err != nil {
		return "", fmt.Errorf("compare the arguments: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// readInvocation reads a call, and takes the waiting call of its state. The caller has to call drop.
func (s *session) readInvocation(request *mcp.CallToolRequest, name string, arguments json.RawMessage) (
	*invocation, error,
) {
	var err error
	in := &invocation{request: request, name: name, arguments: arguments}
	if in.fits, err = fits(request.Params.Name, name, arguments); err != nil {
		return nil, err
	}
	state := request.Params.RequestState
	unknown := errors.New("the state of this call is unknown, used or expired: " + callAgain)
	other := errors.New("the state of this call is for another tool or other arguments: " + callAgain)
	switch {
	case state == "":
	case strings.HasPrefix(state, waitState):
		s.waits.Lock()
		defer s.waits.Unlock()
		found, ok := s.held[state]
		if !ok {
			return nil, unknown
		}
		// A call that does not fit leaves the waiting one for the call that does.
		if found.fits != in.fits {
			return nil, other
		}
		delete(s.held, state)
		found.release()
		in.waiting, in.around = found, found.around
	case strings.HasPrefix(state, passState):
		data, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(state, passState))
		if err != nil || json.Unmarshal(data, &in.passed) != nil || in.passed == nil {
			return nil, unknown
		}
		if in.passed.Fits != in.fits {
			return nil, other
		}
	default:
		return nil, unknown
	}
	return in, nil
}

// tools are from the server each time, so that a mark that it took back stops the call. A waiting call passed that at
// its start, and a server that does one thing at a time cannot list its tools before it gets the answer.
func (in *invocation) tools(ctx context.Context, connection *upstream.Session) ([]*mcp.Tool, error) {
	if in.waiting != nil {
		return connection.Tools(), nil
	}
	return connection.List(ctx)
}

// drop cancels a waiting call that did not get its answer, because a gate refused the repeated call.
func (in *invocation) drop() {
	if in.waiting != nil {
		in.waiting.call.Cancel()
	}
}

// send starts the call, or gives the server the answer that a waiting one needs.
func (s *session) send(
	ctx context.Context, connection *upstream.Session, server catalog.Server, tool string, in *invocation,
) (*mcp.CallToolResult, error) {
	target := callTarget{Server: server.Ref(), Source: server.Source, Tool: tool}
	changed := errors.New("the tool of this state has changed: " + callAgain)
	report := progressOf(ctx, in.request)
	var call *upstream.Call
	switch {
	case in.waiting != nil:
		if in.waiting.target != target {
			return nil, changed
		}
		answer, ok := in.request.Params.InputResponses[upstream.QuestionKey].(*mcp.ElicitResult)
		if !ok {
			return nil, errors.New("the answer to the question is missing: " + callAgain)
		}
		call, in.waiting = in.waiting.call, nil
		call.Report(report)
		call.Answer(answer)
	case in.passed != nil:
		if in.passed.Target != target {
			return nil, changed
		}
		call = connection.Start(upstream.Request{
			Tool: tool, Arguments: in.arguments, Responses: in.request.Params.InputResponses, State: in.passed.State,
		}, report)
	default:
		call = connection.Start(upstream.Request{Tool: tool, Arguments: in.arguments}, report)
	}

	result, waiting, err := call.Next(ctx)
	switch {
	case err != nil:
		return nil, err
	case waiting:
		// A request of the new protocol ends with this answer, so it gets no further progress.
		if !oldClient(in.request) {
			call.Report(nil)
		}
		result.RequestState = s.hold(ctx, in, &held{
			call: call, via: in.request.Params.Name, fits: in.fits, target: target, around: in.around,
		})
	case result.InputRequests != nil || result.RequestState != "":
		data, err := json.Marshal(passed{Fits: in.fits, Target: target, State: result.RequestState})
		if err != nil {
			return nil, fmt.Errorf("write the state of the call: %w", err)
		}
		result.RequestState = passState + base64.RawURLEncoding.EncodeToString(data)
	}
	return result, nil
}

// hold keeps a waiting call under a new state.
func (s *session) hold(ctx context.Context, in *invocation, waiting *held) string {
	state := waitState + rand.Text()
	s.waits.Lock()
	defer s.waits.Unlock()
	waiting.expiry = time.AfterFunc(askLimit, func() {
		if found := s.take(state); found != nil {
			found.call.Expire()
		}
	})
	// A client with the old protocol answers during its request, so the end of the request ends the call.
	if oldClient(in.request) {
		waiting.unwatch = context.AfterFunc(ctx, func() {
			if found := s.take(state); found != nil {
				found.call.Cancel()
			}
		})
	}
	s.held[state] = waiting
	return state
}

func (s *session) take(state string) *held {
	s.waits.Lock()
	defer s.waits.Unlock()
	found, ok := s.held[state]
	if !ok {
		return nil
	}
	delete(s.held, state)
	found.release()
	return found
}

// cancelHeld cancels each waiting call that unwanted selects.
func (s *session) cancelHeld(unwanted func(*held) bool) {
	s.waits.Lock()
	defer s.waits.Unlock()
	for state, waiting := range s.held {
		if unwanted(waiting) {
			delete(s.held, state)
			waiting.release()
			waiting.call.Cancel()
		}
	}
}

func oldClient(request *mcp.CallToolRequest) bool {
	version, _ := request.Params.GetMeta()[mcp.MetaKeyProtocolVersion].(string)
	return version < newProtocol
}

// modesOf are the kinds of questions that the client of this request can ask.
func modesOf(request *mcp.CallToolRequest) upstream.Modes {
	capabilities := request.ClientCapabilities()
	if capabilities == nil || capabilities.Elicitation == nil {
		return upstream.Modes{}
	}
	asks := capabilities.Elicitation
	// A client that names no mode has the form, as before the modes.
	return upstream.Modes{Form: asks.Form != nil || asks.URL == nil, URL: asks.URL != nil}
}

// progressOf passes the progress on with the token of the client, or is nil without one.
func progressOf(ctx context.Context, request *mcp.CallToolRequest) func(*mcp.ProgressNotificationParams) {
	token := request.Params.GetProgressToken()
	if token == nil {
		return nil
	}
	return func(sent *mcp.ProgressNotificationParams) {
		// reason: a client that is gone needs no progress
		_ = request.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
			ProgressToken: token, Progress: sent.Progress, Total: sent.Total, Message: sent.Message,
		})
	}
}

// completed passes on that a person is done at the address of a question.
func (s *session) completed(params *mcp.ElicitationCompleteParams) {
	for client := range s.server.Sessions() {
		// reason: a client that cannot get it needs no answer
		_ = client.NotifyElicitationComplete(s.ending, params)
	}
}
