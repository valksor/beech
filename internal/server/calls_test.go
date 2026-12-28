package server

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const intro = `Question of the MCP server "beds" of beds@shed, not of Beech:` + "\n"

// both runs the test for each pair of versions, of the client and of a stdio server, and for each server over HTTP.
func both(t *testing.T, test func(t *testing.T, client string, l func() *lab, server string)) {
	t.Helper()
	for _, server := range versions {
		for _, client := range versions {
			t.Run("client "+client+" server "+server, func(t *testing.T) {
				test(t, client, func() *lab { return talkLab(t, server, nil) }, server)
			})
		}
		t.Run("client "+newProtocol+" server "+server+" over HTTP", func(t *testing.T) {
			test(t, newProtocol, func() *lab { return talkWeb(t, server) }, server)
		})
	}
}

func count(t *testing.T, l *lab, prefix string, want int) {
	t.Helper()
	if got := l.logged(prefix); len(got) != want {
		t.Errorf("%d lines %q and not %d: %v", len(got), prefix, want, got)
	}
}

func TestQuestions(t *testing.T) {
	both(t, func(t *testing.T, client string, lab func() *lab, server string) {
		l := lab()
		p := meet(t, l, client)
		for tag, reply := range map[string]*mcp.ElicitResult{
			"yes": accept("rose"), "no": {Action: "decline"}, "away": {Action: "cancel"},
		} {
			p.lock.Lock()
			p.reply = func(context.Context, *mcp.ElicitParams) *mcp.ElicitResult { return reply }
			p.lock.Unlock()
			got := p.talk(order{Tag: tag, Questions: 1})
			want := answerText(reply)
			contains(t, got, tag+" done: "+want)
			count(t, l, "answer "+tag+" 1 "+want, 1)
		}
		asked := p.asked()
		if len(asked) != 3 || !strings.HasPrefix(asked[0].Message, intro+"Which bed, ") || asked[0].Mode != "form" ||
			asked[0].RequestedSchema == nil {
			t.Errorf("asked: %+v", asked)
		}
		p.lock.Lock()
		p.reply = nil
		p.lock.Unlock()

		// Two questions one after the other in one call.
		contains(t, p.talk(order{Tag: "two", Questions: 2}), "Which bed, two 1?", "Which bed, two 2?")
		count(t, l, "answer two", 2)
		// A server with the old protocol runs the tool once, and one with the new protocol once for each round.
		runs := 1
		if server == newProtocol {
			runs = 3
		}
		count(t, l, "run two", runs)

		// Two calls that both ask: each answer goes to its question.
		first := p.start(context.Background(), params("write_beds", order{Tag: "left", Questions: 2, Meet: true}))
		second := p.start(context.Background(), params("write_beds", order{Tag: "right", Questions: 2, Meet: true}))
		for tag, done := range map[string]<-chan string{"left": first, "right": second} {
			got := await(t, done)
			contains(t, got, tag+" done: ")
			for number := 1; number <= 2; number++ {
				count(t, l, fmt.Sprintf(`answer %s %d accept {"bed":"Which bed, %s %d?"}`, tag, number, tag, number), 1)
			}
		}
		count(t, l, "meta", 0)
		// One connection serves all these calls. A server over HTTP is not started.
		if pids := l.pids(""); len(pids) > 1 {
			t.Errorf("the calls started more than one server: %v", pids)
		}
	})
}

func TestProgress(t *testing.T) {
	both(t, func(t *testing.T, client string, lab func() *lab, server string) {
		l := lab()
		p := meet(t, l, client)
		send := func(tag string, token any, more order) <-chan string {
			more.Tag, more.Progress = tag, 20
			call := params("write_beds", more)
			call.Meta = mcp.Meta{"garden/session": "of the client"}
			if token != nil {
				call.Meta["progressToken"] = token
			}
			return p.start(context.Background(), call)
		}
		left := send("left", "a", order{Meet: true})
		right := send("right", 7, order{Meet: true})
		contains(t, await(t, left), "left done")
		contains(t, await(t, right), "right done")
		waitFor(t, "40 progress messages", func() bool { return len(p.reported()) >= 40 })
		got := map[string][]string{}
		for _, message := range p.reported() {
			token := fmt.Sprint(message.ProgressToken)
			got[token] = append(got[token], fmt.Sprintf("%s %v/%v", message.Message, message.Progress, message.Total))
		}
		for token, tag := range map[string]string{"a": "left", "7": "right"} {
			var want []string
			for i := 1; i <= 20; i++ {
				want = append(want, fmt.Sprintf("%s %d %d/20", tag, i, i))
			}
			if !slices.Equal(got[token], want) {
				t.Errorf("%s: %v", tag, got[token])
			}
		}
		// The messages arrive before the result, also the last one.
		p.lock.Lock()
		p.progress = nil
		p.lock.Unlock()
		contains(t, await(t, send("none", nil, order{})), "none done")
		count(t, l, "token none", 0)
		count(t, l, "token left", 1)
		// Nothing else of the _meta of the client goes to the server.
		count(t, l, "meta left garden", 0)
		count(t, l, "meta none", 0)

		// After a question, the progress goes on with the token of the repeated call.
		contains(t, await(t, send("asked", "b", order{Questions: 1})), "asked done")
		waitFor(t, "the progress of the call with a question", func() bool { return len(p.reported()) >= 20 })
		for _, message := range p.reported() {
			if message.ProgressToken != "b" {
				t.Errorf("another token: %+v", message)
			}
		}

		// Progress after the end of its call is dropped.
		contains(t, await(t, send("ended", "c", order{Late: true})), "ended done")
		l.signal("late")
		l.waitLogged("late sent", 1)
		// The answer of this call comes after the late message, so Beech has read that.
		contains(t, await(t, send("after", "d", order{})), "after done")
		waitFor(t, "the progress of the last call", func() bool {
			return slices.ContainsFunc(p.reported(), func(m *mcp.ProgressNotificationParams) bool { return m.Message == "after 20" })
		})
		for _, message := range p.reported() {
			if message.Message == "too late" {
				t.Errorf("progress after the end of the call: %+v", message)
			}
		}
	})
}

func TestCancellation(t *testing.T) {
	both(t, func(t *testing.T, client string, lab func() *lab, server string) {
		l := lab()
		p := meet(t, l, client)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		gone := p.start(ctx, params("write_beds", order{Tag: "gone", Wait: true}))
		stays := p.start(context.Background(), params("write_beds", order{Tag: "stays", Wait: true}))
		l.waitLogged("waiting gone", 1)
		l.waitLogged("waiting stays", 1)
		cancel()
		contains(t, await(t, gone), "context canceled")
		l.waitLogged("cancelled gone", 1)
		l.signal("release-stays")
		contains(t, await(t, stays), "stays done")
		count(t, l, "cancelled stays", 0)
		contains(t, p.talk(order{Tag: "next"}), "next done")
		if pids := l.pids(""); len(pids) > 1 {
			t.Errorf("the next call started another server: %v", pids)
		}
	})
}

func TestCancellationDuringTheList(t *testing.T) {
	for _, server := range versions {
		t.Run(server, func(t *testing.T) {
			l := talkLab(t, server, nil)
			p := meet(t, l, newProtocol)
			contains(t, p.talk(order{Tag: "first"}), "first done")
			lists := len(l.logged("list"))
			l.signal("slow-list")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := p.start(ctx, params(callRead, order{Tag: "listed"}))
			l.waitLogged("list", lists+1)
			cancel()
			contains(t, await(t, done), "context canceled")
			l.waitLogged("cancelled list", 1)
			l.signal("release-list")
			contains(t, p.outcome(context.Background(), params(callRead, order{Tag: "next"})), "next done")
			count(t, l, "run listed", 0)
			count(t, l, "start", 1)
		})
	}
}

func TestCancellationDuringAConnect(t *testing.T) {
	l := talkLab(t, newProtocol, nil)
	l.signal("slow-talk-new")
	p := meet(t, l, newProtocol)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := p.start(ctx, params("write_beds", order{Tag: "early"}))
	l.waitLogged("start", 1)
	cancel()
	contains(t, await(t, done), "context canceled")
	l.signal("go")
	// The start went on, so the next call uses it.
	contains(t, p.talk(order{Tag: "next"}), "next done")
	count(t, l, "start", 1)
	count(t, l, "run early", 0)
}

func TestCancellationWhileAPersonIsAsked(t *testing.T) {
	for _, server := range versions {
		t.Run("client with the old protocol, server "+server, func(t *testing.T) {
			l := talkLab(t, server, nil)
			p := meet(t, l, oldVersion)
			asked := make(chan struct{})
			release := make(chan struct{})
			defer close(release)
			p.reply = func(context.Context, *mcp.ElicitParams) *mcp.ElicitResult {
				close(asked)
				<-release
				return accept("late")
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := p.start(ctx, params("write_beds", order{Tag: "gone", Questions: 1}))
			select {
			case <-asked:
			case <-time.After(20 * time.Second):
				t.Fatal("no question")
			}
			cancel()
			contains(t, await(t, done), "context canceled")
			if server == oldVersion {
				l.waitLogged("cancelled gone", 1)
			}
			contains(t, p.talk(order{Tag: "next"}), "next done")
			count(t, l, "start", 1)
		})
	}
	t.Run("the repeated call of a client with the new protocol", func(t *testing.T) {
		l := talkLab(t, oldVersion, nil)
		p := byHand(t, l)
		call := p.question("write_beds", order{Tag: "gone", Questions: 1, Wait: true})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := p.start(ctx, call)
		l.waitLogged("waiting gone", 1)
		cancel()
		contains(t, await(t, done), "context canceled")
		l.waitLogged("cancelled gone", 1)
		contains(t, p.talk(order{Tag: "next"}), "next done")
		count(t, l, "start", 1)
	})
}

func TestAClientWithoutQuestions(t *testing.T) {
	for _, server := range versions {
		for name, modes := range map[string]*mcp.ElicitationCapabilities{
			"no questions": nil, "only form": {Form: &mcp.FormElicitationCapabilities{}},
		} {
			t.Run(server+" "+name, func(t *testing.T) {
				l := talkLab(t, server, nil)
				p := &person{}
				options := p.options(false)
				if modes == nil {
					options.Capabilities, options.ElicitationHandler = &mcp.ClientCapabilities{}, nil
				} else {
					options.Capabilities.Elicitation = modes
				}
				p.toolClient = connectAs(t, l.caller, options, oldVersion)
				refusal := "asked a question that the client cannot show to a person"
				// A server that respects what it is told learns that the client cannot answer.
				// Before the other orders, after which this server thinks that the client can.
				if server == oldVersion && modes == nil {
					contains(t, p.talk(order{Tag: "kind", Questions: 1}), "error: ", "does not support elicitation")
					count(t, l, "failed kind client does not support elicitation", 1)
				}
				address := order{Tag: "address", Questions: 1, Address: planned, Anyway: true}
				contains(t, p.talk(address), "error: ", refusal)
				count(t, l, fmt.Sprintf("asks address form=%t url=false", modes != nil), 1)
				plain := p.talk(order{Tag: "plain", Questions: 1, Anyway: true})
				if modes != nil {
					contains(t, plain, "plain done: accept")
					return
				}
				contains(t, plain, "error: ", refusal)
				count(t, l, "answer", 0)
				contains(t, p.talk(order{Tag: "next"}), "next done")
			})
		}
	}
}

func TestQuestionsForAnAddress(t *testing.T) {
	for _, server := range versions {
		for _, client := range versions {
			t.Run("client "+client+" server "+server, func(t *testing.T) {
				l := talkLab(t, server, nil)
				p := meet(t, l, client)
				contains(t, p.talk(order{Tag: "web", Questions: 1, Address: planned}), "web done: accept")
				if asked := p.asked(); len(asked) != 1 || asked[0].URL != planned || asked[0].Mode != "url" ||
					asked[0].Message != intro+"Sign the plan, web" {
					t.Errorf("asked: %+v", asked)
				}
				// A server with the old protocol also says that the person is done.
				if server == oldVersion {
					waitFor(t, "the person to be done", func() bool {
						p.lock.Lock()
						defer p.lock.Unlock()
						return slices.Equal(p.completed, []string{"web"})
					})
				}
				for _, address := range []string{"file:///etc/hosts", "garden://bed", "javascript:alert(1)"} {
					got := p.talk(order{Tag: "bad", Questions: 1, Address: address})
					contains(t, got, "error: ", "asked to open an address that is not http or https")
					if strings.Contains(got, address) {
						t.Errorf("the address is in the error: %s", got)
					}
				}
				if len(p.asked()) != 1 {
					t.Errorf("the person got a bad address: %+v", p.asked())
				}
			})
		}
	}
}

func TestSamplingAndRootsAreRefused(t *testing.T) {
	for _, server := range versions {
		for _, ask := range []string{"sampling", "roots"} {
			t.Run(server+" "+ask, func(t *testing.T) {
				l := talkLab(t, server, nil)
				p := meet(t, l, newProtocol)
				contains(t, p.talk(order{Tag: "more", Ask: ask}), "error: ", ask, "which Beech does not give")
				if server == oldVersion {
					l.waitLogged("cancelled more", 1)
				}
				contains(t, p.talk(order{Tag: "next"}), "next done")
				count(t, l, "start", 1)
			})
		}
	}
}

func TestStatesOfAWaitingCall(t *testing.T) {
	l := talkLab(t, oldVersion, nil)
	p := byHand(t, l)
	call := p.question("write_beds", order{Tag: "one", Questions: 1})
	with := func(edit func(*mcp.CallToolParams)) string {
		copied := *call
		edit(&copied)
		return p.outcome(context.Background(), &copied)
	}
	unknown, other := "unknown, used or expired: call the tool again", "another tool or other arguments: call the tool again"
	contains(t, with(func(c *mcp.CallToolParams) { c.RequestState = "wait.nothing" }), "error: ", unknown)
	contains(t, with(func(c *mcp.CallToolParams) { c.RequestState = "nothing" }), "error: ", unknown)
	contains(t, with(func(c *mcp.CallToolParams) {
		c.Arguments = map[string]any{"tool": "beds__talk", "arguments": order{Tag: "two", Questions: 1}}
	}), "error: ", other)
	contains(t, with(func(c *mcp.CallToolParams) {
		c.Arguments = map[string]any{"tool": "beds__look", "arguments": order{Tag: "one", Questions: 1}}
	}), "error: ", other)
	contains(t, with(func(c *mcp.CallToolParams) { c.Name = callRead }), "error: ", other)
	// None of these took the waiting call, and the order of the keys does not count.
	contains(t, with(func(c *mcp.CallToolParams) {
		c.Arguments = map[string]any{"arguments": map[string]any{"questions": 1, "tag": "one"}, "tool": "beds__talk"}
	}), `one done: accept {"bed":"rose"}`)
	contains(t, p.outcome(context.Background(), call), "error: ", unknown)
	count(t, l, "run one", 1)
}

func TestAWaitingCallExpires(t *testing.T) {
	old := askLimit
	askLimit = 100 * time.Millisecond
	t.Cleanup(func() { askLimit = old })
	l := talkLab(t, oldVersion, nil)
	p := byHand(t, l)
	call := p.question("write_beds", order{Tag: "late", Questions: 1, Wait: true})
	l.waitLogged(`answer late 1 cancel null`, 1)
	l.waitLogged("cancelled late", 1)
	contains(t, p.outcome(context.Background(), call), "error: ", "unknown, used or expired: call the tool again")
	count(t, l, "run late", 1)
}

func TestStatesOfAServerWithTheNewProtocol(t *testing.T) {
	l := talkLab(t, newProtocol, nil)
	p := byHand(t, l)
	call := p.question("write_beds", order{Tag: "one", Questions: 1})
	with := func(edit func(*mcp.CallToolParams)) string {
		copied := *call
		edit(&copied)
		return p.outcome(context.Background(), &copied)
	}
	other := "another tool or other arguments: call the tool again"
	contains(t, with(func(c *mcp.CallToolParams) { c.RequestState = "pass.!" }), "error: ", "unknown, used or expired")
	contains(t, with(func(c *mcp.CallToolParams) {
		c.Arguments = map[string]any{"tool": "beds__talk", "arguments": order{Tag: "two", Questions: 1}}
	}), "error: ", other)
	contains(t, with(func(c *mcp.CallToolParams) { c.Name = callRead }), "error: ", other)
	count(t, l, "run one", 1)
	contains(t, p.outcome(context.Background(), call), `one done: accept {"bed":"rose"}`)
	count(t, l, "run one", 2)
}

func TestAGateBetweenQuestionAndAnswer(t *testing.T) {
	for name, change := range map[string]struct {
		beech   string
		change  func(l *lab)
		refusal string
	}{
		"the rule turns the server off": {"write_beds", func(l *lab) { l.rule = off }, "is not available"},
		"the role loses write access": {
			"write_beds", func(l *lab) { l.roles = `"default":{"all":true}` }, "is not available",
		},
		// The call has passed the live list, and a server can be unable to list its tools while it asks.
		"the server takes its mark back": {callRead, func(l *lab) { l.signal("unmarked") }, ""},
		"the approval goes away":         {callRead, func(l *lab) { l.approvals = nil }, "is not a read-only tool"},
		"an unrelated change":            {"write_beds", func(l *lab) { l.roles = `"other":{"all":true}` }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			l := talkLab(t, oldVersion, nil)
			noWatch(t)
			p := byHand(t, l)
			call := p.question(change.beech, order{Tag: "asked", Questions: 1, Wait: true})
			l.signal("release-asked")
			change.change(l)
			l.configure()
			got := p.outcome(context.Background(), call)
			if change.refusal == "" {
				contains(t, got, `asked done: accept {"bed":"rose"}`)
				return
			}
			contains(t, got, "error: ", change.refusal)
			if l.rule == off {
				l.waitWithdrawn("asked")
			} else {
				// The server sees the cancellation of the call that waits for the answer.
				l.waitLogged("cancelled asked", 1)
			}
			count(t, l, "answer asked 1 accept", 0)
			count(t, l, "run asked", 1)
		})
	}
}

// waitWithdrawn is for a server that is turned off. Its connection closes at the same time, so the end of its question
// can reach it before the cancellation of the call.
func (l *lab) waitWithdrawn(tag string) {
	l.t.Helper()
	waitFor(l.t, "the end of the question of "+tag, func() bool {
		return len(l.logged("cancelled "+tag))+len(l.logged("answer "+tag+" 1 cancel"))+len(l.logged("failed "+tag)) > 0
	})
}

// A server that is turned off cancels its waiting calls, also when no call is repeated.
func TestAServerThatGoesCancelsItsWaitingCalls(t *testing.T) {
	l := talkLab(t, oldVersion, nil)
	shortWatch(t)
	p := byHand(t, l)
	p.question("write_beds", order{Tag: "asked", Questions: 1})
	l.rule = off
	l.configure()
	l.waitWithdrawn("asked")
}

func TestAValueChangesBetweenQuestionAndAnswer(t *testing.T) {
	l := talkLab(t, oldVersion, map[string]any{"env": map[string]any{"GARDEN_KEY": "${GARDEN_KEY:-none}"}})
	p := byHand(t, l)
	call := p.question("write_beds", order{Tag: "asked", Questions: 1})
	l.keep("beds", "GARDEN_KEY", "another-garden-key")
	contains(t, p.outcome(context.Background(), call), `asked done: accept {"bed":"rose"}`)
	count(t, l, "run asked", 1)
	count(t, l, "start", 2)
}

// Many small servers do one thing at a time, so they cannot list their tools while a call runs or a person is asked.
func TestAServerThatDoesOneThingAtATime(t *testing.T) {
	l := talkLab(t, oldVersion, map[string]any{"startup_timeout_sec": 2})
	l.signal("serial")
	for _, client := range versions {
		p := meet(t, l, client)
		for _, tool := range []string{"write_beds", callRead} {
			tag := strings.ReplaceAll(client+tool, "_", "-")
			contains(t, p.outcome(context.Background(), params(tool, order{Tag: tag, Questions: 2})), tag+" done: accept")
		}
	}
	p := meet(t, l, newProtocol)
	long := p.start(context.Background(), params("write_beds", order{Tag: "long", Wait: true}))
	l.waitLogged("waiting long", 1)
	next := p.start(context.Background(), params(callRead, order{Tag: "next"}))
	time.Sleep(2200 * time.Millisecond) // longer than the limit of a list, which is what is tested
	l.signal("release-long")
	contains(t, await(t, long), "long done")
	contains(t, await(t, next), "next done")
}

func TestTheTimeOfAPersonDoesNotCount(t *testing.T) {
	for _, server := range versions {
		t.Run(server, func(t *testing.T) {
			l := talkLab(t, server, map[string]any{"tool_timeout_sec": 0.4})
			p := meet(t, l, oldVersion)
			p.reply = func(context.Context, *mcp.ElicitParams) *mcp.ElicitResult {
				time.Sleep(600 * time.Millisecond) // longer than the limit, which is what is tested
				return accept("slow")
			}
			contains(t, p.talk(order{Tag: "thought", Questions: 2}), "thought done: ")
			// The server is timed again after the answer.
			contains(t, p.talk(order{Tag: "hung", Questions: 1, Wait: true}), "error: ", "did not answer in 0.4 seconds")
			l.waitLogged("cancelled hung", 1)
			contains(t, p.talk(order{Tag: "silent", Wait: true}), "error: ", "did not answer in 0.4 seconds")
		})
	}
}

func TestTheClientEndsWhileAPersonIsAsked(t *testing.T) {
	for name, end := range map[string]func(c *toolClient){
		"the input closes": func(c *toolClient) { _ = c.input.Close() },
		"the context ends": func(c *toolClient) { c.stop() },
	} {
		for _, client := range versions {
			t.Run(name+", client "+client, func(t *testing.T) {
				l := talkLab(t, oldVersion, nil)
				var p *person
				if client == oldVersion {
					p = meet(t, l, client)
					asked, release := make(chan struct{}), make(chan struct{})
					t.Cleanup(func() { close(release) })
					p.reply = func(context.Context, *mcp.ElicitParams) *mcp.ElicitResult {
						close(asked)
						<-release
						return accept("late")
					}
					p.start(context.Background(), params("write_beds", order{Tag: "asked", Questions: 1}))
					select {
					case <-asked:
					case <-time.After(20 * time.Second):
						t.Fatal("no question")
					}
				} else {
					p = byHand(t, l)
					p.question("write_beds", order{Tag: "asked", Questions: 1})
				}
				end(p.toolClient)
				select {
				case <-p.done:
				case <-time.After(20 * time.Second):
					t.Fatal("the server did not end")
				}
				for _, pid := range l.pids("") {
					if alive(pid) {
						t.Errorf("the process %d runs", pid)
					}
				}
			})
		}
	}
}

func TestAChangedList(t *testing.T) {
	// A server with the old protocol cannot announce a change over HTTP.
	for name, test := range map[string]func(t *testing.T) *lab{
		"stdio " + oldVersion:  func(t *testing.T) *lab { return talkLab(t, oldVersion, nil) },
		"stdio " + newProtocol: func(t *testing.T) *lab { return talkLab(t, newProtocol, nil) },
		"HTTP " + newProtocol:  func(t *testing.T) *lab { return talkWeb(t, newProtocol) },
	} {
		t.Run(name, func(t *testing.T) {
			l := test(t)
			c := connect(t, l.caller)
			catalog := func() string {
				list, err := c.session.ListTools(context.Background(), nil)
				if err != nil {
					t.Fatal(err)
				}
				for _, tool := range list.Tools {
					if tool.Name == "search" {
						return tool.Description
					}
				}
				return ""
			}
			contains(t, c.talk(order{Tag: "first"}), "first done")
			found := func() int { return c.find(map[string]any{"query": "grown", "kind": "tool"}).Total }
			if found() != 0 {
				t.Fatal("the tool is there already")
			}
			contains(t, catalog(), "- beds: 2 tools")
			// The catalog changes without a call of Beech.
			l.signal("grow")
			waitFor(t, "the count in the catalog", func() bool { return strings.Contains(catalog(), "- beds: 3 tools") })
			if found() != 1 {
				t.Error("search does not find the new tool")
			}
			reads := len(l.logged("list"))
			l.signal("burst")
			l.waitLogged("burst sent", 1)
			waitFor(t, "all tools of the burst", func() bool { return strings.Contains(catalog(), "- beds: 13 tools") })
			// Each read has one line for each page, and this server has one page.
			if got := len(l.logged("list")) - reads; got > 3 {
				t.Errorf("%d reads for 10 changes", got)
			}
		})
	}
}
