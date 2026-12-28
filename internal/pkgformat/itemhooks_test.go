package pkgformat

import (
	"encoding/json/jsontext"
	"testing"
)

func TestItemHandlers(t *testing.T) {
	declared := jsontext.Value(`{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"x","once":true}]}],` +
		`"Stop":"x"}`)
	with := func(name, layout string, support int) []Handler {
		return Handlers(Package{Layout: layout, Approval: Approval{support, "m"}, Components: []Component{
			{Kind: "hook", Name: name, File: "f", Declaration: declared, Replaced: true},
		}})
	}
	found := with("skill dig", layoutClaude, Since[itemHooks])
	if len(found) != 2 || found[0].Item != "skill/dig" || !found[0].Once || found[0].Matcher != "Bash" ||
		found[0].Event != "PreToolUse" || found[0].Unsupported != "" || found[1].Unsupported == "" {
		t.Errorf("%+v", found)
	}
	if found := with("command a b", layoutClaude, Since[itemHooks]-1); found[0].Item != "command/a b" || !found[0].Waits ||
		found[0].Unsupported == "" {
		t.Errorf("before the approval: %+v", found)
	}
	if found := with("skill dig", layoutCodex, Since[itemHooks]); found[0].Unsupported == "" {
		t.Errorf("Codex: %+v", found)
	}
	if found := with("agent sower", layoutClaude, Since[itemHooks]); len(found) != 0 {
		t.Errorf("an agent: %+v", found)
	}
}
