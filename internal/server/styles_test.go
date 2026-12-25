package server

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/catalog"
)

// Each recorded client, with its own capabilities and name, gets the same items and results.
func TestBothClientStylesGetTheSameAnswers(t *testing.T) {
	beech, dir := garden(t)
	caller := catalog.Caller{Dir: dir, Role: "full"}
	source := (&lab{t: t, caller: caller}).source()
	gardenConfig(t, beech, dir, roles+fmt.Sprintf(
		`,"programs":{"sow":{"source":%q,"package":"seeds@garden","command":["sh","scripts/sow.sh","100"]}}`, source))

	requests := []struct {
		tool      string
		arguments map[string]any
		want      string
	}{
		{"search", map[string]any{"query": "", "limit": maxLimit}, "tools:pruning"},
		{"load", map[string]any{"name": "tools:water", "arguments": "north"}, "north"},
		{"call_read", map[string]any{"tool": "program_sow", "arguments": map[string]any{}}, "4 rows"},
	}
	var first []response
	for _, file := range []string{"claude-code-2.1.357.jsonl", "codex-0.180.0.jsonl"} {
		send := serve(t, caller)
		var meta jsontext.Value
		for _, req := range recorded(t, file) {
			if req.Method == "subscriptions/listen" {
				continue
			}
			send.send(req.raw, req.ID)
			var message struct {
				Params struct {
					Meta jsontext.Value `json:"_meta"`
				} `json:"params"`
			}
			if err := json.Unmarshal(req.raw, &message); err != nil {
				t.Fatal(err)
			}
			meta = message.Params.Meta
		}
		for i, request := range requests {
			id := fmt.Sprintf("%s %d", file, i)
			raw, err := json.Marshal(map[string]any{
				"jsonrpc": "2.0", "id": id, "method": "tools/call",
				"params": map[string]any{"name": request.tool, "arguments": request.arguments, "_meta": meta},
			})
			if err != nil {
				t.Fatal(err)
			}
			got := send.send(raw, id)
			got.ID = nil
			all, err := json.Marshal(got.Result, json.Deterministic(true))
			if err != nil {
				t.Fatal(err)
			}
			if got.Error != nil || got.Result.IsError || !strings.Contains(string(all), request.want) {
				t.Errorf("%s, %s: %s %s", file, request.tool, got.text(), all)
			}
			if len(first) == i {
				first = append(first, got)
			} else if !reflect.DeepEqual(got.Result, first[i].Result) {
				t.Errorf("%s: %s differs from the other client: %s", file, request.tool, all)
			}
		}
	}
}
