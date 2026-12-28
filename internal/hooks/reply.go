package hooks

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"
	"strings"
)

var (
	// contextEvents take "additionalContext" in Claude Code, and codexContext in Codex.
	contextEvents = []string{
		"SessionStart", "SubagentStart", "PostModelSwitch", "UserPromptSubmit", "UserPromptExpansion", "PreToolUse",
		"PostToolUse", "PostToolUseFailure", "Stop", "SubagentStop", "PostToolBatch",
	}
	codexContext = []string{"SessionStart", "SubagentStart", "UserPromptSubmit", "PreToolUse", "PostToolUse"}
)

// joined keeps several texts apart.
func joined(texts []string) string { return strings.Join(texts, "\n\n") }

// reply writes the verdict in the form of the client. It only has members that the client knows for the event.
func (r *runner) reply(v verdict) ([]byte, error) {
	name, codex := r.event.name, r.request.Client == Codex
	// Codex goes on with a call after "continue": false, so it is a deny there.
	if codex && beforeTool(name) && v.stop {
		if v.decision != deny {
			v.decision, v.reasons = deny, nil
		}
		v.reasons, v.stop = append(v.reasons, v.stopReasons...), false
	}
	reason := joined(v.reasons)
	if v.decision == deny {
		v.input = nil
		if reason == "" {
			reason = neutral
		}
	}
	// Claude Code takes the output of this event as instructions, and not as an answer.
	if name == "PreCompact" && !codex && v.decision != deny && !v.stop {
		return []byte(joined(v.contexts)), nil
	}

	top, specific := map[string]any{}, map[string]any{}
	if len(v.person) > 0 {
		top["systemMessage"] = strings.Join(v.person, "\n")
	}
	allowed := contextEvents
	if codex {
		allowed = codexContext
	}
	if slices.Contains(allowed, name) && len(v.contexts) > 0 {
		specific["additionalContext"] = joined(v.contexts)
	}
	if codex {
		if err := codexReply(name, v, reason, top, specific); err != nil {
			return nil, err
		}
	} else {
		claudeReply(name, v, reason, top, specific)
	}
	// "continue": false ends the turn, also when a hook wanted it to go on.
	if v.stop {
		top["continue"] = false
		if len(v.stopReasons) > 0 {
			top["stopReason"] = joined(v.stopReasons)
		}
		if stops(name) {
			delete(top, "decision")
			delete(top, "reason")
		}
	}
	if len(specific) > 0 {
		specific["hookEventName"] = name
		top["hookSpecificOutput"] = specific
	}
	if len(top) == 0 {
		return nil, nil
	}
	result, err := json.Marshal(top, json.Deterministic(true), lenient)
	if err != nil {
		return nil, fmt.Errorf("encode the answer: %w", err)
	}
	return append(result, '\n'), nil
}

func claudeReply(name string, v verdict, reason string, top, specific map[string]any) {
	for member, value := range v.top {
		top[member] = value
	}
	for member, value := range v.specific {
		specific[member] = value
	}
	switch name {
	case "PreToolUse":
		if v.decision != "" {
			specific["permissionDecision"] = v.decision
			if reason != "" {
				specific["permissionDecisionReason"] = reason
			}
		}
		if v.input != nil {
			specific["updatedInput"] = v.input
		}
	case "PreModelSwitch":
		if v.decision != "" {
			specific["permissionDecision"], specific["permissionDecisionReason"] = v.decision, reason
		}
	case "Elicitation", "ElicitationResult":
		// Claude Code did not read "decision" here before 2.1.284.
		if v.decision == deny {
			delete(specific, "content")
			specific["action"] = "decline"
		}
	case "PermissionRequest":
		decision := map[string]any{"behavior": v.decision}
		switch v.decision {
		case allow:
			if v.input != nil {
				decision["updatedInput"] = v.input
			}
			if v.permissions != nil {
				decision["updatedPermissions"] = v.permissions
			}
		case deny:
			decision["message"] = reason
			if v.interrupt {
				decision["interrupt"] = true
			}
		default:
			return
		}
		specific["decision"] = decision
	default:
		if v.decision == deny {
			top["decision"], top["reason"] = "block", reason
		}
	}
}

// codexReply writes only what Codex knows, because it takes an answer with other members as failed.
func codexReply(name string, v verdict, reason string, top, specific map[string]any) error {
	switch name {
	case "PreToolUse":
		switch {
		case v.decision == deny:
			specific["permissionDecision"], specific["permissionDecisionReason"] = deny, reason
		case v.input != nil:
			// Codex has no other form for a changed input.
			specific["permissionDecision"], specific["updatedInput"] = allow, v.input
		}
	case "PermissionRequest":
		switch {
		case v.decision == deny:
			specific["decision"] = map[string]any{"behavior": deny, "message": reason}
		// Codex cannot take what comes with the allow, so a person decides.
		case v.decision == allow && v.input == nil && v.permissions == nil && !v.interrupt:
			specific["decision"] = map[string]any{"behavior": allow}
		}
	case "PreCompact":
		if v.decision == deny {
			top["continue"], top["stopReason"] = false, reason
		}
	case "PostToolUse", "UserPromptSubmit", "Stop", "SubagentStop":
		texts := v.reasons
		if v.decision == deny && len(texts) == 0 {
			texts = []string{reason}
		}
		if stops(name) {
			texts = append(texts, v.contexts...)
		}
		if name == "PostToolUse" {
			replaced, err := replacedOutput(v.specific)
			if err != nil {
				return err
			}
			texts = append(texts, replaced...)
		}
		if len(texts) > 0 {
			top["decision"], top["reason"] = "block", joined(texts)
		}
	}
	return nil
}

// replacedOutput is the output that a hook gave in place of that of a tool. Codex shows the agent the reason of a
// block instead of the output, so the agent does not get the old one.
func replacedOutput(specific map[string]jsontext.Value) ([]string, error) {
	var result []string
	for _, member := range slices.Sorted(maps.Keys(specific)) {
		if member != "updatedToolOutput" && member != "updatedMCPToolOutput" {
			continue
		}
		text := string(specific[member])
		if specific[member].Kind() == '"' {
			if err := json.Unmarshal(specific[member], &text); err != nil {
				return nil, fmt.Errorf("decode the new output of the tool: %w", err)
			}
		}
		result = append(result, text)
	}
	return result, nil
}
