package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/dop251/goja"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/codemode"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/sandbox"
	sessions "github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/testrepo"
)

// codeTools are the read-only tools of the test server for programs.
func codeTools(server *mcp.Server, folder, name string) {
	object := map[string]any{"type": "object"}
	answer := func(text string) *mcp.CallToolResult {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
	}
	add := func(tool string, handler mcp.ToolHandler) {
		server.AddTool(&mcp.Tool{
			Name: tool, Description: "For a program", InputSchema: object,
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
		}, func(ctx context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			note(folder, "call %s %s %s", name, tool, request.Params.Arguments)
			return handler(ctx, request)
		})
	}
	var lock sync.Mutex
	arrived, both := 0, make(chan struct{})
	add("pair", func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		lock.Lock()
		if arrived++; arrived == 2 {
			close(both)
		}
		lock.Unlock()
		select {
		case <-both:
			return answer("paired"), nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	add("wait", func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if !until(ctx, filepath.Join(folder, "release")) {
			note(folder, "cancelled %s wait", name)
			return nil, ctx.Err()
		}
		return answer("released"), nil
	})
	add("broken", func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		result := answer("the bed is frozen")
		result.IsError = true
		return result, nil
	})
	add("rows", func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		result := answer("two beds")
		result.StructuredContent = json.RawMessage(`{"beds":["sun","shade"]}`)
		return result, nil
	})
}

// coded is a lab whose server "beds" has the tools for programs.
func coded(t *testing.T) *lab {
	t.Helper()
	// A worker with the race detector would sleep one second at its end.
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	l := oneServer(t)
	l.signal("code-beds")
	l.approvals["beds"] = `["look","pair","wait","broken","rows"]`
	l.configure()
	return l
}

func (c *toolClient) script(code string) *mcp.CallToolResult {
	c.t.Helper()
	return c.invoke(executeName, map[string]any{"code": code})
}

// value is the JSON of what a program returned.
func (c *toolClient) value(code string) string {
	c.t.Helper()
	result := c.script(code)
	if result.IsError {
		c.t.Fatalf("%s: %s", code, said(result))
	}
	var out struct {
		Result json.RawMessage `json:"result"`
	}
	text, _ := result.Content[0].(*mcp.TextContent)
	if err := json.Unmarshal([]byte(text.Text), &out); err != nil {
		c.t.Fatalf("%s: %v: %s", code, err, said(result))
	}
	return string(out.Result)
}

func (c *toolClient) returns(code, want string) {
	c.t.Helper()
	if got := c.value(code); got != want {
		c.t.Errorf("%s\ngave %s\nwant %s", code, got, want)
	}
}

func (c *toolClient) fails(code string, parts ...string) string {
	c.t.Helper()
	result := c.script(code)
	if !result.IsError {
		c.t.Fatalf("%s did not fail: %s", code, said(result))
	}
	contains(c.t, said(result), parts...)
	return said(result)
}

// workers are the running workers that this test binary started.
func workers(t *testing.T) []int {
	t.Helper()
	out, err := exec.Command("ps", "-A", "-o", "ppid=,pid=,args=").Output()
	if err != nil {
		t.Fatal(err)
	}
	var found []int
	for line := range strings.Lines(string(out)) {
		fields := strings.Fields(line)
		if len(fields) > 2 && fields[0] == strconv.Itoa(os.Getpid()) && strings.Contains(line, codemode.WorkerCommand) {
			pid, err := strconv.Atoi(fields[1])
			if err != nil {
				t.Fatal(err)
			}
			found = append(found, pid)
		}
	}
	return found
}

func TestAProgramChainsCalls(t *testing.T) {
	l := coded(t)
	c := connect(t, l.caller)
	// Each of the two calls is answered only when the other one is at the server.
	c.returns(`return (await Promise.all([call("beds__pair"), call("beds__pair")])).map(r => r.text)`,
		`["paired","paired"]`)
	c.returns(`
const rows = (await call("beds__rows")).structuredContent.beds
const seen = []
for (const bed of rows) seen.push((await call("beds__look", {bed})).text)
return seen`, `["beds ran look","beds ran look"]`)
	count(t, l, `call beds look {"bed":"s`, 2)
	c.returns(`
try { await call("beds__broken") } catch (e) { return "caught: " + e.message }`, `"caught: the bed is frozen"`)
	c.fails("const a = 1\nawait call(\"beds__broken\")\nreturn a", "at line 2", "the bed is frozen")
	c.returns(`return (await Promise.allSettled([call("beds__look"), call("beds__broken")])).map(r => r.status)`,
		`["fulfilled","rejected"]`)
	c.returns(`return (await search({kind: "tool", query: "look"})).matches.map(m => m.name)`, `["beds__look"]`)
	c.returns(`return (await load({name: "beds:s"})).includes("Beds.")`, "true")

	result := c.script(`console.log("sown", 2, {bed: "sun"}); text("done"); return null`)
	contains(t, said(result), `"output":"sown 2 {\"bed\":\"sun\"}\ndone\n"`, `"result":null`)
	c.returns(`await sleep(1); const x = 1`, "null")
}

func TestWhatAProgramCannotGive(t *testing.T) {
	c := connect(t, coded(t).caller)
	for _, code := range []string{
		`return () => 1`, `return 1n`, `const a = {}; a.a = a; return a`, `return Symbol("x")`,
	} {
		c.fails(code, "the return value is not JSON")
	}
	source, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	trace := []string{"goroutine", ".go:", os.TempDir(), source, "github.com/"}
	for code, parts := range map[string][]string{
		"let a = 1\nthrow new Error('dry')": {"at line 2", "Error: dry"},
		"\n\nnull.bed":                      {"at line 3", "TypeError"},
		"let = = 1":                         {"at line 1", "SyntaxError"},
		"let a\nlet a":                      {"SyntaxError", "already been declared"},
		"function f() { return f() }\nf()":  {"RangeError"},
		"throw {bed: 'sun'}":                {`{"bed":"sun"}`},
		"throw { toString() { throw 1 } }":  {"The program failed"},
		"throw { toString() { function f() { return f() } return f() } }": {"The program failed"},
		"console.log('before'); undefinedThing":                           {"before", "ReferenceError"},
		`await call("beds__look", 1n)`:                                    {"TypeError"},
	} {
		text := c.fails(code, parts...)
		for _, part := range trace {
			if strings.Contains(text, part) {
				t.Errorf("%q: the answer has %q: %s", code, part, text)
			}
		}
	}
}

func TestWhatAProgramDoesNotHave(t *testing.T) {
	l := coded(t)
	c := connect(t, l.caller)
	plain, err := goja.New().RunString("Object.getOwnPropertyNames(this)")
	if err != nil {
		t.Fatal(err)
	}
	names, _ := plain.Export().([]any)
	want := []string{"search", "load", "call", "console", "text", "sleep"}
	for _, name := range names {
		want = append(want, fmt.Sprint(name))
	}
	slices.Sort(want)
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	// Nothing besides the language and these functions: no file, no connection, no timer of the system.
	c.returns(`return Object.getOwnPropertyNames(globalThis).sort()`, string(data))
	c.returns(`return [typeof require, typeof fetch, typeof process, typeof setTimeout, typeof XMLHttpRequest,
		typeof eval("this.require"), typeof Function("return this.process")()]`,
		`["undefined","undefined","undefined","undefined","undefined","undefined","undefined"]`)
	c.fails(`await import("fs")`, "SyntaxError")
	c.fails(`import fs from "fs"`, "SyntaxError")
	// The comment would make the engine read the file.
	file := filepath.Join(testrepo.Dir(t), "map")
	testrepo.Write(t, filepath.Dir(file), map[string]string{"map": "not a map"})
	c.returns("return eval(\"1 //# sourceMappingURL=file://"+file+"\")", "1")
}

func TestAProgramCannotWrite(t *testing.T) {
	l := coded(t)
	l.bin("frost", "echo x\n")
	caller := l.caller
	caller.RunTool = true
	c := connect(t, caller)
	listed(t, c, "call_read", "execute", "load", "run", "search", "write_beds")
	for _, code := range []string{
		`call("beds__dig")`, `call("mcp__plugin_beds_beds__dig")`, `call("write_beds", {tool: "beds__dig"})`,
		`call("dig")`, `call("beds__data")`, `call("run", {package: "beds", command: ["frost"]})`,
		`call("execute", {code: "1"})`, `call("mcp__beech__execute", {code: "1"})`, `call("mcp__beech__write_beds")`,
		`load({name: "execute"})`, `load({name: "run"})`, `load({name: "write_beds"})`,
	} {
		c.fails("await " + code)
	}
	for _, line := range l.logged("call ") {
		if !strings.HasPrefix(line, "call beds look") {
			t.Errorf("a server got %q", line)
		}
	}
	c.fails(`await execute({code: "1"})`, "ReferenceError")
	c.fails(`await run({})`, "ReferenceError")
}

func TestExecuteIsNotADirectTool(t *testing.T) {
	l := coded(t)
	if _, found := direct(t, l).toolList()[executeName]; found {
		t.Error("execute is a direct tool")
	}
	tool := connect(t, l.caller).toolList()[executeName]
	if tool == nil || !tool.Annotations.ReadOnlyHint {
		t.Fatalf("%+v", tool)
	}
	first, _, _ := strings.Cut(tool.Description, "\n")
	if len(tool.Description) > maxDescription || len(first) > maxFirstLine {
		t.Errorf("the description has %d bytes, and its first line %d", len(tool.Description), len(first))
	}
}

// A call of a program follows the role, the session and the marks, as each call does.
func TestAProgramSeesWhatTheCallerSees(t *testing.T) {
	l := coded(t)
	l.files["beds/commands/consent.md"] = "---\ndescription: Consent\ndisable-model-invocation: true\n---\nYes.\n"
	l.publish()
	c := connect(t, l.caller)
	c.returns(`return (await search({})).matches.map(m => m.name).includes("beds:consent")`, "false")
	c.fails(`await load({name: "beds:consent"})`, "only a person")

	const loads = `await load({name: "beds:s"})`
	c.returns("return ("+loads+").length > 0", "true")
	l.roles = `"none":{"packages":[]}`
	l.configure()
	none := l.caller
	none.Role = "none"
	hidden := connect(t, none)
	hidden.fails(loads, "not available")
	hidden.fails(`await call("beds__look")`, "not available")
	hidden.returns(`return (await search({})).total`, "0")

	off := l.caller
	off.Session = func() catalog.Session {
		return catalog.Session{Given: true, Off: []string{"beds@shed/skill/s", "beds@shed/server/beds"}}
	}
	turned := connect(t, off)
	turned.fails(loads, "not available")
	turned.fails(`await call("beds__look")`, "not available")
}

// The role is read again at each call of a program.
func TestANarrowerRoleBetweenTwoCalls(t *testing.T) {
	l := coded(t)
	l.roles = `"reader":{"all":true}`
	l.configure()
	caller := l.caller
	caller.Role = "reader"
	c := connect(t, caller)
	done := make(chan string, 1)
	go func() {
		result, err := c.session.CallTool(context.Background(), &mcp.CallToolParams{
			Name: executeName, Arguments: map[string]any{"code": `
await call("beds__look")
await call("beds__wait")
await call("beds__look")`},
		})
		if err != nil {
			done <- err.Error()
			return
		}
		done <- said(result)
	}()
	l.waitLogged("call beds wait", 1)
	l.roles = `"reader":{"packages":[]}`
	l.configure()
	l.signal("release")
	got := await(t, done)
	contains(t, got, "not available")
	count(t, l, "call beds look", 1)
}

func TestAQuestionOfAServerInAProgramIsDeclined(t *testing.T) {
	for _, version := range versions {
		t.Run(version, func(t *testing.T) {
			l := talkLab(t, version, nil)
			c := meet(t, l, version)
			const asks = `return (await call("beds__look", {tag: "a", questions: 2})).text`
			contains(t, c.value(asks), "a done:")
			if len(c.asked()) != 0 {
				t.Errorf("the person was asked %v", c.asked())
			}
			answers := l.logged("answer a ")
			if len(answers) != 2 || !strings.Contains(answers[0], "decline") || !strings.Contains(answers[1], "decline") {
				t.Errorf("the server got %v", answers)
			}
			// A client that shows no question gets what a normal call of it gets.
			plain := connectAs(t, l.caller, nil, version)
			plain.fails(asks, "the MCP server \"beds\"")
		})
	}
}

func TestHooksOfCallsInAProgram(t *testing.T) {
	g := hosted(t)
	g.approvals["beds"] = `["look","rows"]`
	g.signal("code-beds")
	g.configure()
	first, _ := g.stored(sessions.Session{Person: true, ID: "spring"})
	c := g.client(first)
	g.does("pre", `case "$input" in
*frost*) `+decides("deny", "no frost")+` ;;
*) `+prints("PreToolUse", map[string]any{"additionalContext": "mind the beds"})+` ;;
esac`)
	g.does("matched", "")
	g.does("post", "")
	g.does("failure", "")
	// The call ID of the program is not the one of its calls, so that no call takes the answer of another.
	result := c.with(mcp.Meta{"claudecode/toolUseId": "toolu_1"}, executeName, map[string]any{"code": `
const first = await call("beds__look", {bed: "sun"})
const again = await call("beds__look", {bed: "sun"})
try { await call("beds__look", {bed: "frost"}) } catch (e) { return [first.text, again.text, e.message] }`})
	if result.IsError {
		t.Fatal(said(result))
	}
	contains(t, said(result), "beds ran look", "no frost", "mind the beds")
	g.runs(map[string]int{"pre": 3, "matched": 3, "post": 2})

	// The session asks a person for a normal call, but a program is asked nothing.
	g.does("pre", decides("ask", "are you sure"))
	c.fails(`await call("beds__look")`, hooks.AskText)

	for name, tool := range map[string]string{"beds:s": "Skill", "beds:sower": "Task"} {
		g.does("pre", "")
		g.does("matched", "")
		c.value(fmt.Sprintf(`return (await load({name: %q})).length`, name))
		inputs := g.inputs("matched")
		if len(inputs) != 1 || inputs[0]["tool_name"] != tool {
			t.Errorf("%s: the hook got %v", name, inputs)
		}
	}
	g.does("pre", decides("deny", "no sowing"))
	c.fails(`await load({name: "beds:sower"})`, "no sowing")

	// What a program loads and calls is kept for the host, as for each load and call.
	handle, folder := g.stored(sessions.Session{ID: "summer"})
	other := g.client(handle)
	g.does("pre", "")
	other.value(`await load({name: "beds:s"}); await call("beds__look")`)
	loaded, err := sessions.Loaded(folder)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"beds@shed/skill/s", "beds@shed/server/beds/look"} {
		if !slices.Contains(loaded, ref) {
			t.Errorf("the session loaded %v, without %s", loaded, ref)
		}
	}
}

// A call that reached its server has the hooks after it, also when the program did not wait for it.
func TestHooksAfterACallThatAProgramDoesNotWaitFor(t *testing.T) {
	g := hosted(t)
	g.approvals["beds"] = `["look","rows"]`
	g.signal("code-beds")
	g.configure()
	first, _ := g.stored(sessions.Session{Person: true, ID: "spring"})
	c := g.client(first)
	for _, name := range []string{"pre", "matched", "post", "failure"} {
		g.does(name, "")
	}
	c.returns(`call("beds__look", {bed: "sun"}); return 1`, "1")
	g.runs(map[string]int{"pre": 1, "matched": 1, "post": 1})
}

func TestARequiredHookInAProgram(t *testing.T) {
	g := guarded(t)
	g.signal("code-beds")
	g.approvals["beds"] = `["look"]`
	g.require(requiredHook("beds@shed/hook/pre.sh"))
	c := connect(t, g.caller)
	g.does("pre", `case "$input" in *frost*) exit 2 ;; esac`)
	c.returns(`return (await call("beds__look", {bed: "sun"})).text`, `"beds ran look"`)
	g.forget("pre")
	c.fails(`await call("beds__look", {bed: "frost"})`, "blocked")
	if len(g.inputs("pre")) != 1 {
		t.Errorf("the hook ran %d times", len(g.inputs("pre")))
	}
}

// ends starts a program that waits in a call, ends it as end does, and expects that nothing stays.
func ends(t *testing.T, end func(c *toolClient, cancel context.CancelFunc)) {
	t.Helper()
	l := coded(t)
	l.signal("child-beds")
	folder := signalFolder(t)
	l.bin("slow", fmt.Sprintf("sleep 30 &\necho \"$$ $!\" >%[1]s/new && mv %[1]s/new %[1]s/pid-slow\nwait\n",
		catalog.ShellWord(folder)))
	l.publish()
	l.programs = fmt.Sprintf(`"slow":{"source":%q,"package":"beds@shed","command":["slow"]}`, l.source())
	l.configure()
	c := connect(t, l.caller)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		// reason: the call fails, because it is ended
		_, _ = c.session.CallTool(ctx, &mcp.CallToolParams{
			Name: executeName, Arguments: map[string]any{"code": waitsTwice},
		})
	}()
	l.waitLogged("call beds wait", 1)
	program := started(t, folder, "slow")
	running := workers(t)
	if len(running) != 1 {
		t.Fatalf("the workers are %v", running)
	}
	end(c, cancel)
	<-done
	gone(t, append(running, program...))
	l.waitLogged("cancelled beds wait", 1)
}

const waitsTwice = `await Promise.all([call("beds__wait"), call("program_slow")])`

func TestACancelledProgramLeavesNothing(t *testing.T) {
	ends(t, func(_ *toolClient, cancel context.CancelFunc) { cancel() })
}

func TestTheEndOfTheClientLeavesNothing(t *testing.T) {
	ends(t, func(c *toolClient, _ context.CancelFunc) {
		_ = c.input.Close() // reason: a pipe never fails to close
		<-c.done
	})
}

func TestTheEndOfTheServerLeavesNothing(t *testing.T) {
	ends(t, func(c *toolClient, _ context.CancelFunc) {
		c.stop()
		<-c.done
	})
}

func TestTimeAndCodeOfAProgram(t *testing.T) {
	c := connect(t, coded(t).caller)
	result := c.invoke(executeName, map[string]any{"code": "for (;;) {}", "timeout_seconds": 1})
	contains(t, said(result), "1 seconds", "time limit")
	if !result.IsError {
		t.Error("an endless program did not fail")
	}
	if running := workers(t); len(running) != 0 {
		t.Errorf("the workers are %v", running)
	}
	for _, seconds := range []int{0, 301} {
		result := c.invoke(executeName, map[string]any{"code": "return 1", "timeout_seconds": seconds})
		contains(t, said(result), "use 1 to 300")
	}
	long := "return 1 //" + strings.Repeat("x", codemode.MaxCode)
	c.fails(long, "over 100 KB")
	c.returns(long[:codemode.MaxCode], "1")
}

func TestASecretStaysFromAProgram(t *testing.T) {
	const secret = "s3cret-of-the-garden"
	t.Setenv("BEECH_PLANTED", secret)
	l := newLab(t, func(l *lab) map[string]any {
		return map[string]any{"beds": l.program("beds", map[string]any{"env": map[string]any{"GARDEN_KEY": "${GARDEN_KEY}"}})}
	})
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	l.signal("code-beds")
	l.approvals["beds"] = `["look","rows","broken"]`
	l.configure()
	l.keep("beds", "GARDEN_KEY", secret)
	c := connect(t, l.caller)
	// The test binary as a worker ends at once when it has a variable.
	got := c.value(`
const seen = [await load({name: "beds", kind: "server"}), await search({}), (await call("beds__look")).text]
for (const tool of ["beds__dig", "beds__wire", "beds__broken", "beds__missing"]) {
  try { await call(tool) } catch (e) { seen.push(e.message) }
}
return seen`)
	if !strings.Contains(got, "[redacted]") || strings.Contains(got, secret) {
		t.Errorf("the program got %s", got)
	}
}

func TestAProgramAndTheSandbox(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the test stands in for the sandbox of macOS")
	}
	l := coded(t)
	required := l.caller
	required.Session = func() catalog.Session { return catalog.Session{Maximum: &config.Grant{}} }
	strict, plain := connect(t, required), connect(t, l.caller)

	real := sandbox.Program
	t.Cleanup(func() { sandbox.Program = real })
	folder := testrepo.Dir(t)
	line := filepath.Join(folder, "line")
	spy := filepath.Join(folder, "sandbox-exec")
	testrepo.Write(t, folder, map[string]string{"sandbox-exec": fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$@\" >%s\nexec /usr/bin/env -i %s \"$@\"\n",
		catalog.ShellWord(line), real)})
	if err := os.Chmod(spy, 0o755); err != nil {
		t.Fatal(err)
	}
	sandbox.Program = spy
	for _, c := range []*toolClient{strict, plain} {
		if err := os.RemoveAll(line); err != nil {
			t.Fatal(err)
		}
		c.returns("return 1", "1")
		got := testrepo.Read(t, line)
		contains(t, got, "(deny default)", codemode.WorkerCommand)
		if strings.Contains(got, "network-outbound") || strings.Contains(got, "file-write*") {
			t.Errorf("the profile opens more than nothing: %s", got)
		}
	}

	sandbox.Program = filepath.Join(folder, "missing")
	strict.fails("return 1", "cannot start in its sandbox")
	plain.returns("return 1", "1")

	// A sandbox that is there and does not work is no reason to run without one.
	testrepo.Write(t, folder, map[string]string{"sandbox-exec": "#!/bin/sh\necho 'sandbox-exec: refused' >&2\nexit 71\n"})
	sandbox.Program = spy
	strict.fails("return 1", "cannot start in its sandbox")
	plain.fails("return 1", "cannot start in its sandbox")
}
