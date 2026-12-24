package hooks

import (
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
)

// every is the tool name that stands for all tools.
const every = "*"

// Reach is what a host and the entry of its client can run of a session.
type Reach struct {
	Client        string
	Events, Tools []string
	// Entry reports whether the entry of the client runs the hooks of the event as it should.
	Entry func(event string) bool
}

// Send is what the host must send.
type Send struct {
	Events []string `json:"events"`
	Tools  []string `json:"tools"`
}

// Gap is what a required hook needs and neither side runs.
type Gap struct {
	Hook  string `json:"hook"`
	Event string `json:"event"`
	Tool  string `json:"tool,omitzero"`
}

// Cover says which events and tools the host must send, and what no side covers. The host gets each PreToolUse of its
// tools that a hook can match, because only it can ask a person, and else what the entry of the client does not run.
func Cover(view catalog.View, reach Reach) (Send, []Gap) {
	client := reach.Client
	if client == "" {
		client = ClaudeCode
	}
	on := slices.DeleteFunc(view.Hooks(), func(h catalog.Hook) bool { return h.Reason != "" || h.Unsupported != "" })
	// Claude Code runs the hooks of a project itself.
	if reach.Client != ClaudeCode {
		on = append(on, projectHooks(view)...)
	}
	requirements := view.Requirements()

	send := Send{Events: []string{}, Tools: []string{}}
	for _, event := range slices.Compact(slices.Sorted(slices.Values(reach.Events))) {
		if event != "PreToolUse" && reach.Entry(event) {
			continue
		}
		matchers := matchersOf(event, on, requirements)
		if len(matchers) == 0 {
			continue
		}
		if toolEvent(event) {
			tools := sent(client, event, reach.Tools, matchers)
			if len(tools) == 0 {
				continue
			}
			send.Tools = append(send.Tools, tools...)
		}
		send.Events = append(send.Events, event)
	}
	// Sorted in place, so that a list with nothing stays a list.
	slices.Sort(send.Tools)
	if send.Tools = slices.Compact(send.Tools); slices.Contains(send.Tools, every) {
		send.Tools = []string{every}
	}

	var gaps []Gap
	for _, requirement := range requirements {
		for _, needed := range needs(requirement, on) {
			for _, gap := range uncovered(client, reach, requirement.Hook, needed.event, needed.matcher) {
				if !slices.Contains(gaps, gap) {
					gaps = append(gaps, gap)
				}
			}
		}
	}
	return send, gaps
}

// matchersOf are those of the hooks of the event that are on, and of the required ones that are not there.
func matchersOf(event string, on []catalog.Hook, requirements []catalog.Requirement) []string {
	var result []string
	for _, h := range on {
		if h.Event == event {
			result = append(result, h.Matcher)
		}
	}
	for _, requirement := range requirements {
		for _, stored := range requirement.Events {
			if stored.Event == event {
				result = append(result, stored.Matcher)
			}
		}
	}
	return result
}

// sent are the tools of the host that one of the matchers takes. Beech runs the hooks of its own tools itself.
func sent(client, event string, tools, matchers []string) []string {
	return slices.DeleteFunc(slices.Clone(tools), func(tool string) bool {
		if strings.HasPrefix(tool, beechTools) {
			return true
		}
		names := toolNames(client, tool)
		if tool == "Monitor" && beforeTool(event) {
			names = append(names, "Bash")
		}
		return tool != every && !slices.ContainsFunc(matchers, func(m string) bool { return matches(m, event, names) })
	})
}

type need struct{ event, matcher string }

// needs are what a required hook stops: the events that the rule stored, and those of the hook now.
func needs(requirement catalog.Requirement, on []catalog.Hook) []need {
	var result []need
	for _, stored := range requirement.Events {
		result = append(result, need{stored.Event, stored.Matcher})
	}
	for _, h := range on {
		if requirement.Fits(h) {
			result = append(result, need{h.Event, h.Matcher})
		}
	}
	return result
}

// uncovered are the tools, or the event, of one need that neither side runs.
func uncovered(client string, reach Reach, hook, event, matcher string) []Gap {
	switch {
	case reach.Entry(event):
		return nil
	case !slices.Contains(reach.Events, event):
		return []Gap{{Hook: hook, Event: event, Tool: toolOf(event, matcher)}}
	case !toolEvent(event) || slices.Contains(reach.Tools, every):
		return nil
	}
	// Only a list of exact names says which tools there are to cover.
	if matcher == "" || matcher == every || !exactNames.MatchString(matcher) {
		return []Gap{{hook, event, toolOf(event, matcher)}}
	}
	var result []Gap
	for _, name := range strings.FieldsFunc(matcher, func(c rune) bool { return c == '|' || c == ',' }) {
		name = strings.TrimSpace(name)
		covered := slices.ContainsFunc(reach.Tools, func(tool string) bool {
			return slices.Contains(toolNames(client, tool), name)
		})
		if !covered && !strings.HasPrefix(name, beechTools) {
			result = append(result, Gap{hook, event, name})
		}
	}
	return result
}

// toolOf names the tools of a matcher, for an event that is about a tool.
func toolOf(event, matcher string) string {
	switch {
	case !toolEvent(event):
		return ""
	case matcher == "":
		return every
	}
	return matcher
}
