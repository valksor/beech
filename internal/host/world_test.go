package host

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
	"github.com/valksor/beech/internal/ui"
)

// hostWord makes the test binary act as "beech host", for the sample host.
const hostWord = "host-of-the-test"

// TestMain makes the test binary act as "beech host", or as the worker that a hook starts.
func TestMain(m *testing.M) {
	// The sandbox of Linux starts the test binary as its relay.
	sandbox.RunRelay()
	switch {
	case len(os.Args) == 3 && os.Args[1] == hooks.WorkerCommand:
		if err := hooks.Work(context.Background(), os.Args[2], false); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	case len(os.Args) == 2 && os.Args[1] == hostWord:
		// No test ever opens a browser.
		ui.OpenAddress = func(string) error { return errors.New("a test opens no browser") }
		if err := Run(context.Background(), os.Environ(), clean, testPages(), os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func clean(text string) string { return strings.ReplaceAll(text, "\x1b", "?") }

// files are those of the marketplace "garden": the package "beds" of the documentation, "seeds" with a command for a
// person only and an MCP server, and "notes" whose hooks keep their input.
func files() map[string]string {
	hook := func(name string) string { return `"command":"sh \"${CLAUDE_PLUGIN_ROOT}/h/` + name + `\""` }
	return map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"beds","source":"./beds"},
			{"name":"seeds","source":"./seeds"},{"name":"notes","source":"./notes"},
			{"name":"hives","source":"./hives"},
			{"name":"keepers","source":"./keepers"},{"name":"bees","source":"./bees"},
			{"name":"twin","source":"./twin"},{"name":"pair","source":"./pair"}]}`,
		"notes/hooks/hooks.json": `{"hooks":{
			"PostToolUse":[{"hooks":[{"type":"command",` + hook("keep.sh") + `}]}],
			"Stop":[{"hooks":[{"type":"command",` + hook("keep.sh") + `}]}],
			"CwdChanged":[{"hooks":[{"type":"command",` + hook("keep.sh") + `}]}]}}`,
		"notes/h/keep.sh":               `cat >"$HOME/kept"`,
		"beds/skills/watering/SKILL.md": "---\ndescription: How to water the beds.\n---\nWater in the morning.\n",
		"beds/hooks/hooks.json": `{"hooks":{
			"SessionStart":[{"hooks":[{"type":"command",` + hook("soil.sh") + `}]}],
			"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command",` + hook("guard.sh") + `}]}]}}`,
		"beds/h/soil.sh": `cat >/dev/null
if [ -f "$HOME/soil" ]; then . "$HOME/soil"; fi
echo "The beds are dry."
`,
		"beds/h/guard.sh": `input=$(cat)
printf '%s' "$input" >"$HOME/guard.input"
echo x >>"$HOME/guard.count"
if [ -f "$HOME/guard" ]; then . "$HOME/guard"; fi
case "$input" in *"rm -rf"*)
	printf '%s' '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny",' \
		'"permissionDecisionReason":"Do not delete the beds."}}' ;;
esac
`,
		"seeds/commands/frost.md": "---\ndescription: Turn frost warnings on.\ndisable-model-invocation: true\n" +
			"argument-hint: <bed>\n---\nWarn.\n",
		"seeds/commands/sow.md": "---\ndescription: Sow one bed.\n---\nSow.\n",
		"seeds/.mcp.json":       `{"mcpServers":{"almanac":{"command":"almanac","args":["${BED_SOIL}"]}}}`,
		// "hives" has commands with their text in the declaration, and no rule turns it on by default.
		"hives/.claude-plugin/plugin.json": `{"name":"hives","userConfig":{"zone":{"type":"string","default":"east"}},
			"commands":{
			"label":{"content":"---\narguments: [bed, season]\n---\nLabel $bed for $season in ${user_config.zone}. Session ${CLAUDE_SESSION_ID}."},
			"smoke":{"content":"---\ndisable-model-invocation: true\n---\nSmoke $ARGUMENTS."},
			"close":{"content":"---\ndisable-model-invocation: true\n---\nClose."},
			"move":{"content":"Move."}}}`,
		"hives/hooks/hooks.json": `{"hooks":{
			"UserPromptExpansion":[{"matcher":"hives:close","hooks":[{"type":"command",` + hook("close.sh") + `}]},
				{"matcher":"hives:move","hooks":[{"type":"command",` + hook("move.sh") + `}]},
				{"matcher":"hives:label","hooks":[{"type":"command",` + hook("note.sh") + `}]}],
			"Stop":[{"hooks":[{"type":"command",` + hook("kept.sh") + `}]}]}}`,
		"hives/h/close.sh": `cat >/dev/null
printf '%s' '{"decision":"block","reason":"The hive stays open.\n\tCome back at noon.","systemMessage":"Closed."}'
`,
		"hives/h/move.sh": "cat >/dev/null\necho 'no ladder' >&2\nexit 1\n",
		"hives/h/note.sh": `cat >"$HOME/typed"
echo "The bees are calm."
`,
		"hives/h/kept.sh": `cat >"$HOME/hive.kept"`,
		// "keepers" has agents and needs "seeds". "bees" has a server, and nothing needs it.
		"keepers/.claude-plugin/plugin.json": `{"name":"keepers","dependencies":["seeds"]}`,
		"keepers/agents/keeper.md": "---\ndescription: Keep the garden.\nmodel: opus\n" +
			"tools: Read, Bash(git *), mcp__plugin_seeds_almanac, mcp__almanac__tides, mcp__plugin_bees_hum, " +
			"mcp__nothing__x\n---\nKeep.\n",
		"keepers/agents/plain.md": "---\ndescription: Help.\n---\nHelp with $ARGUMENTS.\n",
		"keepers/hooks/hooks.json": `{"hooks":{"PreToolUse":[{"matcher":"Task","hooks":[{"type":"command",` +
			hook("task.sh") + `}]}]}}`,
		"keepers/h/task.sh": `cat >"$HOME/task"`,
		"bees/.mcp.json":    `{"mcpServers":{"hum":{"command":"hum"}}}`,
		"bees/.lsp.json":    `{"comb":{"command":"comb"}}`,
		// "twin" has a server of the same name as that of "seeds", and "pair" needs both.
		"twin/.mcp.json":                  `{"mcpServers":{"almanac":{"command":"twin"}}}`,
		"pair/.claude-plugin/plugin.json": `{"name":"pair","dependencies":["seeds","twin"]}`,
		"pair/agents/both.md": "---\ndescription: Ask both.\n" +
			"tools: mcp__almanac__tides, mcp__plugin_twin_almanac__tides\n---\nAsk.\n",
	}
}

// world is an installed marketplace and a project directory.
type world struct {
	t                *testing.T
	beech, home, dir string
}

// beds is the rule that turns "beds" on in the project.
func newWorld(t *testing.T) *world {
	t.Helper()
	return newWorldOf(t, files())
}

// newWorldOf is newWorld with other files of the marketplace.
func newWorldOf(t *testing.T, content map[string]string) *world {
	t.Helper()
	beech := testrepo.Isolate(t)
	w := &world{t: t, beech: beech, home: os.Getenv("HOME"), dir: testrepo.Dir(t)}
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	found, err := home.Prepare(context.Background(), testrepo.New(t, content), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(home.Activate(context.Background(), found), found.Close()); err != nil {
		t.Fatal(err)
	}
	w.configure(`"rules":[{"name":"beds","directory":"` + w.dir + `","packages":["beds@garden"]}]`)
	return w
}

// configure writes config.json with the members.
func (w *world) configure(members string) {
	w.t.Helper()
	testrepo.Write(w.t, w.beech, map[string]string{"config.json": `{"version":1,"secret_store":"file",` + members + `}`})
}

// wait returns when the file in the home of the world has a line.
func (w *world) wait(name string) string {
	w.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(time.Millisecond) {
		if text := testrepo.Read(w.t, filepath.Join(w.home, name)); strings.HasSuffix(text, "\n") {
			return strings.TrimSpace(text)
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("no %s", name)
		}
	}
}

// does sets what a hook does before its own answer.
func (w *world) does(name, snippet string) {
	w.t.Helper()
	testrepo.Write(w.t, w.home, map[string]string{name: snippet})
}

// talk is a connection to Run in this process.
type talk struct {
	t       *testing.T
	in      *io.PipeWriter
	answers chan string
	ended   chan error
	next    int
	// notices are those that came between the answers.
	notices []answered
}

// silent starts a connection that no "hello" has greeted.
func silent(t *testing.T) *talk {
	t.Helper()
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	c := &talk{t: t, in: inWrite, answers: make(chan string, 100), ended: make(chan error, 1), next: 100}
	go func() {
		c.ended <- Run(context.Background(), os.Environ(), clean, testPages(), inRead, outWrite)
		_ = outWrite.Close() // reason: a pipe never fails to close
	}()
	go func() {
		defer close(c.answers)
		lines := bufio.NewReader(outRead)
		for {
			text, err := lines.ReadString('\n')
			if err != nil {
				return
			}
			c.answers <- strings.TrimSuffix(text, "\n")
		}
	}()
	t.Cleanup(c.close)
	return c
}

// dial starts a greeted connection.
func dial(t *testing.T) *talk {
	t.Helper()
	c := silent(t)
	c.call("hello", `{"version":1}`)
	return c
}

// close ends the input, and waits for the end of Run.
func (c *talk) close() {
	c.t.Helper()
	_ = c.in.Close() // reason: a pipe never fails to close
	for range c.answers {
	}
	if err, open := <-c.ended, c.ended; err != nil {
		c.t.Errorf("run: %v %v", err, open)
	}
	c.ended <- nil // a second close finds it
}

func (c *talk) write(line string) {
	c.t.Helper()
	if _, err := io.WriteString(c.in, line+"\n"); err != nil {
		c.t.Fatal(err)
	}
}

type answered struct {
	ID     any            `json:"id"`
	Method string         `json:"method"`
	Params map[string]any `json:"params"`
	Result map[string]any `json:"result"`
	Error  *struct {
		Code    string         `json:"code"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	} `json:"error"`
	raw string
}

func (a answered) code() string {
	if a.Error == nil {
		return ""
	}
	return a.Error.Code
}

func (c *talk) read() answered {
	c.t.Helper()
	for {
		got := c.line()
		if got.Method == "" {
			return got
		}
		c.notices = append(c.notices, got)
	}
}

// notice is the next one with the method.
func (c *talk) notice(method string) answered {
	c.t.Helper()
	for {
		for i, got := range c.notices {
			if got.Method == method {
				c.notices = append(c.notices[:i], c.notices[i+1:]...)
				return got
			}
		}
		got := c.line()
		if got.Method == "" {
			c.t.Fatalf("an answer and no notice: %s", got.raw)
		}
		c.notices = append(c.notices, got)
	}
}

func (c *talk) line() answered {
	c.t.Helper()
	select {
	case text := <-c.answers:
		result := answered{raw: text}
		if err := json.Unmarshal([]byte(text), &result); err != nil {
			c.t.Fatalf("%q: %v", text, err)
		}
		return result
	case <-time.After(60 * time.Second):
		c.t.Fatal("no answer")
		return answered{}
	}
}

// send writes a request, and returns its ID.
func (c *talk) send(method, params string) int {
	c.t.Helper()
	c.next++
	data, err := json.Marshal(map[string]any{"id": c.next, "method": method})
	if err != nil {
		c.t.Fatal(err)
	}
	line := string(data)
	if params != "" {
		line = strings.TrimSuffix(line, "}") + `,"params":` + params + "}"
	}
	c.write(line)
	return c.next
}

// ask sends a request and reads its answer, with no other request running.
func (c *talk) ask(method, params string) answered {
	c.t.Helper()
	id := c.send(method, params)
	got := c.read()
	if got.ID != float64(id) {
		c.t.Fatalf("another answer: %s", got.raw)
	}
	return got
}

// call is ask for a request that must work.
func (c *talk) call(method, params string) map[string]any {
	c.t.Helper()
	got := c.ask(method, params)
	if got.Error != nil || got.Result == nil {
		c.t.Fatalf("%s %s: %s", method, params, got.raw)
	}
	return got.Result
}

// quoted is a text as JSON.
func quoted(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// held is a session that a connection made.
type made struct{ handle, key string }

// session makes a session of the project with the further params.
func (w *world) session(c *talk, more string) made {
	w.t.Helper()
	got := c.call("session", `{"action":"new","directory":`+quoted(w.t, w.dir)+more+`}`)
	return made{got["handle"].(string), got["key"].(string)}
}

// of starts the params of a request on the session.
func (s made) of(more string) string { return `{"handle":"` + s.handle + `"` + more + `}` }
