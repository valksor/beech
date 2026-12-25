package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/store"
)

// added declares a test server that a person added, which notes its calls as "mine" does.
func (l *lab) added(name, program string) {
	l.t.Helper()
	data, err := json.Marshal(l.program(program, nil))
	if err != nil {
		l.t.Fatal(err)
	}
	l.own = `"` + name + `":` + string(data)
}

func TestAnAddedServerAndAPackageServerOfTheSameName(t *testing.T) {
	// The name is taken by a server that a person added before the package came.
	l := newLab(t, func(l *lab) map[string]any {
		home, err := store.Open()
		if err != nil {
			t.Fatal(err)
		}
		if err := home.ReserveName(context.Background(), "beds"); err != nil {
			t.Fatal(err)
		}
		return map[string]any{"beds": l.program("theirs", nil)}
	})
	l.added("beds", "mine")
	l.rule = `"packages":["beds@shed"],"items":["server/beds"]`
	l.roles = `"their":{"items":["beds@shed/server/beds"],"write":true}`
	l.approvals["server/beds"] = `["look"]`
	l.configure()
	noWatch(t)

	c := connect(t, l.caller)
	listed(t, c, "call_read", "execute", "load", "search", "write_beds", "write_beds_beds")
	c.use("call_read", "mcp__beds__look", "mine ran look")
	c.use("write_beds", "mcp__beds__herb_pick", "mine ran herb.pick")
	c.use("write_beds", "mcp__beds__seed_row", "mine ran seed_row")
	c.use("write_beds_beds", "mcp__plugin_beds_beds__dig", "theirs ran dig")

	role := l.caller
	role.Role = "their"
	without := connect(t, role)
	listed(t, without, "call_read", "execute", "load", "search", "write_beds_beds")
	before := len(l.logged("call theirs"))
	for _, name := range []string{"mcp__beds__look", "beds__look"} {
		without.refuse("call_read", name, "is not available")
	}
	if got := len(l.logged("call theirs")); got != before {
		t.Errorf("the server of the package got %d calls more", got-before)
	}
}

func TestQuestionOfAnAddedServer(t *testing.T) {
	l := oneServer(t)
	l.added("shed", "talk-new")
	l.rule = `"items":["server/shed"]`
	l.configure()
	p := meet(t, l, newProtocol)
	call := &mcp.CallToolParams{
		Name: "write_shed", Arguments: map[string]any{"tool": "shed__talk", "arguments": order{Tag: "own", Questions: 1}},
	}
	contains(t, p.outcome(context.Background(), call), "own done: ")
	const want = `Question of the MCP server "shed" that you added, not of Beech:` + "\n"
	if asked := p.asked(); len(asked) != 1 || !strings.HasPrefix(asked[0].Message, want) {
		t.Errorf("asked: %+v", asked)
	}
}

func TestARuleValueOpensANewConnection(t *testing.T) {
	l := newLab(t, func(l *lab) map[string]any {
		return map[string]any{"beds": l.program("beds", map[string]any{"env": map[string]any{"ZONE": "${ZONE:-6}"}})}
	})
	noWatch(t)
	c := connect(t, l.caller)
	for i, test := range []struct {
		rule   string
		starts int
	}{
		{`"packages":["beds@shed"]`, 1},
		{`"packages":["beds@shed"],"env":{"ZONE":"7"}`, 2},
		{`"packages":["beds@shed"],"env":{"ZONE":"7"}`, 2},
		{`"packages":["beds@shed"],"env":{"ZONE":"8"}`, 3},
	} {
		l.rule = test.rule
		l.configure()
		c.use("write_beds", "dig", "beds ran dig")
		if got := l.pids("beds"); len(got) != test.starts {
			t.Errorf("step %d: processes %v, want %d", i, got, test.starts)
		}
	}
	gone(t, l.pids("beds")[:2])
}
