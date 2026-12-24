package hooks

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"math"
	"path/filepath"
	"strings"

	"github.com/valksor/beech/internal/catalog"
)

// listLimit keeps the list below what the clients take as context of one hook.
const listLimit = 9000

const listIntro = "Skills of Beech. Load one with the Beech tool load and its name. The tool search finds commands, " +
	"agents and tools too."

// Catalog returns the list of the offered skills as context for the start of a session. It is nothing for another
// event, for a resumed session, which still has the list, and when nothing is offered.
func Catalog(_ context.Context, request Request) ([]byte, error) {
	if request.Client != ClaudeCode && request.Client != Codex {
		return nil, fmt.Errorf("the client %q is not known: give %q or %q", request.Client, ClaudeCode, Codex)
	}
	event, err := readEvent(request.Client, request.Input)
	if err != nil {
		return nil, err
	}
	if event.name != "SessionStart" || event.fields.text("source") == "resume" {
		return nil, nil
	}
	r := &runner{request: request}
	directory := request.Caller.Dir
	if set := value(request.Env, "CLAUDE_PROJECT_DIR"); request.Client == ClaudeCode && filepath.IsAbs(set) {
		directory = set
	}
	text := listText(r.resolve(existing(directory)))
	if text == "" {
		return nil, nil
	}
	result, err := json.Marshal(map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName": event.name, "additionalContext": text,
	}}, json.Deterministic(true), lenient)
	if err != nil {
		return nil, fmt.Errorf("encode the answer: %w", err)
	}
	return append(result, '\n'), nil
}

// listText shortens the descriptions, then drops them, and only then leaves out items.
func listText(view catalog.View) string {
	var text string
	for _, width := range []int{math.MaxInt, 200, 100, 60, 30, 0} {
		skills, packages := view.ItemEntries(width)
		var entries []catalog.Entry
		if len(skills) > 0 {
			entries = append(append(entries, catalog.Entry{Line: "Skills:"}), skills...)
		}
		if len(packages) > 0 {
			entries = append(append(entries, catalog.Entry{Line: "Commands and agents per package:"}), packages...)
		}
		total := 0
		for _, e := range entries {
			total += e.Items
		}
		if total == 0 {
			return ""
		}
		var hidden int
		text, hidden = catalog.Fit(listIntro, entries, total, listLimit, func(hidden int) string {
			return fmt.Sprintf("\nNot listed here: %s. search finds them.", catalog.Plural(hidden, "item"))
		})
		if hidden == 0 {
			break
		}
	}
	return strings.TrimSpace(text)
}
