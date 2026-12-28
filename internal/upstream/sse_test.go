package upstream

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/login"
	"github.com/valksor/beech/internal/testlogin"
)

// events is a server of the older SSE transport. It keeps what each request had. first can answer a request itself.
func events(t *testing.T, first func(http.ResponseWriter, *http.Request) bool, more ...func(*mcp.Server)) *site {
	t.Helper()
	served := mcp.NewSSEHandler(func(r *http.Request) *mcp.Server {
		server := garden(r.Header.Get("Authorization"))
		for _, add := range more {
			add(server)
		}
		return server
	}, nil)
	s := &site{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.lock.Lock()
		s.headers, s.paths = append(s.headers, r.Header.Clone()), append(s.paths, r.Method+" "+r.URL.Path)
		s.lock.Unlock()
		if first == nil || !first(w, r) {
			served.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(func() {
		s.CloseClientConnections() // the streams would else hold the end of the server
		s.Close()
	})
	return s
}

func sseRemote(url string, more map[string]any) map[string]any {
	result := remote(url, more)
	result["type"] = "sse"
	return result
}

// growing adds a tool that reports progress and one that asks a question.
func growing(server *mcp.Server) {
	object := map[string]any{"type": "object"}
	server.AddTool(&mcp.Tool{Name: "grow", InputSchema: object},
		func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			err := request.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
				ProgressToken: request.Params.GetProgressToken(), Progress: 1, Message: "sprouting",
			})
			return text("grown"), err
		})
	server.AddTool(&mcp.Tool{Name: "ask", InputSchema: object},
		func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			answer, err := request.Session.Elicit(ctx, &mcp.ElicitParams{
				Message: "Which bed?", RequestedSchema: map[string]any{"type": "object"},
			})
			if err != nil {
				return nil, err
			}
			return text("answered " + answer.Action), nil
		})
}

func TestSSECalls(t *testing.T) {
	started, ended := make(chan struct{}), make(chan struct{})
	garden := events(t, nil, growing, func(server *mcp.Server) {
		server.AddTool(&mcp.Tool{Name: "hold", InputSchema: map[string]any{"type": "object"}},
			func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				close(started)
				<-ctx.Done()
				close(ended)
				return nil, ctx.Err()
			})
	})
	view := shed(t, declarations{"almanac": sseRemote(garden.URL+"/sse", map[string]any{
		"headers": map[string]any{"Authorization": "Bearer ${TOKEN}", "X-Garden": "beds"},
	})}, nil)
	keep(t, view, "almanac", "TOKEN", planted, "")
	pool := NewPool(Events{})
	defer func() {
		if err := pool.Close(); err != nil {
			t.Error(err)
		}
	}()
	session, release, err := pool.Use(context.Background(), view, named(t, view, "almanac"), Modes{Form: true})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if got := reported(t, session); got.PID == 0 {
		t.Errorf("%+v", got)
	}

	var progress []string
	grown := session.Start(Request{Tool: "grow"}, func(p *mcp.ProgressNotificationParams) {
		progress = append(progress, p.Message)
	})
	result, waiting, err := grown.Next(context.Background())
	if err != nil || waiting || result.Content[0].(*mcp.TextContent).Text != "grown" {
		t.Fatalf("%v %v %+v", err, waiting, result)
	}
	if len(progress) != 1 || progress[0] != "sprouting" {
		t.Errorf("%q", progress)
	}

	asking := session.Start(Request{Tool: "ask"}, nil)
	result, waiting, err = asking.Next(context.Background())
	if err != nil || !waiting || result.InputRequests[QuestionKey] == nil {
		t.Fatalf("%v %v %+v", err, waiting, result)
	}
	asking.Answer(&mcp.ElicitResult{Action: "decline"})
	result, waiting, err = asking.Next(context.Background())
	if err != nil || waiting || result.Content[0].(*mcp.TextContent).Text != "answered decline" {
		t.Fatalf("%v %v %+v", err, waiting, result)
	}

	cancelled := session.Start(Request{Tool: "hold"}, nil)
	<-started
	cancelled.Cancel()
	if _, _, err := cancelled.Next(context.Background()); err == nil {
		t.Error("a cancelled call has a result")
	}
	select {
	case <-ended:
	case <-time.After(20 * time.Second):
		t.Error("the server did not get the cancel")
	}
	if got := call(t, session, "report"); got == "" {
		t.Error("the session does not work after a cancel")
	}

	headers, paths := garden.requests()
	for i, header := range headers {
		if header.Get("Authorization") != "Bearer "+planted || header.Get("X-Garden") != "beds" {
			t.Errorf("request %d, %s: %v", i, paths[i], header)
		}
	}
	onlyInCredentials(t)
}

// The schema of the question names itself, and the answer is checked against it. That must not end Beech.
func TestAQuestionThatNamesItself(t *testing.T) {
	garden := events(t, nil, growing, func(server *mcp.Server) {
		server.AddTool(&mcp.Tool{Name: "circle", InputSchema: map[string]any{"type": "object"}},
			func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				_, err := request.Session.Elicit(ctx, &mcp.ElicitParams{
					Message: "Which bed?", RequestedSchema: map[string]any{"type": "object", "$ref": "#"},
				})
				return nil, err
			})
	})
	view := shed(t, declarations{"almanac": sseRemote(garden.URL+"/sse", nil)}, nil)
	pool := NewPool(Events{})
	defer func() {
		if err := pool.Close(); err != nil {
			t.Error(err)
		}
	}()
	session, release, err := pool.Use(context.Background(), view, named(t, view, "almanac"), Modes{Form: true})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	asking := session.Start(Request{Tool: "circle"}, nil)
	if _, waiting, err := asking.Next(context.Background()); err != nil || !waiting {
		t.Fatalf("no question: %v", err)
	}
	asking.Answer(&mcp.ElicitResult{Action: "accept", Content: map[string]any{"bed": "rose"}})
	if result, _, err := asking.Next(context.Background()); err == nil && !result.IsError {
		t.Errorf("the answer passed: %+v", result)
	}
	if result, _, err := session.Start(Request{Tool: "grow"}, nil).Next(context.Background()); err != nil || result.IsError {
		t.Errorf("the next call: %v %+v", err, result)
	}
}

func TestSSEServerThatEnds(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	garden := events(t, nil, func(server *mcp.Server) {
		server.AddTool(&mcp.Tool{Name: "hang", InputSchema: map[string]any{"type": "object"}},
			func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				close(started)
				// The end of the stream does not end this context, so the test ends the tool.
				select {
				case <-ctx.Done():
				case <-release:
				}
				return text("late"), nil
			})
	})
	// Before the server closes, because cleanups run in the reverse order.
	t.Cleanup(func() { close(release) })
	view := shed(t, declarations{"almanac": sseRemote(garden.URL+"/sse", nil)}, nil)
	session := connect(t, view, "almanac")
	hanging := session.Start(Request{Tool: "hang"}, nil)
	<-started
	garden.CloseClientConnections()
	_, _, err := hanging.Next(context.Background())
	_ = checked(t, err, Ended, "ended")
	if !session.Ended() {
		t.Error("the connection still takes calls")
	}
}

func TestSSEAddresses(t *testing.T) {
	other := events(t, nil)
	// named answers the stream with another address for the messages.
	named := func(address string) *site {
		return events(t, func(w http.ResponseWriter, r *http.Request) bool {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "event: endpoint\ndata: "+address+"\n\n")
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			<-r.Context().Done()
			return true
		})
	}
	foreign := named(other.URL + "/messages")
	user := named("http://gardener@127.0.0.1:1/messages")
	away := events(t, func(w http.ResponseWriter, r *http.Request) bool {
		http.Redirect(w, r, other.URL+"/sse", http.StatusTemporaryRedirect)
		return true
	})
	token := map[string]any{"headers": map[string]any{"Authorization": "Bearer ${TOKEN}"}}
	view := shed(t, declarations{
		"foreign": sseRemote(foreign.URL+"/sse", token),
		"user":    sseRemote(user.URL+"/sse", token),
		"away":    sseRemote(away.URL+"/sse", token),
	}, nil)
	for _, name := range []string{"foreign", "user", "away"} {
		keep(t, view, name, "TOKEN", planted, "")
	}
	_ = failure(t, view, "foreign", NotReachable, "names another origin than "+foreign.URL)
	_ = failure(t, view, "user", NotReachable, "names another origin than "+user.URL)
	_ = failure(t, view, "away", NotReachable, "redirects out of the origin "+away.URL)
	if headers, paths := other.requests(); len(headers) != 0 {
		t.Errorf("the other origin got %v %v", paths, headers)
	}
	if headers, _ := foreign.requests(); len(headers) == 0 || headers[0].Get("Authorization") != "Bearer "+planted {
		t.Errorf("the right server got %v", headers)
	}
}

func TestSSEFailures(t *testing.T) {
	refused := events(t, func(w http.ResponseWriter, _ *http.Request) bool {
		w.WriteHeader(http.StatusUnauthorized)
		return true
	})
	silent := events(t, func(_ http.ResponseWriter, r *http.Request) bool {
		<-r.Context().Done()
		return true
	})
	view := shed(t, declarations{
		"login":  sseRemote(refused.URL+"/sse", nil),
		"silent": sseRemote(silent.URL+"/sse", map[string]any{"startup_timeout_sec": 0.3}),
	}, nil)
	_ = failure(t, view, "login", LoginNeeded, "401", "beech server login login")
	started := time.Now()
	_ = failure(t, view, "silent", NotReachable, "did not answer in 0.3 seconds")
	if took := time.Since(started); took > 4*time.Second {
		t.Errorf("a server that never answers held Connect for %s", took)
	}
}

// A login goes to an SSE server too: the first request is the GET of the stream.
func TestSSELogin(t *testing.T) {
	g := testlogin.New(t)
	served := mcp.NewSSEHandler(func(*http.Request) *mcp.Server { return garden("") }, nil)
	g.Change(func(rules *testlogin.Rules) {
		// Without a token, the garden challenges as it does for each request.
		rules.First = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path != "/mcp" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "+testlogin.Access) {
				return false
			}
			served.ServeHTTP(w, r)
			return true
		}
	})
	view := shed(t, declarations{"almanac": sseRemote(g.URL, nil)}, nil)
	_ = failure(t, view, "almanac", LoginNeeded, "beech server login almanac")

	server := named(t, view, "almanac")
	target, err := LoginTarget(context.Background(), view, server)
	if err != nil || !target.Events {
		t.Fatal(err, target.Events)
	}
	attempt, err := login.Start(context.Background(),
		login.Config{Server: target.URL, Events: target.Events, Host: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := testlogin.Browse(attempt.Address); err != nil {
		t.Fatal(err)
	}
	result, err := attempt.Wait(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := attempt.Close(); err != nil {
		t.Fatal(err)
	}
	if err := login.Save(context.Background(), stored(t), LoginBinding(server), attempt.Service, result); err != nil {
		t.Fatal(err)
	}
	session := connect(t, view, "almanac")
	if got := call(t, session, "report"); got == "" {
		t.Error("no answer")
	}
	unleaked(t, g)
}
