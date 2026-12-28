package pkgformat

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"strings"
)

// itemHooks is what Since calls the hooks in the front matter of a skill or a command.
const itemHooks = "hooks of a skill"

// ofItem is the item whose front matter has the component of kind "hook", as "<kind>/<name>", or "".
func (c Component) ofItem() string {
	kind, name, _ := strings.Cut(c.Name, " ")
	switch kind {
	case "skill", "command", "agent":
		return kind + "/" + name
	}
	return ""
}

// itemHandlers reads the hooks of one item. Claude Code ignores those of an agent of a package, so they are none.
func itemHandlers(component Component, codex bool) []Handler {
	item := component.ofItem()
	var events object
	if strings.HasPrefix(item, "agent/") || json.Unmarshal(component.Declaration, &events) != nil {
		return nil
	}
	var result []Handler
	for _, event := range sortedKeys(events) {
		var groups []Component
		var list []jsontext.Value
		if json.Unmarshal(events[event], &list) != nil {
			groups = []Component{{Name: event, Declaration: events[event]}}
		}
		for _, group := range list {
			groups = append(groups, Component{Name: event, Declaration: group})
		}
		for _, group := range groups {
			for _, handler := range groupHandlers(group, codex) {
				if handler.Item = item; codex && handler.Unsupported == "" {
					handler.Unsupported = "Codex runs no hook of a skill"
				}
				result = append(result, handler)
			}
		}
	}
	return result
}
