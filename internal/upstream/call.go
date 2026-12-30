package upstream

import (
	"context"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/store"
)

// A test shortens this. It is how long a server has to end a question of a call that is cancelled or expired.
var withdrawGrace = time.Second

// Request is one call of a tool.
type Request struct {
	Tool      string
	Arguments any
	// Responses and State continue a call of a server with the new protocol, which ended with a question.
	Responses mcp.InputResponseMap
	State     string
}

// Call is a call that runs at a server. It has a life of its own, because a question can outlast a request.
type Call struct {
	session *Session
	token   string
	cancel  context.CancelCauseFunc
	// stopped is closed when Beech cancels the call.
	stopped chan struct{}
	stop    sync.Once
	// done is closed when result and err are set.
	done   chan struct{}
	result *mcp.CallToolResult
	err    error
	// arrived has a value when a question can wait.
	arrived chan struct{}

	// session.lock is for these.
	queued []*question
	asked  *question
	// refused is why Beech does not give what the server asked for.
	refused error
	limit   limit

	reporting sync.Mutex
	report    func(*mcp.ProgressNotificationParams)
}

// limit is the time that a call has. It stands still while a person is asked.
type limit struct {
	timer *time.Timer // nil without a limit
	left  time.Duration
	since time.Time
}

func newLimit(left time.Duration, expire func()) limit {
	if left <= 0 {
		return limit{}
	}
	timer := time.AfterFunc(left, expire)
	timer.Stop()
	return limit{timer: timer, left: left}
}

func (l *limit) run() {
	if l.timer != nil {
		l.since = time.Now()
		l.timer.Reset(l.left)
	}
}

func (l *limit) halt() {
	if l.timer != nil && l.timer.Stop() {
		l.left -= time.Since(l.since)
	}
}

// Start calls one tool. report gets the progress of the call, and without it the server is asked for none.
func (s *Session) Start(request Request, report func(*mcp.ProgressNotificationParams)) *Call {
	ctx, cancel := context.WithCancelCause(s.life)
	c := &Call{
		session: s, cancel: cancel, report: report,
		stopped: make(chan struct{}), done: make(chan struct{}), arrived: make(chan struct{}, 1),
	}
	fail := func(err error) *Call {
		c.err = err
		cancel(nil)
		close(c.done)
		return c
	}
	if !s.allows(request.Tool) {
		return fail(s.fail(Filtered, "does not offer the tool %q: its definition leaves it out", request.Tool))
	}
	release := func() {}
	if s.link.hold != nil {
		release = s.link.hold()
	}

	s.lock.Lock()
	defer s.lock.Unlock()
	if s.closed {
		release()
		return fail(s.fail(Ended, "is being closed"))
	}
	limited, expire := context.WithCancelCause(ctx)
	s.started++
	c.token = "beech-" + strconv.Itoa(s.started)
	c.limit = newLimit(s.server.Definition.ToolTimeout, func() { expire(context.DeadlineExceeded) })
	if s.asking == 0 {
		c.limit.run()
	}
	s.calls = append(s.calls, c)
	params := &mcp.CallToolParams{
		Name: request.Tool, Arguments: request.Arguments, InputResponses: request.Responses, RequestState: request.State,
	}
	if report != nil {
		params.SetProgressToken(c.token)
	}
	s.running.Go(func() {
		defer release()
		seen := &probe{}
		started := time.Now()
		result, err := s.client.CallTool(context.WithValue(limited, probeKey{}, seen), params)
		c.result, c.err = s.outcome(ctx, limited, c, seen, result, err)
		outcome := store.ActivityResult(c.err)
		if c.result != nil && c.result.IsError {
			outcome = store.ActivityFailed
		}
		c.finish()
		close(c.done)
		store.RecordActivityAt(s.home, store.UpstreamCall, outcome, started)
	})
	return c
}

func (s *Session) outcome(
	ctx, limited context.Context, c *Call, seen *probe, result *mcp.CallToolResult, err error,
) (*mcp.CallToolResult, error) {
	s.lock.Lock()
	refused := c.refused
	s.lock.Unlock()
	switch {
	case refused != nil:
		return nil, refused
	case err != nil:
		return nil, s.lost(ctx, limited, s.server.Definition.ToolTimeout, seen, err, seen.unreceived())
	case !result.NeedsInput():
		return result, nil
	}
	// A server with the new protocol ended the call with what it needs.
	requests, err := s.questions(result.InputRequests)
	if err != nil {
		return nil, err
	}
	return &mcp.CallToolResult{InputRequests: requests, RequestState: result.RequestState}, nil
}

// finish takes an ended call from the session, so that it gets no question and no progress.
func (c *Call) finish() {
	s := c.session
	s.lock.Lock()
	s.calls = slices.DeleteFunc(s.calls, func(other *Call) bool { return other == c })
	c.limit.halt()
	s.lock.Unlock()
	c.Report(nil)
	c.cancel(nil)
}

// Next returns the next question or the result. waiting means that the call still runs, and else it has ended.
func (c *Call) Next(ctx context.Context) (result *mcp.CallToolResult, waiting bool, err error) {
	for ended := false; ; {
		if params := c.ask(); params != nil {
			return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{QuestionKey: params}}, true, nil
		}
		if ended {
			return c.result, false, c.err
		}
		select {
		case <-c.arrived:
		case <-c.done:
			ended = true // a question that came before the end is still asked
		case <-ctx.Done():
			select {
			case <-c.done:
				ended = true
				continue
			default:
			}
			c.Cancel()
			return nil, false, ctx.Err()
		}
	}
}

// ask takes the oldest question that no person has yet.
func (c *Call) ask() *mcp.ElicitParams {
	c.session.lock.Lock()
	defer c.session.lock.Unlock()
	if c.asked != nil || len(c.queued) == 0 {
		return nil
	}
	c.asked, c.queued = c.queued[0], c.queued[1:]
	return c.asked.params
}

// Answer gives the server the answer to the question that Next returned.
func (c *Call) Answer(answer *mcp.ElicitResult) {
	c.session.lock.Lock()
	asked := c.asked
	c.asked = nil
	c.session.lock.Unlock()
	if asked != nil {
		asked.answer <- answer
	}
}

// Cancel cancels the call at the server, and does not wait for its end.
func (c *Call) Cancel() {
	c.stop.Do(func() { close(c.stopped) })
	c.cancel(nil)
}

// Expire tells the server that nobody answered, and cancels the call if it does not end by itself.
func (c *Call) Expire() {
	c.Answer(&mcp.ElicitResult{Action: actionCancel})
	select {
	case <-c.done:
	case <-time.After(withdrawGrace):
		c.Cancel()
	}
}

// Report changes who gets the progress. After it returns, nobody else gets any.
func (c *Call) Report(report func(*mcp.ProgressNotificationParams)) {
	c.reporting.Lock()
	defer c.reporting.Unlock()
	c.report = report
}

// progressed gives a progress message to the call that it belongs to.
func (s *Session) progressed(params *mcp.ProgressNotificationParams) {
	token, _ := params.ProgressToken.(string)
	s.lock.Lock()
	i := slices.IndexFunc(s.calls, func(c *Call) bool { return c.token == token })
	var found *Call
	if i >= 0 {
		found = s.calls[i]
	}
	s.lock.Unlock()
	if found == nil {
		return
	}
	found.reporting.Lock()
	defer found.reporting.Unlock()
	if found.report != nil {
		found.report(params)
	}
}
