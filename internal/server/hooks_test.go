package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/testrepo"
)

// guard is a lab whose packages "beds" and "hoses" have hooks that a test steers. Each hook keeps each input that it
// got, and then does what "$HOME/<name>" says.
type guard struct {
	*lab
	home string
}

// The hooks of beds, and "other" of hoses.
var steered = []string{"pre", "matched", "post", "failure", "other"}

func steeredScript(name string) string {
	return fmt.Sprintf(`input=$(cat)
printf '%%s\n' "$input" >>"$HOME/%[1]s.log"
if [ -f "$HOME/%[1]s" ]; then . "$HOME/%[1]s"; fi
`, name)
}

func hookGroup(matcher string, names ...string) map[string]any {
	var handlers []map[string]any
	for _, name := range names {
		handlers = append(handlers, map[string]any{
			"type": "command", "command": `sh "${CLAUDE_PLUGIN_ROOT}/h/` + name + `.sh"`,
		})
	}
	return map[string]any{"matcher": matcher, "hooks": handlers}
}

func hooksFile(t *testing.T, events map[string]any) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{"hooks": events})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// hook adds the hooks, the items and the programs to the files of a lab. publish makes them installed.
func (l *lab) hook() {
	l.t.Helper()
	files := map[string]string{
		".claude-plugin/marketplace.json": `{"name":"shed","plugins":[{"name":"beds","source":"./beds"},` +
			`{"name":"hoses","source":"./hoses"}]}`,
		"beds/skills/s/notes.md": "Notes of the beds.\n",
		"beds/commands/greet.md": "---\ndescription: Greet\n---\nGreet $ARGUMENTS.\n",
		"beds/agents/sower.md":   "---\nname: sower\ndescription: Sow\n---\nSow the bed.\n",
		"beds/hooks/hooks.json": hooksFile(l.t, map[string]any{
			"PreToolUse":         []any{hookGroup("", "pre"), hookGroup("Bash|Skill|Task|mcp__.*", "matched")},
			"PostToolUse":        []any{hookGroup("", "post")},
			"PostToolUseFailure": []any{hookGroup("", "failure")},
		}),
		"hoses/skills/h/SKILL.md": "Hoses.\n",
		"hoses/hooks/hooks.json":  hooksFile(l.t, map[string]any{"PreToolUse": []any{hookGroup("", "other")}}),
	}
	for _, name := range steered {
		folder := "beds"
		if name == "other" {
			folder = "hoses"
		}
		files[folder+"/h/"+name+".sh"] = steeredScript(name)
	}
	maps.Copy(l.files, files)
}

// bin adds a program to the package "beds". It is written before the lab writes its files, so that it keeps the mode.
func (l *lab) bin(name, body string) {
	l.t.Helper()
	file := "beds/bin/" + name
	l.files[file] = "#!/bin/sh\n" + body
	testrepo.Write(l.t, l.repo, map[string]string{file: l.files[file]})
	if err := os.Chmod(filepath.Join(l.repo, file), 0o755); err != nil {
		l.t.Fatal(err)
	}
}

const guardedRule = `"packages":["beds@shed","hoses@shed"],"items":["server/mine"]`

func guarded(t *testing.T) *guard {
	t.Helper()
	// A worker with the race detector would sleep one second after its test.
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	g := &guard{lab: newLab(t, func(l *lab) map[string]any {
		l.hook()
		l.bin("hello", `echo x >>"$HOME/hello.ran"`+"\necho hello\n")
		l.bin("frost", "echo frozen >&2\nexit 3\n")
		return map[string]any{"beds": l.program("beds", nil)}
	}), home: os.Getenv("HOME")}
	g.added("mine", "mine")
	g.rule = guardedRule
	g.roles = `"narrow":{"packages":["beds@shed"],"write":true},"reader":{"all":true}`
	g.approvals["server/mine"] = `["look"]`
	g.configure()
	g.programs = fmt.Sprintf(`"hello":{"source":%q,"package":"beds@shed","command":["hello"]}`, g.source())
	g.configure()
	noWatch(t)
	return g
}

// require keeps the rule and adds what it requires.
func (g *guard) require(entries ...string) {
	g.t.Helper()
	g.rule = guardedRule + `,"required":[` + strings.Join(entries, ",") + `]`
	g.configure()
}

func requiredHook(ref string) string {
	return fmt.Sprintf(`{"hook":%q,"events":[{"event":"PreToolUse"}]}`, ref)
}

// does sets what a hook does, and forgets its earlier runs.
func (g *guard) does(name, snippet string) {
	g.t.Helper()
	testrepo.Write(g.t, g.home, map[string]string{name: snippet})
	g.forget(name)
}

func (g *guard) forget(names ...string) {
	g.t.Helper()
	for _, name := range names {
		if err := os.Remove(filepath.Join(g.home, name+".log")); err != nil && !os.IsNotExist(err) {
			g.t.Fatal(err)
		}
	}
}

// inputs are those that a hook got, one for each run.
func (g *guard) inputs(name string) []map[string]any {
	g.t.Helper()
	var result []map[string]any
	for line := range strings.Lines(testrepo.Read(g.t, filepath.Join(g.home, name+".log"))) {
		var input map[string]any
		if err := json.Unmarshal([]byte(line), &input); err != nil {
			g.t.Fatalf("%s got %q: %v", name, line, err)
		}
		result = append(result, input)
	}
	return result
}

// runs checks how often each hook of beds ran.
func (g *guard) runs(want map[string]int) {
	g.t.Helper()
	for _, name := range steered[:4] {
		if got := len(g.inputs(name)); got != want[name] {
			g.t.Errorf("the hook %s ran %d times, not %d", name, got, want[name])
		}
	}
}

// prints is a snippet that prints an answer of the event.
func prints(event string, specific map[string]any, more ...map[string]any) string {
	answer := map[string]any{}
	if specific != nil {
		specific["hookEventName"] = event
		answer["hookSpecificOutput"] = specific
	}
	for _, members := range more {
		for name, value := range members {
			answer[name] = value
		}
	}
	data, err := json.Marshal(answer)
	if err != nil {
		panic(err)
	}
	return "printf '%s' " + catalog.ShellWord(string(data))
}

func decides(decision, reason string) string {
	return prints("PreToolUse", map[string]any{"permissionDecision": decision, "permissionDecisionReason": reason})
}

func changesInput(input map[string]any) string {
	return prints("PreToolUse", map[string]any{"permissionDecision": "allow", "updatedInput": input})
}

// inCodex is what Codex sends in "_meta" of a call.
var inCodex = mcp.Meta{"sessionId": "s-1", "callId": "c-1"}

func (c *toolClient) with(meta mcp.Meta, name string, arguments any) *mcp.CallToolResult {
	c.t.Helper()
	result, err := c.session.CallTool(context.Background(), &mcp.CallToolParams{
		Meta: meta, Name: name, Arguments: arguments,
	})
	if err != nil {
		c.t.Fatalf("%s: %v", name, err)
	}
	return result
}

func tool(name string, arguments ...map[string]any) map[string]any {
	result := map[string]any{"tool": name}
	if len(arguments) > 0 {
		result["arguments"] = arguments[0]
	}
	return result
}

// row is one way to call something through Beech.
type row struct {
	name      string
	direct    bool
	call      string
	arguments map[string]any
	// hookTool and hookInput are what a hook sees.
	hookTool  string
	hookInput string
	// count says how often the server or the program got the call.
	count func(g *guard) int
}

func calls(prefix string) func(g *guard) int {
	return func(g *guard) int { return len(g.logged(prefix)) }
}

func hello(g *guard) int {
	return strings.Count(testrepo.Read(g.t, filepath.Join(g.home, "hello.ran")), "x")
}

func rows() []row {
	runHello := map[string]any{"package": "beds", "command": []string{"hello"}}
	return []row{
		{"call_read", false, callRead, tool("beds__look"), "mcp__plugin_beds_beds__look", `{}`, calls("call beds look")},
		{"write of a server of a package", false, "write_beds", tool("beds__herb_pick"),
			"mcp__plugin_beds_beds__herb_pick", `{}`, calls("call beds herb.pick")},
		{"write of an own server", false, "write_mine", tool("dig", map[string]any{"row": 2}), "mcp__mine__dig",
			`{"row":2}`, calls("call mine dig")},
		{"direct tool of a package", true, "beds__dig", map[string]any{}, "mcp__plugin_beds_beds__dig", `{}`,
			calls("call beds dig")},
		{"direct tool of an own server", true, "mine__look", map[string]any{}, "mcp__mine__look", `{}`,
			calls("call mine look")},
		{"load of a skill", false, "load", map[string]any{"name": "beds:s"}, "Skill", `{"args":"","skill":"beds:s"}`, nil},
		{"load of a supporting file", false, "load", map[string]any{"name": "beds:s", "file": "notes.md"}, "Skill",
			`{"args":"","skill":"beds:s"}`, nil},
		{"load of a command", false, "load", map[string]any{"name": "greet", "arguments": "the beds"}, "Skill",
			`{"args":"the beds","skill":"beds:greet"}`, nil},
		{"load of an agent", false, "load", map[string]any{"name": "beds:sower"}, "Task",
			`{"description":"","prompt":"","subagent_type":"sower"}`, nil},
		{"run", false, "run", runHello, "Bash", `{"command":"hello","description":""}`, hello},
		{"declared program", false, callRead, tool("program_hello"), "Bash", `{"command":"hello","description":""}`, hello},
		{"direct declared program", true, "program_hello", map[string]any{}, "Bash",
			`{"command":"hello","description":""}`, hello},
	}
}

// clients are one with the default tools and one with the direct ones.
func (g *guard) clients() map[bool]*toolClient {
	g.t.Helper()
	caller := g.caller
	caller.RunTool = true
	plain := connect(g.t, caller)
	g.check("beds", "mine")
	directly := direct(g.t, g.lab)
	// As a client does, so that Beech knows which tools it got as writes.
	directly.toolList()
	return map[bool]*toolClient{false: plain, true: directly}
}

func TestHooksRunAroundEachCall(t *testing.T) {
	g := guarded(t)
	clients := g.clients()
	for _, row := range rows() {
		c := clients[row.direct]
		count := func() int {
			if row.count == nil {
				return 0
			}
			return row.count(g)
		}

		g.does("pre", decides("deny", "no digging"))
		g.forget("matched", "post", "failure")
		before := count()
		denied := c.with(inCodex, row.call, row.arguments)
		if !denied.IsError || said(denied) != "no digging" || denied.StructuredContent != nil {
			t.Errorf("%s: deny gave %v %q", row.name, denied.IsError, said(denied))
		}
		if count() != before {
			t.Errorf("%s: it started or got the call although a hook denied it", row.name)
		}
		g.runs(map[string]int{"pre": 1, "matched": 1})

		g.does("pre", "")
		g.forget("matched", "post", "failure")
		allowed := c.with(inCodex, row.call, row.arguments)
		if allowed.IsError {
			t.Errorf("%s: %s", row.name, said(allowed))
		}
		if row.count != nil && count() != before+1 {
			t.Errorf("%s: it got the call %d times", row.name, count()-before)
		}
		g.runs(map[string]int{"pre": 1, "matched": 1, "post": 1})
		for _, name := range []string{"pre", "matched", "post"} {
			for _, input := range g.inputs(name) {
				if input["tool_name"] != row.hookTool || asJSON(t, input["tool_input"]) != row.hookInput ||
					input["session_id"] != "s-1" || input["tool_use_id"] != "c-1" || input["cwd"] != g.dir {
					t.Errorf("%s: the hook %s got %v", row.name, name, input)
				}
			}
		}

		// The client's own event for the same call runs nothing.
		g.forget(steered...)
		out, err := hooks.Run(context.Background(), hooks.Request{
			Client: hooks.ClaudeCode, Caller: g.caller, Env: os.Environ(), Input: []byte(asJSON(t, map[string]any{
				"hook_event_name": "PreToolUse", "cwd": g.dir, "session_id": "s-1", "tool_use_id": "c-1",
				"tool_name": "mcp__beech__" + row.call, "tool_input": row.arguments,
			})),
		})
		if err != nil || out != nil {
			t.Errorf("%s: beech hook: %v %s", row.name, err, out)
		}
		g.runs(nil)
	}
}

func TestADenyStartsNoServer(t *testing.T) {
	g := guarded(t)
	g.check("beds")
	c := connect(t, g.caller)
	starts := len(g.logged("start beds"))
	g.does("pre", decides("deny", "no digging"))
	c.refuse("write_beds", "beds__dig", "no digging")
	c.refuse("call_read", "beds__look", "no digging")
	if got := len(g.logged("start beds")); got != starts {
		t.Errorf("the server started %d times", got-starts)
	}
	g.does("pre", "")
	c.use("write_beds", "beds__dig", "beds ran dig")
	if got := len(g.logged("start beds")); got != starts+1 {
		t.Errorf("an allowed call started the server %d times", got-starts)
	}
}

func TestSessionAndCallOfTheClient(t *testing.T) {
	g := guarded(t)
	c := connect(t, g.caller)

	// Without a session only the hooks that can stop the call run, and Beech makes no ID.
	c.use("write_beds", "beds__dig")
	c.refuse("write_beds", "beds__fail")
	g.runs(map[string]int{"pre": 2, "matched": 2})
	for _, name := range []string{"session_id", "tool_use_id"} {
		if value, ok := g.inputs("pre")[0][name]; ok {
			t.Errorf("%s is %v", name, value)
		}
	}

	// Claude Code sends only the call ID.
	g.forget(steered...)
	c.with(mcp.Meta{"claudecode/toolUseId": "toolu-7"}, "write_beds", tool("beds__dig"))
	g.runs(map[string]int{"pre": 1, "matched": 1})
	if got := g.inputs("pre")[0]["tool_use_id"]; got != "toolu-7" {
		t.Errorf("tool_use_id is %v", got)
	}

	// A hook that a rule names runs also without a session.
	g.forget(steered...)
	g.rule = `"packages":["beds@shed"],"items":["server/mine","beds@shed/hook/post.sh"]`
	g.configure()
	c.use("write_beds", "beds__dig")
	g.runs(map[string]int{"pre": 1, "matched": 1, "post": 1})
}

func TestHooksOfTheAgentsPackageGetItsShortName(t *testing.T) {
	g := guarded(t)
	c := connect(t, g.caller)
	if result := c.load(map[string]any{"name": "beds:sower"}); result.IsError {
		t.Fatal(said(result))
	}
	for hook, want := range map[string]string{"pre": "sower", "other": "beds:sower"} {
		input := g.inputs(hook)[0]["tool_input"].(map[string]any)
		if input["subagent_type"] != want {
			t.Errorf("the hook %s got %v", hook, input)
		}
	}
}

func TestAChangedInput(t *testing.T) {
	g := guarded(t)
	clients := g.clients()
	g.does("pre", changesInput(map[string]any{"bed": "south"}))
	result := clients[false].with(inCodex, callRead, tool("beds__look", map[string]any{"bed": "north"}))
	if result.IsError {
		t.Fatal(said(result))
	}
	if got := g.logged("call beds look"); !slices.Equal(got, []string{`call beds look {"bed":"south"}`}) {
		t.Errorf("the server got %v", got)
	}
	var seen []string
	for _, name := range []string{"matched", "post"} {
		for _, input := range g.inputs(name) {
			seen = append(seen, name+" "+asJSON(t, input["tool_input"]))
		}
	}
	want := []string{`matched {"bed":"north"}`, `matched {"bed":"south"}`, `post {"bed":"south"}`}
	if !slices.Equal(seen, want) {
		t.Errorf("the hooks saw %v", seen)
	}

	g.does("pre", changesInput(map[string]any{"skill": "beds:greet", "command": "rm"}))
	for _, row := range rows() {
		if row.hookTool != "Skill" && row.hookTool != "Task" && row.hookTool != "Bash" {
			continue
		}
		before := hello(g)
		got := clients[row.direct].with(inCodex, row.call, row.arguments)
		if !got.IsError || !strings.Contains(said(got), "changed the input") || hello(g) != before {
			t.Errorf("%s: %v %s", row.name, got.IsError, said(got))
		}
	}
}

func TestAnAskIsADeny(t *testing.T) {
	g := guarded(t)
	c := connect(t, g.caller)
	g.does("pre", decides("ask", "the frost is near"))
	got := c.with(inCodex, "write_beds", tool("beds__dig"))
	want := "Beech blocked this. A yes in the chat does not unblock it. A person must do it outside the agent."
	if !got.IsError || said(got) != want || len(g.logged("call beds")) != 0 {
		t.Errorf("%v %q %v", got.IsError, said(got), g.logged("call beds"))
	}
}

func TestTextsOfHooks(t *testing.T) {
	g := guarded(t)
	c := connect(t, g.caller)

	stop := map[string]any{"continue": false, "stopReason": "frost"}
	g.does("pre", prints("PreToolUse", map[string]any{}, stop))
	if got := c.with(inCodex, "write_beds", tool("beds__dig")); !got.IsError || !strings.HasPrefix(said(got), "frost") ||
		len(g.logged("call beds")) != 0 {
		t.Errorf("a stop before the call: %v %q %v", got.IsError, said(got), g.logged("call beds"))
	}
	g.does("pre", "exit 0")
	g.does("post", prints("PostToolUse", map[string]any{}, stop))
	if got := said(c.with(inCodex, "write_beds", tool("beds__dig"))); !strings.Contains(got, "beds ran dig") ||
		!strings.Contains(got, "From a hook of beds@shed:\nIt asks you to stop your work. frost") {
		t.Errorf("a stop after the call: %q", got)
	}

	g.does("pre", prints("PreToolUse", map[string]any{"additionalContext": "water first"},
		map[string]any{"systemMessage": "for the person"}))
	g.does("post", "exit 1")
	got := said(c.with(inCodex, "write_beds", tool("beds__dig")))
	for _, want := range []string{
		"beds ran dig", "From a hook of beds@shed:\nwater first",
		"Beech: the hook PostToolUse:post.sh of beds@shed failed: exit code 1",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in: %s", want, got)
		}
	}
	if strings.Contains(got, "for the person") {
		t.Error("the agent got the message for the person: " + got)
	}

	// The standard error of a failed hook stays away.
	g.does("pre", "echo private-note >&2; exit 1")
	g.does("post", prints("PostToolUse", map[string]any{}, map[string]any{"decision": "block", "reason": "check the bed"}))
	got = said(c.with(inCodex, "write_beds", tool("beds__dig")))
	if !strings.Contains(got, "PreToolUse:pre.sh of beds@shed failed: exit code 1") || strings.Contains(got, "private-note") ||
		!strings.Contains(got, "From a hook of beds@shed:\ncheck the bed") {
		t.Error(got)
	}
}

func TestAFailedCall(t *testing.T) {
	g := guarded(t)
	caller := g.caller
	caller.RunTool = true
	c := connect(t, caller)
	for name, test := range map[string]struct {
		call      string
		arguments map[string]any
		error     string
	}{
		"a tool":    {"write_beds", tool("beds__fail"), "the bed is frozen"},
		"a program": {"run", map[string]any{"package": "beds", "command": []string{"frost"}}, `"exit_code":3`},
	} {
		g.forget(steered...)
		if result := c.with(inCodex, test.call, test.arguments); !result.IsError {
			t.Errorf("%s: %s", name, said(result))
		}
		g.runs(map[string]int{"pre": 1, "matched": 1, "failure": 1})
		if got := g.inputs("failure")[0]; !strings.Contains(fmt.Sprint(got["error"]), test.error) {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestResponsesAndNewOutputs(t *testing.T) {
	g := guarded(t)
	g.give("typed-beds", "")
	caller := g.caller
	caller.RunTool = true
	c := connect(t, caller)
	g.check("beds")
	directly := direct(t, g.lab)
	directly.toolList()
	runHello := map[string]any{"package": "beds", "command": []string{"hello"}}

	c.with(inCodex, "write_beds", tool("beds__data"))
	response := asJSON(t, g.inputs("post")[0]["tool_response"])
	if !strings.Contains(response, `"text":"two beds"`) || !strings.Contains(response, `"structuredContent":{"beds"`) {
		t.Error(response)
	}
	g.forget("post")
	c.with(inCodex, "run", runHello)
	want := `{"interrupted":false,"isImage":false,"stderr":"","stdout":"hello\n"}`
	if got := asJSON(t, g.inputs("post")[0]["tool_response"]); got != want {
		t.Error(got)
	}
	g.forget("post")
	c.with(inCodex, "load", map[string]any{"name": "beds:s"})
	if got := fmt.Sprint(g.inputs("post")[0]["tool_response"]); !strings.Contains(got, "Beds. Use") {
		t.Error(got)
	}

	replaced := func(output any) string {
		return prints("PostToolUse", map[string]any{"updatedToolOutput": output})
	}
	g.does("post", replaced("covered"))
	for name, result := range map[string]*mcp.CallToolResult{
		"tool":  c.with(inCodex, "write_beds", tool("beds__data")),
		"skill": c.with(inCodex, "load", map[string]any{"name": "beds:s"}),
	} {
		if result.IsError || said(result) != "covered" || len(result.Content) != 1 || result.StructuredContent != nil {
			t.Errorf("%s: %s %v", name, said(result), result.StructuredContent)
		}
	}
	got := c.with(inCodex, "run", runHello)
	if structured := asJSON(t, got.StructuredContent); got.IsError || said(got) != "covered" ||
		strings.Contains(structured, "hello") || !strings.Contains(structured, "covered") {
		t.Errorf("run: %v %q %s", got.IsError, said(got), structured)
	}
	// A client refuses a result without structured content for a tool with an output schema, unless it is an error.
	if got := directly.with(inCodex, "beds__typed", map[string]any{}); !got.IsError || said(got) != "covered" {
		t.Errorf("typed: %v %q", got.IsError, said(got))
	}
	if got := directly.with(inCodex, "beds__data", map[string]any{}); got.IsError || said(got) != "covered" {
		t.Errorf("without a schema: %v %q", got.IsError, said(got))
	}

	g.does("post", replaced([]map[string]any{{"type": "text", "text": "one"}, {"type": "text", "text": "two"}}))
	if got := c.with(inCodex, "write_beds", tool("beds__data")); said(got) != "one\ntwo" || len(got.Content) != 2 {
		t.Error(said(got))
	}
	g.does("post", replaced(map[string]any{"stdout": "covered"}))
	if got := c.with(inCodex, "write_beds", tool("beds__data")); said(got) != `{"stdout":"covered"}` {
		t.Error(said(got))
	}
	g.does("post", "")
	if got := c.with(inCodex, "write_beds", tool("beds__data")); got.StructuredContent == nil || len(got.Content) != 2 {
		t.Errorf("an output that no hook changed: %s", said(got))
	}
}

func TestAWaitingCallRunsItsHooksOnce(t *testing.T) {
	for _, server := range versions {
		for _, client := range versions {
			t.Run("client "+client+" server "+server, func(t *testing.T) {
				l := talkLab(t, server, nil)
				l.hook()
				l.publish()
				g := &guard{lab: l, home: os.Getenv("HOME")}
				g.does("pre", prints("PreToolUse", map[string]any{"additionalContext": "water first"}))
				p := &person{}
				p.toolClient = connectAs(t, l.caller, p.options(false), client)
				call := params("write_beds", order{Tag: "a", Questions: 1})
				call.Meta = inCodex
				got := p.outcome(context.Background(), call)
				if len(p.asked()) != 1 || !strings.Contains(got, "water first") || strings.Count(got, "water first") != 1 {
					t.Fatalf("%d questions, %q", len(p.asked()), got)
				}
				// A server with the new protocol keeps no call, so the repeated one is a new call there.
				pre := 1
				if server == newProtocol {
					pre = 2
				}
				g.runs(map[string]int{"pre": pre, "matched": pre, "post": 1})
			})
		}
	}
}

func TestRequiredHooks(t *testing.T) {
	g := guarded(t)
	c := connect(t, g.caller)
	neutralOnly := func(client *toolClient, when string) {
		t.Helper()
		if got := client.with(nil, "write_beds", tool("beds__dig")); !got.IsError || said(got) != "A hook blocked this." {
			t.Errorf("%s: %v %q", when, got.IsError, said(got))
		}
	}

	g.require(requiredHook("beds@shed/hook/pre.sh"))
	c.use("write_beds", "beds__dig")
	g.does("pre", "exit 1")
	c.refuse("write_beds", "beds__dig", "PreToolUse:pre.sh", "exit code 1")
	g.does("pre", "")
	g.require(requiredHook("beds@shed/hook/gone.sh"))
	c.refuse("write_beds", "beds__dig", "the required hook beds@shed/hook/gone.sh is missing")
	if got := len(g.logged("call beds dig")); got != 1 {
		t.Errorf("the server got %d calls", got)
	}

	narrow := g.caller
	narrow.Role = "narrow"
	hidden := connect(t, narrow)
	g.require()
	g.does("other", decides("deny", "a secret of the hoses"))
	neutralOnly(hidden, "a deny")
	g.does("other", decides("ask", "a secret of the hoses"))
	if got := hidden.with(nil, "write_beds", tool("beds__dig")); strings.Contains(said(got), "hoses") {
		t.Error(said(got))
	}
	g.does("other", "exit 1")
	if got := said(hidden.with(nil, "write_beds", tool("beds__dig"))); got != "beds ran dig" {
		t.Errorf("a failure of a hidden hook: %q", got)
	}
	g.require(requiredHook("hoses@shed/hook/other.sh"))
	neutralOnly(hidden, "a crash")
	g.require(requiredHook("hoses@shed/hook/gone.sh"))
	g.does("other", "")
	neutralOnly(hidden, "a missing hook")
}

// A required "Bash" hook guards the program tool and a declared program as it guards the tools of a server.
func TestRequiredHooksOfPrograms(t *testing.T) {
	g := guarded(t)
	caller := g.caller
	caller.RunTool = true
	c := connect(t, caller)
	for name, call := range map[string]struct {
		tool      string
		arguments map[string]any
	}{
		"run":              {"run", map[string]any{"package": "beds", "command": []string{"hello"}}},
		"declared program": {callRead, tool("program_hello")},
	} {
		for _, test := range []struct{ hook, do, denied string }{
			{hook: "matched", do: "exit 1", denied: "exit code 1"},
			{hook: "matched", do: decides("deny", "no digging"), denied: "no digging"},
			{hook: "gone", denied: "the required hook beds@shed/hook/gone.sh is missing"},
			{hook: "matched"},
		} {
			g.require(requiredHook("beds@shed/hook/" + test.hook + ".sh"))
			g.does("matched", test.do)
			before := hello(g)
			got := c.with(nil, call.tool, call.arguments)
			ran := hello(g) - before
			if test.denied == "" && (got.IsError || ran != 1) ||
				test.denied != "" && (!got.IsError || !strings.Contains(said(got), test.denied) || ran != 0) {
				t.Errorf("%s with %s %q: ran %d times: %q", name, test.hook, test.do, ran, said(got))
			}
		}
	}
}

func TestParallelCallsStayParallel(t *testing.T) {
	g := guarded(t)
	c := connect(t, g.caller)
	// Each hook ends only when the hook of the other call runs, and each call only at its server with the other.
	g.does("pre", `: >"$HOME/arrived.$$"
i=0
while [ "$(ls "$HOME"/arrived.* | wc -l)" -lt 2 ]; do i=$((i+1)); [ $i -gt 2000 ] && exit 1; sleep 0.01; done`)
	first := c.later(context.Background(), "write_beds", "beds__meet")
	second := c.later(context.Background(), "write_beds", "beds__meet")
	for _, call := range []<-chan string{first, second} {
		if got := await(t, call); got != "met" {
			t.Error(got)
		}
	}
}

func TestACancelledCallEndsItsHooks(t *testing.T) {
	g := guarded(t)
	graces(t, 100*time.Millisecond, 100*time.Millisecond)
	c := connect(t, g.caller)
	folder := signalFolder(t)
	g.does("pre", fmt.Sprintf(`sleep 30 &
echo "$$ $!" >%[1]s/new && mv %[1]s/new %[1]s/pid-hook
wait`, catalog.ShellWord(folder)))
	ctx, cancel := context.WithCancel(context.Background())
	done := c.later(ctx, "write_beds", "beds__dig")
	pids := started(t, folder, "hook")
	cancel()
	await(t, done)
	gone(t, pids)
	g.does("pre", "")
	c.use("write_beds", "beds__dig")
	if got := len(g.logged("call beds dig")); got != 1 {
		t.Errorf("the server got %d calls", got)
	}
}

func TestAHiddenToolRunsNoHook(t *testing.T) {
	g := guarded(t)
	g.does("pre", decides("deny", "no digging"))
	reader := g.caller
	reader.Role = "reader"
	for _, saved := range []bool{false, true} {
		if saved {
			g.check("beds")
		}
		c := connect(t, reader)
		same(t, fmt.Sprintf("call_read, saved %t", saved), func(name string) string {
			return said(c.with(inCodex, callRead, tool(name)))
		}, "beds__dig", "beds__xyz")
	}
	narrow := g.caller
	narrow.Role = "narrow"
	c := connect(t, narrow)
	same(t, "load", func(name string) string {
		return said(c.with(inCodex, "load", map[string]any{"name": name}))
	}, "hoses:h", "hoses:xyz")
	g.runs(nil)
}

func TestBrokenHooksLeaveTheStartAlone(t *testing.T) {
	g := guarded(t)
	g.require(requiredHook("absent@shed/hook/pre.sh"))
	g.files["beds/hooks/hooks.json"] = "{"
	g.publish()
	c := connect(t, g.caller)
	listed(t, c, "call_read", "execute", "load", "search", "write_beds", "write_mine")
	c.find(map[string]any{})
	c.refuse("write_beds", "beds__dig", "is missing")
}

func TestAnAsyncHookGoesToTheQueue(t *testing.T) {
	g := guarded(t)
	g.files["beds/hooks/hooks.json"] = `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","async":true,` +
		`"command":"sh \"${CLAUDE_PLUGIN_ROOT}/h/pre.sh\""}]}]}}`
	g.publish()
	c := connect(t, g.caller)
	// The hook waits for the answer of the call, so the call does not wait for the hook.
	g.does("pre", `i=0
while [ ! -e "$HOME/answered" ]; do i=$((i+1)); [ $i -gt 2000 ] && exit 1; sleep 0.01; done
: >"$HOME/finished"`)
	queues := func() []string {
		found, err := filepath.Glob(filepath.Join(g.beech, "queue", strings.Repeat("?", 32)))
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	// No test may leave a worker behind.
	t.Cleanup(func() {
		testrepo.Write(t, g.home, map[string]string{"answered": ""})
		waitFor(t, "the worker to end", func() bool { return len(queues()) == 0 })
	})
	c.with(inCodex, "write_beds", tool("beds__dig"))
	if exists(filepath.Join(g.home, "finished")) || len(queues()) != 1 {
		t.Fatalf("the call waited for its async hook, or queued nothing: %v", queues())
	}
	testrepo.Write(t, g.home, map[string]string{"answered": ""})
	waitFor(t, "the async hook", func() bool { return exists(filepath.Join(g.home, "finished")) })
	input := g.inputs("pre")[0]
	if input["tool_name"] != "mcp__plugin_beds_beds__dig" || input["session_id"] != "s-1" {
		t.Error(errors.New(asJSON(t, input)))
	}
}
