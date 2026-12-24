package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	oldVersion = "2025-11-25"
	// planned is where the questions of the talking server point.
	planned = "https://garden.example/plan?bed=1"
)

var versions = []string{oldVersion, newProtocol}

// talking says which of the test servers ask and report, and whether with the old protocol only.
func talking(name string) (old, talks bool) {
	return name == "talk-old", name == "talk-old" || name == "talk-new"
}

// order is what a test wants one call of the talking server to do.
type order struct {
	Tag       string `json:"tag"`
	Questions int    `json:"questions,omitempty"`
	Address   string `json:"address,omitempty"` // the question is for this address
	Anyway    bool   `json:"anyway,omitempty"`  // ask also a client that cannot answer
	Wait      bool   `json:"wait,omitempty"`    // after the questions, until the test releases the tag
	Progress  int    `json:"progress,omitempty"`
	Meet      bool   `json:"meet,omitempty"` // wait for a second call first
	Late      bool   `json:"late,omitempty"` // progress after the result, when the test says so
	Ask       string `json:"ask,omitempty"`  // "sampling" or "roots"
}

func form(tag string, number int) *mcp.ElicitParams {
	return &mcp.ElicitParams{
		Message: "Which bed, " + tag + " " + strconv.Itoa(number) + "?",
		RequestedSchema: map[string]any{
			"type": "object", "properties": map[string]any{"bed": map[string]any{"type": "string"}},
		},
	}
}

func (o order) question(number int) *mcp.ElicitParams {
	if o.Address == "" {
		return form(o.Tag, number)
	}
	return &mcp.ElicitParams{Mode: "url", Message: "Sign the plan, " + o.Tag, URL: o.Address, ElicitationID: o.Tag}
}

func answerText(answer *mcp.ElicitResult) string {
	content, err := json.Marshal(answer.Content)
	if err != nil {
		panic(err)
	}
	return answer.Action + " " + string(content)
}

// needed is what a server with the new protocol asks for besides a question.
//
//nolint:staticcheck // deprecated, but a server can still ask for it, and Beech has to refuse
func needed(ask string) mcp.InputRequest {
	if ask == "sampling" {
		return &mcp.CreateMessageParams{Messages: []*mcp.SamplingMessage{}, MaxTokens: 1}
	}
	return &mcp.ListRootsParams{}
}

// demand is the same for a server with the old protocol.
//
//nolint:staticcheck // deprecated, but a server can still ask for it, and Beech has to refuse
func demand(ctx context.Context, client *mcp.ServerSession, ask string) error {
	if ask == "sampling" {
		_, err := client.CreateMessage(ctx, &mcp.CreateMessageParams{MaxTokens: 1})
		return err
	}
	_, err := client.ListRoots(ctx, nil)
	return err
}

// talkServer asks questions, reports progress and changes its list, as the orders and the signals of the test say.
// "look" is read-only and does the same as "talk".
func talkServer(folder string, old bool) *mcp.Server {
	options := &mcp.ServerOptions{}
	if old {
		options.SupportedProtocolVersions = []string{oldVersion}
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "talk", Version: "1"}, options)
	object := map[string]any{"type": "object"}
	var lock sync.Mutex
	arrived, both := 0, make(chan struct{})
	handler := func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var o order
		if err := json.Unmarshal(request.Params.Arguments, &o); err != nil {
			return nil, err
		}
		note(folder, "run %s", o.Tag)
		for key := range request.Params.Meta {
			if !strings.HasPrefix(key, "io.modelcontextprotocol/") {
				note(folder, "meta %s %s", o.Tag, key)
			}
		}
		asks := request.ClientCapabilities().Elicitation
		note(folder, "asks %s form=%t url=%t", o.Tag, asks != nil && asks.Form != nil, asks != nil && asks.URL != nil)
		cancelled := func(err error) error {
			if ctx.Err() != nil {
				note(folder, "cancelled %s", o.Tag)
			}
			return err
		}
		if o.Meet {
			lock.Lock()
			if arrived++; arrived == 2 {
				close(both)
			}
			lock.Unlock()
			select {
			case <-both:
			case <-ctx.Done():
				return nil, cancelled(ctx.Err())
			}
		}
		if token := request.Params.GetProgressToken(); token != nil {
			note(folder, "token %s", o.Tag)
			for i := range o.Progress {
				if err := request.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
					ProgressToken: token, Progress: float64(i + 1), Total: float64(o.Progress),
					Message: o.Tag + " " + strconv.Itoa(i+1),
				}); err != nil {
					return nil, err
				}
			}
		}
		if o.Ask != "" {
			if !old {
				return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"it": needed(o.Ask)}}, nil
			}
			note(folder, "refused %s %t", o.Tag, demand(ctx, request.Session, o.Ask) != nil)
			<-ctx.Done()
			return nil, cancelled(ctx.Err())
		}
		var answers []string
		if old {
			if o.Anyway {
				request.Session.InitializeParams().Capabilities.Elicitation = &mcp.ElicitationCapabilities{
					Form: &mcp.FormElicitationCapabilities{}, URL: &mcp.URLElicitationCapabilities{},
				}
			}
			for i := range o.Questions {
				answer, err := request.Session.Elicit(ctx, o.question(i+1))
				if err != nil {
					note(folder, "failed %s %v", o.Tag, err)
					return nil, cancelled(err)
				}
				note(folder, "answer %s %d %s", o.Tag, i+1, answerText(answer))
				answers = append(answers, answerText(answer))
			}
			if o.Address != "" {
				if err := request.Session.NotifyElicitationComplete(ctx,
					&mcp.ElicitationCompleteParams{ElicitationID: o.Tag}); err != nil {
					return nil, err
				}
			}
		} else {
			// The state of this server has the answers that it got.
			if state := request.Params.RequestState; state != "" {
				if err := json.Unmarshal([]byte(state), &answers); err != nil {
					return nil, err
				}
				answer, ok := request.Params.InputResponses["mine"].(*mcp.ElicitResult)
				if !ok {
					note(folder, "failed %s no answer", o.Tag)
					return nil, context.Canceled
				}
				note(folder, "answer %s %d %s", o.Tag, len(answers)+1, answerText(answer))
				answers = append(answers, answerText(answer))
			}
			if len(answers) < o.Questions {
				state, err := json.Marshal(append([]string{}, answers...))
				if err != nil {
					return nil, err
				}
				return &mcp.CallToolResult{
					InputRequests: mcp.InputRequestMap{"mine": o.question(len(answers) + 1)}, RequestState: string(state),
				}, nil
			}
		}
		if o.Late {
			token, client := request.Params.GetProgressToken(), request.Session
			go func() {
				ctx, stop := context.WithTimeout(context.Background(), time.Minute)
				defer stop()
				if until(ctx, folder+"/late") {
					// A server over HTTP has no stream for it any more.
					_ = client.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
						ProgressToken: token, Progress: 1, Message: "too late",
					})
					note(folder, "late sent")
				}
			}()
		}
		if o.Wait {
			note(folder, "waiting %s", o.Tag)
			if !until(ctx, folder+"/release-"+o.Tag) {
				return nil, cancelled(ctx.Err())
			}
		}
		return &mcp.CallToolResult{Content: []mcp.Content{
			&mcp.TextContent{Text: o.Tag + " done: " + strings.Join(answers, "; ")},
		}}, nil
	}
	server.AddTool(&mcp.Tool{Name: "talk", InputSchema: object}, handler)
	server.AddTool(&mcp.Tool{
		Name: "look", InputSchema: object, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, handler)
	var one sync.Mutex
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
			// Such a server does nothing else while a call runs or waits for an answer.
			if exists(folder+"/serial") && (method == "tools/call" || method == "tools/list") {
				one.Lock()
				defer one.Unlock()
			}
			if method != "tools/list" {
				return next(ctx, method, request)
			}
			note(folder, "list")
			if exists(folder+"/slow-list") && !until(ctx, folder+"/release-list") {
				note(folder, "cancelled list")
				return nil, ctx.Err()
			}
			result, err := next(ctx, method, request)
			list, ok := result.(*mcp.ListToolsResult)
			if !ok || err != nil || !exists(folder+"/unmarked") {
				return result, err
			}
			changed := *list
			changed.Tools = nil
			for _, tool := range list.Tools {
				copied := *tool
				copied.Annotations = nil
				changed.Tools = append(changed.Tools, &copied)
			}
			return &changed, nil
		}
	})
	grow := func(name string) {
		server.AddTool(&mcp.Tool{Name: name, InputSchema: object}, handler)
	}
	go func() {
		ctx, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		if until(ctx, folder+"/grow") {
			grow("grown")
		}
		if until(ctx, folder+"/burst") {
			// Apart by more than the SDK collects, so that each sends its own notification.
			for i := range 10 {
				grow("burst" + strconv.Itoa(i))
				time.Sleep(15 * time.Millisecond)
			}
			note(folder, "burst sent")
		}
	}()
	return server
}

// talkLab is a lab whose server "beds" is the talking one, with one of the versions.
func talkLab(t *testing.T, version string, more map[string]any) *lab {
	t.Helper()
	name := "talk-new"
	if version == oldVersion {
		name = "talk-old"
	}
	return newLab(t, func(l *lab) map[string]any { return map[string]any{"beds": l.program(name, more)} })
}

// talkWeb is the same server over HTTP: with sessions for the old protocol, and without for the new one.
func talkWeb(t *testing.T, version string) *lab {
	t.Helper()
	var folder string
	ready := make(chan struct{})
	var served http.Handler
	server := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		<-ready
		served.ServeHTTP(out, r)
	}))
	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})
	l := newLab(t, func(*lab) map[string]any {
		return map[string]any{"beds": map[string]any{"type": "http", "url": server.URL}}
	})
	folder = l.folder
	talk := talkServer(folder, version == oldVersion)
	served = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return talk },
		&mcp.StreamableHTTPOptions{Stateless: version != oldVersion, PropagateRequestCancellation: true})
	close(ready)
	return l
}

// person is the client of a test, and the person at it.
type person struct {
	*toolClient
	lock      sync.Mutex
	questions []*mcp.ElicitParams
	progress  []*mcp.ProgressNotificationParams
	completed []string
	// reply answers each question. Without one, the answer is a bed with the text of the question.
	reply func(ctx context.Context, asked *mcp.ElicitParams) *mcp.ElicitResult
}

func accept(bed string) *mcp.ElicitResult {
	return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"bed": bed}}
}

// asked are the questions that the person got so far.
func (p *person) asked() []*mcp.ElicitParams {
	p.lock.Lock()
	defer p.lock.Unlock()
	return append([]*mcp.ElicitParams{}, p.questions...)
}

func (p *person) reported() []*mcp.ProgressNotificationParams {
	p.lock.Lock()
	defer p.lock.Unlock()
	return append([]*mcp.ProgressNotificationParams{}, p.progress...)
}

// options are those of a client that has both modes of questions. manual means that the test repeats the calls.
func (p *person) options(manual bool) *mcp.ClientOptions {
	return &mcp.ClientOptions{
		Capabilities: &mcp.ClientCapabilities{Elicitation: &mcp.ElicitationCapabilities{
			Form: &mcp.FormElicitationCapabilities{}, URL: &mcp.URLElicitationCapabilities{},
		}},
		MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: manual},
		ElicitationHandler: func(ctx context.Context, request *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			p.lock.Lock()
			p.questions = append(p.questions, request.Params)
			reply := p.reply
			p.lock.Unlock()
			if reply != nil {
				return reply(ctx, request.Params), nil
			}
			if request.Params.Mode == "url" {
				return &mcp.ElicitResult{Action: "accept"}, nil
			}
			_, asked, _ := strings.Cut(request.Params.Message, "\n")
			return accept(asked), nil
		},
		ProgressNotificationHandler: func(_ context.Context, request *mcp.ProgressNotificationClientRequest) {
			p.lock.Lock()
			defer p.lock.Unlock()
			p.progress = append(p.progress, request.Params)
		},
		ElicitationCompleteHandler: func(_ context.Context, request *mcp.ElicitationCompleteNotificationRequest) {
			p.lock.Lock()
			defer p.lock.Unlock()
			p.completed = append(p.completed, request.Params.ElicitationID)
		},
	}
}

func meet(t *testing.T, l *lab, version string) *person {
	t.Helper()
	p := &person{}
	p.toolClient = connectAs(t, l.caller, p.options(false), version)
	return p
}

// byHand is a client with the new protocol that repeats no call by itself.
func byHand(t *testing.T, l *lab) *person {
	t.Helper()
	p := &person{}
	p.toolClient = connectAs(t, l.caller, p.options(true), newProtocol)
	return p
}

func params(beech string, o order) *mcp.CallToolParams {
	tool := "beds__talk"
	if beech == callRead {
		tool = "beds__look"
	}
	return &mcp.CallToolParams{Name: beech, Arguments: map[string]any{"tool": tool, "arguments": o}}
}

// outcome calls the talking tool, and returns the text of the result, with "error: " for an error.
func (c *toolClient) outcome(ctx context.Context, call *mcp.CallToolParams) string {
	result, err := c.session.CallTool(ctx, call)
	switch {
	case err != nil:
		return "protocol error: " + err.Error()
	case result.IsError:
		return "error: " + said(result)
	}
	return said(result)
}

func (c *toolClient) talk(o order) string {
	c.t.Helper()
	return c.outcome(context.Background(), params("write_beds", o))
}

func (c *toolClient) start(ctx context.Context, call *mcp.CallToolParams) <-chan string {
	done := make(chan string, 1)
	go func() { done <- c.outcome(ctx, call) }()
	return done
}

// question calls, and expects that the answer is a question, which the returned call can be repeated for.
func (p *person) question(beech string, o order) *mcp.CallToolParams {
	p.t.Helper()
	call := params(beech, o)
	result, err := p.session.CallTool(context.Background(), call)
	if err != nil || result.IsError || result.RequestState == "" || len(result.InputRequests) != 1 {
		p.t.Fatalf("no question: %v %+v %s", err, result, said(result))
	}
	call.RequestState = result.RequestState
	call.InputResponses = mcp.InputResponseMap{}
	for key := range result.InputRequests {
		call.InputResponses[key] = accept("rose")
	}
	return call
}
