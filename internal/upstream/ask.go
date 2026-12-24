package upstream

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// QuestionKey names the question of a server that waits, in the input requests and responses.
	QuestionKey = "question"

	modeForm     = "form"
	modeURL      = "url"
	actionCancel = "cancel"
)

// Modes are the kinds of questions that the client of Beech can ask a person.
type Modes struct{ Form, URL bool }

func (m Modes) has(mode string) bool { return mode == modeForm && m.Form || mode == modeURL && m.URL }

// question is one question of a server with the old protocol, which waits for its answer.
type question struct {
	params *mcp.ElicitParams
	answer chan *mcp.ElicitResult
}

// checked is the question as the client of Beech gets it, with a text that says who asks.
func (s *Session) checked(asked *mcp.ElicitParams) (*mcp.ElicitParams, error) {
	mode := asked.Mode
	switch {
	case mode != "":
	case asked.URL != "" || asked.ElicitationID != "":
		mode = modeURL
	default:
		mode = modeForm
	}
	if !s.link.modes.has(mode) {
		return nil, s.fail(Failed, "asked a question that the client cannot show to a person")
	}
	if mode == modeURL {
		// The address is in no error, because it can have a value.
		if address, err := url.Parse(asked.URL); err != nil || address.Scheme != "http" && address.Scheme != "https" {
			return nil, s.fail(Failed, "asked to open an address that is not http or https")
		}
	}
	shown := *asked
	shown.Mode = mode
	shown.Message = fmt.Sprintf("Question of the MCP server %q of %s, not of Beech:\n%s",
		s.server.Name, s.server.PackageName(), asked.Message)
	return &shown, nil
}

// questions checks what a server with the new protocol needs: only questions can go on to the client.
func (s *Session) questions(requests mcp.InputRequestMap) (mcp.InputRequestMap, error) {
	result := mcp.InputRequestMap{}
	for key, request := range requests {
		asked, ok := request.(*mcp.ElicitParams)
		if !ok {
			return nil, s.fail(Failed, "asked for sampling or roots, which Beech does not give")
		}
		shown, err := s.checked(asked)
		if err != nil {
			return nil, err
		}
		result[key] = shown
	}
	return result, nil
}

// asker takes a question, which names no call: the oldest that waits for no answer, else the oldest. s.lock is held.
func (s *Session) asker() *Call {
	if i := slices.IndexFunc(s.calls, func(c *Call) bool { return c.asked == nil && len(c.queued) == 0 }); i >= 0 {
		return s.calls[i]
	}
	if len(s.calls) > 0 {
		return s.calls[0]
	}
	return nil
}

// refuse fails the call that takes what a server asked for.
func (s *Session) refuse(why error) {
	s.lock.Lock()
	c := s.asker()
	if c != nil {
		c.refused = why
	}
	s.lock.Unlock()
	if c != nil {
		c.Cancel()
	}
}

// noOtherRequests refuses what a server with the old protocol can ask for besides a question that Beech can pass on.
func (s *Session) noOtherRequests(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
		var why string
		switch {
		case method == "sampling/createMessage":
			why = "asked for sampling, which Beech does not give"
		case method == "roots/list":
			why = "asked for roots, which Beech does not give"
		case method == "elicitation/create" && s.link.modes == (Modes{}):
			why = "asked a question that the client cannot show to a person"
		default:
			return next(ctx, method, request)
		}
		s.refuse(s.fail(Failed, "%s", why))
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "Beech does not give this"}
	}
}

// elicit holds a question of a server with the old protocol until a call gets the answer to it.
func (s *Session) elicit(ctx context.Context, request *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
	shown, err := s.checked(request.Params)
	if err != nil {
		s.refuse(err)
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "Beech does not pass this question on"}
	}
	asked := &question{params: shown, answer: make(chan *mcp.ElicitResult, 1)}
	c := s.queue(asked)
	if c == nil {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidRequest, Message: "no call is running"}
	}
	defer s.answeredQuestion(c, asked)
	cancelled := &mcp.ElicitResult{Action: actionCancel}
	select {
	case answer := <-asked.answer:
		return answer, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.life.Done():
		return cancelled, nil
	case <-c.stopped:
	}
	// The server gets the cancellation of the call, and normally withdraws its question then.
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.life.Done():
	case <-time.After(withdrawGrace):
	}
	return cancelled, nil
}

// queue gives a question to a call, and stops the time of each call, because no one knows which call asked.
func (s *Session) queue(asked *question) *Call {
	s.lock.Lock()
	defer s.lock.Unlock()
	c := s.asker()
	if c == nil {
		return nil
	}
	c.queued = append(c.queued, asked)
	if s.asking++; s.asking == 1 {
		for _, other := range s.calls {
			other.limit.halt()
		}
	}
	select {
	case c.arrived <- struct{}{}:
	default:
	}
	return c
}

// answeredQuestion forgets a question that is answered or withdrawn.
func (s *Session) answeredQuestion(c *Call, asked *question) {
	s.lock.Lock()
	defer s.lock.Unlock()
	c.queued = slices.DeleteFunc(c.queued, func(other *question) bool { return other == asked })
	if s.asking--; s.asking == 0 {
		for _, other := range s.calls {
			other.limit.run()
		}
	}
}
