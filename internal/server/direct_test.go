package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/testrepo"
	"github.com/valksor/beech/internal/upstream"
)

// give writes a file that a test server reads.
func (l *lab) give(name, content string) {
	l.t.Helper()
	testrepo.Write(l.t, l.folder, map[string]string{name: content})
}

// check saves the tool list of each server, as "beech server check" does.
func (l *lab) check(names ...string) {
	l.t.Helper()
	view := catalog.Resolve(l.caller)
	for _, name := range names {
		server, err := view.Server(name, false)
		if err != nil {
			l.t.Fatal(err)
		}
		connection, err := upstream.Connect(context.Background(), view, server)
		if err != nil {
			l.t.Fatal(err)
		}
		if err := connection.Close(); err != nil {
			l.t.Fatal(err)
		}
	}
}

// direct is a client of the lab that gets each tool of a server as a tool of Beech.
func direct(t *testing.T, l *lab) *toolClient {
	t.Helper()
	caller := l.caller
	caller.Direct = true
	return connect(t, caller)
}

func (c *toolClient) toolList() map[string]*mcp.Tool {
	c.t.Helper()
	list, err := c.session.ListTools(context.Background(), nil)
	if err != nil {
		c.t.Fatal(err)
	}
	result := map[string]*mcp.Tool{}
	for _, tool := range list.Tools {
		result[tool.Name] = tool
	}
	return result
}

// ran calls a direct tool, and expects a result with the parts.
func (c *toolClient) ran(name string, parts ...string) {
	c.t.Helper()
	result := c.invoke(name, map[string]any{})
	if result.IsError {
		c.t.Fatalf("%s: %s", name, said(result))
	}
	contains(c.t, said(result), parts...)
}

// stopped calls a direct tool, and expects an error with the parts.
func (c *toolClient) stopped(name string, parts ...string) {
	c.t.Helper()
	result := c.invoke(name, map[string]any{})
	if !result.IsError {
		c.t.Fatalf("%s ran: %s", name, said(result))
	}
	contains(c.t, said(result), parts...)
}

func asJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestDirectToolsOfEachServer(t *testing.T) {
	var web *web
	l := newLab(t, func(l *lab) map[string]any {
		web = newWeb(t, l.folder, nil)
		return map[string]any{
			"beds":  l.program("beds", nil),
			"pots":  l.program("pots", nil),
			"quiet": l.program("quiet", nil),
			"web":   map[string]any{"type": "http", "url": web.URL},
		}
	})
	l.added("shed", "shed")
	l.rule = `"packages":["beds@shed"],"items":["server/shed"]`
	l.approvals["web"], l.approvals["server/shed"] = `["look"]`, `["look"]`
	l.configure()
	l.check("beds", "pots", "web", "shed")
	l.rule = `"packages":["beds@shed"],"items":["server/shed"],"off":["beds@shed/server/pots"]`
	l.configure()
	starts, lists := len(l.logged("start")), len(l.logged("list"))

	listed(t, connect(t, l.caller), "call_read", "execute", "load", "search",
		"write_beds", "write_quiet", "write_shed", "write_web")
	tools := direct(t, l).toolList()
	var want []string
	// The 14 tools of the garden. Two of them have a short form, because of the dot in the name.
	for _, server := range []string{"beds", "shed", "web"} {
		for _, tool := range []string{
			"a__b", "big", "count", "data", "die", "dig", "fail", "herb_pick_" + hashOf("herb.pick"), "hold", "look", "meet",
			"seed_row", "seed_row_" + hashOf("seed.row"), "wire",
		} {
			want = append(want, server+"__"+tool)
		}
		look := tools[server+"__look"]
		if look == nil || look.Description != "Look at the beds" ||
			asJSON(t, look.InputSchema) != `{"properties":{"bed":{"type":"string"}},"type":"object"}` {
			t.Errorf("%s__look: %+v", server, look)
		}
	}
	want = append(want, "load", "search")
	slices.Sort(want)
	if got := slices.Sorted(maps.Keys(tools)); !slices.Equal(got, want) {
		t.Errorf("tools: %v\nwant: %v", got, want)
	}

	l.roles = `"reader":{"all":true}`
	l.configure()
	reader := l.caller
	reader.Role, reader.Direct = "reader", true
	listed(t, connect(t, reader), "beds__look", "load", "search", "shed__look", "web__look")
	if len(l.logged("start")) != starts || len(l.logged("list")) != lists {
		t.Errorf("a list contacts a server: %v", l.logged(""))
	}
}

// changes connects a direct client with the old protocol, which gets each notification without a subscription. The
// function checks if there was a notification since its last call. Their number says nothing: the SDK joins the changes
// of a short time, and a busy computer can take longer for one list.
func changes(t *testing.T, l *lab) (*toolClient, func(want bool)) {
	t.Helper()
	caller := l.caller
	caller.Direct = true
	return counted(t, caller)
}

// counted is changes for any caller.
func counted(t *testing.T, caller catalog.Caller) (*toolClient, func(want bool)) {
	t.Helper()
	var count atomic.Int32
	c := connectAs(t, caller, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { count.Add(1) },
	}, oldVersion)
	var before int32
	return c, func(want bool) {
		t.Helper()
		if want {
			waitFor(t, "a notification", func() bool { return count.Load() > before })
		}
		// Longer than the SDK collects changes, so that a further notification is here.
		last := int32(-1)
		for now := count.Load(); now != last; now = count.Load() {
			last = now
			time.Sleep(50 * time.Millisecond)
		}
		if !want && last != before {
			t.Errorf("%d notifications without a change", last-before)
		}
		before = last
	}
}

func TestDirectToolsAppear(t *testing.T) {
	l := newLab(t, func(l *lab) map[string]any {
		return map[string]any{"beds": l.program("beds", nil), "pots": l.program("pots", nil)}
	})
	shortWatch(t)
	c, notified := changes(t, l)
	listed(t, c, "load", "search")

	if got := c.load(map[string]any{"name": "beds"}); got.IsError {
		t.Fatalf("load: %s", said(got))
	}
	// The tools are there when load has answered.
	if tools := c.toolList(); tools["beds__look"] == nil || tools["pots__look"] != nil {
		t.Errorf("after load: %v", slices.Sorted(maps.Keys(tools)))
	}
	notified(true)

	l.check("pots")
	waitFor(t, "the tools of pots", func() bool { return c.toolList()["pots__look"] != nil })
	notified(true)

	l.check("pots")
	c.find(map[string]any{}) // a call looks at the lists
	notified(false)
}

// A server says that its tools changed.
func TestDirectToolsFollowTheirServer(t *testing.T) {
	l := talkingDirect(t, talkLab(t, oldVersion, nil))
	noWatch(t)
	c, notified := changes(t, l)
	c.toolList()
	if got := c.outcome(context.Background(), &mcp.CallToolParams{Name: "beds__look", Arguments: order{Tag: "open"}}); got !=
		"open done: " {
		t.Fatal(got)
	}
	l.signal("grow")
	waitFor(t, "the new tool", func() bool { return c.toolList()["beds__grown"] != nil })
	notified(true)
}

func hashOf(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])[:8]
}

func TestDirectNames(t *testing.T) {
	longServer := strings.Repeat("g", 40)
	fits, over := strings.Repeat("r", 46), strings.Repeat("s", 47)
	twinA, twinB := strings.Repeat("t", 50)+"a", strings.Repeat("t", 50)+"b"
	// A tool that has the name which is the short form of another one.
	literal := "x_y_" + hashOf("x.y")
	l := newLab(t, func(l *lab) map[string]any {
		return map[string]any{"beds": l.program("beds", nil), longServer: l.program("long", nil)}
	})
	more := []string{"a.b", "a_b", fits, over, twinA, twinB, "x.y", literal, "row 1/é"}
	testFile := func(tools []string) string { return strings.Join(tools, "\n") + "\n" }
	l.give("more-beds", testFile(more))
	l.check("beds", longServer)
	c := direct(t, l)

	// The names, and the tool that each one reaches.
	names := map[string]string{
		"beds__a_b":                  "a_b",
		"beds__a_b_" + hashOf("a.b"): "a.b",
		"beds__" + fits:              fits,
		"beds__" + over[:37] + "_" + hashOf(over):   over,
		"beds__" + twinA[:37] + "_" + hashOf(twinA): twinA,
		"beds__" + twinB[:37] + "_" + hashOf(twinB): twinB,
		"beds__" + literal:                          literal,
		"beds__row_1___" + hashOf("row 1/é"):        "row 1/é",
		longServer + "__look":                       "look",
		longServer + "__h_" + hashOf("herb.pick"):   "herb.pick",
		longServer + "__s_" + hashOf("seed.row"):    "seed.row",
		"beds__seed_row_" + hashOf("seed.row"):      "seed.row",
	}
	if len("beds__"+fits) != 52 || len("beds__"+over) != 53 || len(longServer+"__h_"+hashOf("")) != 52 {
		t.Fatal("the test does not have the lengths that it needs")
	}
	tools := c.toolList()
	for name, tool := range names {
		if tools[name] == nil || len(name) > 52 {
			t.Errorf("no tool %s of %d characters for %q", name, len(name), tool)
			continue
		}
		server := "beds"
		if strings.HasPrefix(name, longServer) {
			server = "long"
		}
		c.ran(name, server+" ran "+tool)
	}
	if tools["beds__x_y_"+hashOf("x_y")] != nil || tools["beds__x_y"] != nil {
		t.Errorf("x.y is listed: %v", slices.Sorted(maps.Keys(tools)))
	}

	// The tool that is left out is found, with the reason.
	left := fmt.Sprintf("not a tool of Beech: the tool %q has the name beds__%s", literal, literal)
	got := c.find(map[string]any{"query": "x.y"})
	if got.Total != 1 || got.Matches[0].Name != "beds__x.y" || got.Matches[0].CallWith != "" || got.Matches[0].Note != left {
		t.Errorf("x.y: %+v", got)
	}
	contains(t, said(c.load(map[string]any{"name": "beds__x.y"})), "Tool beds__x.y of", "It is "+left+".")
	contains(t, said(c.load(map[string]any{"name": "beds__" + literal})), "Tool beds__"+literal+" of", "Call it by its name")
	for _, name := range []string{"beds__a_b_" + hashOf("a.b"), "beds__a.b", "mcp__plugin_beds_beds__a.b"} {
		contains(t, said(c.load(map[string]any{"name": name})), "Tool beds__a_b_"+hashOf("a.b")+" of")
	}

	// A short form stays the same when the other tools change.
	l.give("more-beds", testFile([]string{"a.b"}))
	l.check("beds")
	c.find(map[string]any{})
	if tools := c.toolList(); tools["beds__a_b_"+hashOf("a.b")] == nil || tools["beds__a_b"] != nil {
		t.Errorf("after a change: %v", slices.Sorted(maps.Keys(tools)))
	}
}

const oddTools = `[
{"name":"tidy","title":"Tidy up","description":"Tidy","inputSchema":{"type":"object"},
 "annotations":{"destructiveHint":false,"openWorldHint":false,"idempotentHint":true,"title":"Tidy"},
 "_meta":{"anthropic/alwaysLoad":true},"icons":[{"src":"https://garden.example/i.png"}]},
{"name":"peek","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true,"openWorldHint":false},
 "outputSchema":{"type":"object"}},
{"name":"bare"},
{"name":"text","inputSchema":{"type":"string"}},
{"name":"flat","inputSchema":{"type":"object"},"outputSchema":"rows"},
{"name":"many","inputSchema":{"type":"object"},"outputSchema":{"type":"array"}},
{"name":"dig","inputSchema":{"type":"object"}}
]`

func TestDirectToolsAsTheServerGivesThem(t *testing.T) {
	l := oneServer(t)
	l.give("odd-beds", oddTools)
	l.approvals["beds"] = `["look","peek"]`
	l.configure()
	l.check("beds")
	c := direct(t, l)
	tools := c.toolList()

	for _, test := range []struct{ tool, annotations string }{
		{"look", `{"idempotentHint":false,"readOnlyHint":true}`},
		{"peek", `{"idempotentHint":false,"openWorldHint":false,"readOnlyHint":true}`},
		{"count", `{"idempotentHint":false,"readOnlyHint":false}`}, // marked, and not approved
		{"dig", `{"idempotentHint":false,"readOnlyHint":false}`},
		{"tidy", `{"idempotentHint":false,"readOnlyHint":false}`},
	} {
		if tool := tools["beds__"+test.tool]; tool == nil || asJSON(t, tool.Annotations) != test.annotations {
			t.Errorf("%s: %s", test.tool, asJSON(t, tool))
		}
	}
	tidy, peek := tools["beds__tidy"], tools["beds__peek"]
	if tidy.Title != "Tidy up" || tidy.Description != "Tidy" || tidy.Meta != nil || tidy.Icons != nil {
		t.Errorf("tidy: %s", asJSON(t, tidy))
	}
	if asJSON(t, peek.OutputSchema) != `{"type":"object"}` {
		t.Errorf("peek: %s", asJSON(t, peek))
	}
	// An output schema that a client can refuse goes, and the tool stays.
	for _, tool := range []string{"flat", "many"} {
		if got := tools["beds__"+tool]; got == nil || got.OutputSchema != nil {
			t.Errorf("%s: %s", tool, asJSON(t, got))
		}
	}

	for tool, reason := range map[string]string{
		"bare": "missing input schema",
		"text": `input schema must have type "object" (got string)`,
	} {
		if tools["beds__"+tool] != nil {
			t.Errorf("%s is listed", tool)
		}
		note := "not a tool of Beech: " + reason
		got := c.find(map[string]any{"query": "beds__" + tool, "kind": "tool"})
		if got.Total != 1 || got.Matches[0].Note != note || got.Matches[0].CallWith != "" {
			t.Errorf("%s: %+v", tool, got)
		}
		contains(t, said(c.load(map[string]any{"name": "beds__" + tool})), "It is "+note+".")
	}
	contains(t, said(c.load(map[string]any{"name": "beds"})), `- beds__bare (not a tool of Beech: missing input schema)`)
	// The others are there, also the one that the list has twice, and Beech runs on.
	c.ran("beds__dig", "beds ran dig")
}

func TestDirectCalls(t *testing.T) {
	l := oneServer(t)
	l.check("beds")
	c := direct(t, l)
	c.toolList()
	sent := `{"n":` + bigNumber + `,"nested":{"a":[1,{"b":null}]},"unknown_key":1.50}`
	for input, got := range map[string]string{sent: sent, `{}`: `{}`, `null`: `{}`} {
		result := c.invoke("beds__dig", json.RawMessage(input))
		calls := l.logged("call beds dig")
		if result.IsError || len(calls) == 0 || calls[len(calls)-1] != "call beds dig "+got {
			t.Errorf("%s: %s %v", input, said(result), calls)
		}
	}
	before := len(l.logged("call"))
	for _, input := range []string{`"north"`, `[1]`} {
		if result := c.invoke("beds__dig", json.RawMessage(input)); !result.IsError ||
			!strings.Contains(said(result), `"arguments" must be an object`) {
			t.Errorf("%s: %s", input, said(result))
		}
	}
	if got := len(l.logged("call")); got != before {
		t.Errorf("a refused input reaches the server")
	}

	result := c.invoke("beds__data", map[string]any{})
	if result.IsError || len(result.Content) != 2 || asJSON(t, result.StructuredContent) != `{"beds":[{"row":`+bigNumber+`}]}` {
		t.Errorf("data: %s %s", said(result), asJSON(t, result.StructuredContent))
	}
	if failed := c.invoke("beds__fail", map[string]any{}); !failed.IsError || said(failed) != "the bed is frozen" {
		t.Errorf("fail: %v %s", failed.IsError, said(failed))
	}
	c.stopped("beds__wire", "answered with an error: bad key", `role "default"`)
}

// talkingDirect is a lab with the talking server, whose list is saved.
func talkingDirect(t *testing.T, l *lab) *lab {
	t.Helper()
	l.check("beds")
	l.caller.Direct = true
	return l
}

func TestDirectTalk(t *testing.T) {
	both(t, func(t *testing.T, client string, lab func() *lab, _ string) {
		l := talkingDirect(t, lab())
		p := meet(t, l, client)
		p.toolList()
		call := &mcp.CallToolParams{
			Name: "beds__talk", Arguments: order{Tag: "asked", Questions: 1, Progress: 3},
			Meta: mcp.Meta{"progressToken": "a"},
		}
		contains(t, p.outcome(context.Background(), call), `asked done: accept {"bed":"Which bed, asked 1?"}`)
		waitFor(t, "the progress", func() bool { return len(p.reported()) >= 3 })

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		gone := p.start(ctx, &mcp.CallToolParams{Name: "beds__talk", Arguments: order{Tag: "gone", Wait: true}})
		l.waitLogged("waiting gone", 1)
		cancel()
		contains(t, await(t, gone), "context canceled")
		l.waitLogged("cancelled gone", 1)
	})
}

func TestDirectStates(t *testing.T) {
	for _, version := range versions {
		t.Run(version, func(t *testing.T) {
			l := talkingDirect(t, talkLab(t, version, nil))
			p := byHand(t, l)
			p.toolList()
			call := &mcp.CallToolParams{Name: "beds__talk", Arguments: order{Tag: "one", Questions: 1}}
			result, err := p.session.CallTool(context.Background(), call)
			if err != nil || result.IsError || result.RequestState == "" {
				t.Fatalf("no question: %v %s", err, said(result))
			}
			call.RequestState, call.InputResponses = result.RequestState, mcp.InputResponseMap{}
			for key := range result.InputRequests {
				call.InputResponses[key] = accept("rose")
			}
			other := "another tool or other arguments: call the tool again"
			changed := *call
			changed.Name = "beds__look"
			contains(t, p.outcome(context.Background(), &changed), "error: ", other)
			changed = *call
			changed.Arguments = order{Tag: "two", Questions: 1}
			contains(t, p.outcome(context.Background(), &changed), "error: ", other)
			contains(t, p.outcome(context.Background(), call), `one done: accept {"bed":"rose"}`)
		})
	}
}

func TestDirectGateBetweenQuestionAndAnswer(t *testing.T) {
	for name, test := range map[string]struct {
		tool    string
		change  func(l *lab)
		refusal string
	}{
		"the rule turns the server off": {"beds__talk", func(l *lab) { l.rule = off }, "is not available"},
		"the role loses write access": {
			"beds__talk", func(l *lab) { l.roles = `"default":{"all":true}` }, "is not available",
		},
		"the approval goes away": {"beds__look", func(l *lab) { l.approvals = nil }, "can change something now"},
		"an unrelated change":    {"beds__talk", func(l *lab) { l.roles = `"other":{"all":true}` }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			l := talkLab(t, oldVersion, nil)
			l.approvals["beds"] = `["look"]`
			l.configure()
			talkingDirect(t, l)
			noWatch(t)
			p := byHand(t, l)
			p.toolList()
			call := &mcp.CallToolParams{Name: test.tool, Arguments: order{Tag: "asked", Questions: 1, Wait: true}}
			result, err := p.session.CallTool(context.Background(), call)
			if err != nil || result.IsError || result.RequestState == "" {
				t.Fatalf("no question: %v %s", err, said(result))
			}
			call.RequestState, call.InputResponses = result.RequestState, mcp.InputResponseMap{}
			for key := range result.InputRequests {
				call.InputResponses[key] = accept("rose")
			}
			l.signal("release-asked")
			test.change(l)
			l.configure()
			got := p.outcome(context.Background(), call)
			if test.refusal == "" {
				contains(t, got, `asked done: accept {"bed":"rose"}`)
				return
			}
			contains(t, got, test.refusal)
			l.waitLogged("cancelled asked", 1)
			count(t, l, "answer asked 1 accept", 0)
		})
	}
}

// A narrowed role cancels the waiting calls of what goes, also when no call is repeated.
func TestDirectNarrowedRoleCancelsItsWaitingCalls(t *testing.T) {
	l := talkingDirect(t, talkLab(t, oldVersion, nil))
	shortWatch(t)
	p := byHand(t, l)
	p.toolList()
	call := &mcp.CallToolParams{Name: "beds__talk", Arguments: order{Tag: "asked", Questions: 1}}
	if result, err := p.session.CallTool(context.Background(), call); err != nil || result.RequestState == "" {
		t.Fatalf("no question: %v", err)
	}
	l.roles = `"default":{"all":true}`
	l.configure()
	l.waitLogged("failed asked", 1)
}

func TestDirectMarks(t *testing.T) {
	l := oneServer(t)
	l.check("beds")
	noWatch(t)
	var count atomic.Int32
	caller := l.caller
	caller.Direct = true
	c := connectAs(t, caller, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { count.Add(1) },
	}, oldVersion)
	const changed = `"beds__look" can change something now: fetch the tool list of Beech again, then call it`
	// announced expects that the call tells the client to fetch the list.
	announced := func(call func()) {
		t.Helper()
		before := count.Load()
		call()
		waitFor(t, "a notification", func() bool { return count.Load() > before })
	}

	// A client that never fetched the list.
	c.ran("beds__look", "beds ran look")
	announced(func() {
		c.stopped("beds__dig", `"beds__dig" can change something now`, "start the client again", `role "default"`)
	})
	c.toolList()
	c.ran("beds__dig", "beds ran dig")

	refused := func() {
		t.Helper()
		calls := len(l.logged("call"))
		for range 2 {
			announced(func() { c.stopped("beds__look", changed) })
		}
		if got := len(l.logged("call")); got != calls {
			t.Errorf("the server got the call")
		}
		c.toolList()
		c.ran("beds__look", "beds ran look")
	}
	// The server takes its mark back.
	l.signal("unmarked")
	refused()
	if err := os.Remove(filepath.Join(l.folder, "unmarked")); err != nil {
		t.Fatal(err)
	}
	c.ran("beds__look", "beds ran look")
	c.find(map[string]any{}) // without the watcher, the next look lists what the call saved
	c.toolList()
	// A person removes the approval.
	l.approvals = nil
	l.configure()
	refused()

	// A mark that is approved while Beech runs: the client got the tool as a write.
	l.approvals = map[string]string{"beds": `["look","count"]`}
	l.configure()
	c.ran("beds__count", "beds ran count")
	if tool := c.toolList()["beds__count"]; !tool.Annotations.ReadOnlyHint {
		t.Errorf("count: %+v", tool.Annotations)
	}

	// A narrowed role refuses what the client still has in its list.
	calls := len(l.logged("call"))
	l.roles = `"default":{"all":true}`
	l.configure()
	c.stopped("beds__dig", `"beds__dig" is not available`, "beech show "+l.dir+" --role default")
	c.ran("beds__look", "beds ran look")
	if got := len(l.logged("call")) - calls; got != 1 {
		t.Errorf("the server got %d calls", got)
	}
}

// The record of what the client got is made from each page of the list.
func TestDirectMarksOfEachPage(t *testing.T) {
	l := oneServer(t)
	var more strings.Builder
	for i := range mcp.DefaultPageSize {
		fmt.Fprintf(&more, "x%04d\n", i)
	}
	l.give("more-beds", more.String())
	l.check("beds")
	noWatch(t)
	c := direct(t, l)
	last := fmt.Sprintf("x%04d", mcp.DefaultPageSize-1)

	first, err := c.session.ListTools(context.Background(), nil)
	if err != nil || first.NextCursor == "" {
		t.Fatalf("the test needs two pages: %v", err)
	}
	c.ran("beds__dig", "beds ran dig")
	c.stopped("beds__"+last, "can change something now")
	if _, err := c.session.ListTools(context.Background(), &mcp.ListToolsParams{Cursor: first.NextCursor}); err != nil {
		t.Fatal(err)
	}
	c.ran("beds__"+last, "beds ran "+last)
}

func TestDirectTexts(t *testing.T) {
	l := oneServer(t)
	l.added("shed", "shed")
	l.rule = `"packages":["beds@shed"],"items":["server/shed"]`
	l.configure()
	l.check("beds", "shed")
	caller := l.caller
	caller.Direct, caller.RunTool = true, true
	c := connect(t, caller)
	tools := c.toolList()
	for _, name := range []string{"load", "search", "run", "beds__dig"} {
		if tools[name] == nil {
			t.Errorf("no tool %s", name)
		}
	}

	found := c.find(map[string]any{"limit": 100})
	for _, next := range found.Matches {
		if next.Kind == kindTool && next.CallWith != next.Name {
			t.Errorf("%s is called with %q", next.Name, next.CallWith)
		}
	}
	// A query with the whole name finds a tool that has a short form.
	if got := c.find(map[string]any{"query": "beds__herb.pick"}); got.Total != 1 ||
		got.Matches[0].Name != "beds__herb_pick_"+hashOf("herb.pick") {
		t.Errorf("herb: %+v", got)
	}
	item := said(c.load(map[string]any{"name": "beds:s"}))
	contains(t, item, "The tools that this text names mcp__plugin_... and mcp__<server>__... are Beech tools named "+
		"<server>__<tool>. load takes such a name, and says the name to call.\n")
	tool := said(c.load(map[string]any{"name": "mcp__shed__dig"}))
	contains(t, tool, "Tool shed__dig of", "Call it by its name, with the arguments of its input schema.\n")
	server := said(c.load(map[string]any{"name": "beds"}))
	contains(t, server, "14 tools. Call a tool by its name. If your client does not have it yet, call it once more. "+
		"load a tool for its schema.\n", "- beds__look: Look at the beds\n")
	contains(t, tools["search"].Description, directNote)
	instructions := c.session.InitializeResult().Instructions
	contains(t, instructions, directNote)
	for _, text := range []string{item, tool, server, instructions, asJSON(t, found), asJSON(t, tools)} {
		if strings.Contains(text, callRead) || strings.Contains(text, writePrefix) {
			t.Errorf("a text of the direct form names a tool that it does not have: %s", text)
		}
	}

	// The default form does not change.
	other := connect(t, l.caller)
	if got := other.toolList()["search"].Description; strings.Contains(got, directNote) {
		t.Errorf("search: %s", got)
	}
	contains(t, said(other.load(map[string]any{"name": "beds:s"})),
		"The Beech tools call_read and write_<server> take the names mcp__plugin_... and mcp__<server>__... of this text.\n")
}
