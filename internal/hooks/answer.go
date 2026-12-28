package hooks

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The decisions of a hook. A block of an event counts as a deny.
const (
	allow = "allow"
	ask   = "ask"
	deny  = "deny"
)

// answer is what one hook says about one call.
type answer struct {
	decision, reason string
	// context is for the agent, and person for the person.
	context, person []string
	// stop is "continue": false.
	stop       bool
	stopReason string
	// input is a changed input of the tool.
	input jsontext.Value
	// permissions and interrupt belong to a decision of PermissionRequest.
	permissions jsontext.Value
	interrupt   bool
	// top and specific are members that pass through: of the answer, and of "hookSpecificOutput".
	top, specific map[string]jsontext.Value
	// failure is set for a run that failed, and refused are the hosts that its sandbox did not let it reach.
	failure *Failure
	refused []string
	// blocked is a block with exit code 2.
	blocked bool
}

var (
	errOutput    = errors.New("its output is not a valid answer")
	missingFiles = []string{"no such file", "can't open"}
)

// readAnswer reads what a hook printed, as Claude Code does. A failed hook gives an error that does not quote it.
// strict is a hook whose failure blocks: for it, only the exit codes 0 and 2 count.
func readAnswer(event string, exit int, stdout, stderr string, strict bool) (answer, error) {
	text := strings.TrimSpace(stdout)
	object := strings.HasPrefix(text, "{") && strings.HasSuffix(text, "}")
	switch {
	case exit == 0 && object:
		return decodeAnswer(event, text)
	case exit == 0:
		return plainAnswer(event, text), nil
	case exit == 2:
		return blockingAnswer(event, text, stderr, object)
	}
	if !strict && object {
		if result, err := decodeAnswer(event, text); err == nil {
			return result, nil
		}
	}
	return answer{}, fmt.Errorf("exit code %d", exit)
}

// plainAnswer is output that is no JSON object: context for some events, and else nothing.
func plainAnswer(event, text string) answer {
	switch event {
	case "SessionStart", "UserPromptSubmit", "UserPromptExpansion", "PostModelSwitch", "PreCompact":
		if text != "" {
			return answer{context: []string{text}}
		}
	}
	return answer{}
}

// blockingAnswer is that of exit code 2. What it does depends on the event.
func blockingAnswer(event, text, stderr string, object bool) (answer, error) {
	said := strings.ToLower(stderr)
	missing := slices.ContainsFunc(missingFiles, func(m string) bool { return strings.Contains(said, m) })
	// Claude Code takes this as a script that is not there, and not as a block.
	if missing && text == "" && (stops(event) || event == "UserPromptSubmit") {
		return answer{}, errors.New("exit code 2, and a file of it seems to be missing")
	}
	var result answer
	if object {
		if found, err := decodeAnswer(event, text); err == nil {
			result = found
		}
	}
	reason := strings.TrimSpace(stderr)
	if result.decision == deny && result.reason != "" {
		reason = result.reason
	}
	switch {
	case event == "PreToolUse" || slices.Contains(blockEvents, event):
		result.decision, result.reason, result.input = deny, reason, nil
	case slices.Contains([]string{"SessionStart", "SubagentStart", "SessionEnd", "CwdChanged", "PostCompact", "PostModelSwitch"}, event):
		if reason != "" {
			result.person = append(result.person, reason)
		}
	}
	return result, nil
}

// output is the JSON object of a hook. Members of other names are not read.
type output struct {
	Continue         *bool           `json:"continue"`
	StopReason       string          `json:"stopReason"`
	SuppressOutput   *bool           `json:"suppressOutput"`
	SystemMessage    string          `json:"systemMessage"`
	TerminalSequence *string         `json:"terminalSequence"`
	Decision         string          `json:"decision"`
	Reason           string          `json:"reason"`
	Specific         *specificOutput `json:"hookSpecificOutput"`
}

// specificOutput is the part of the answer that belongs to one event.
type specificOutput struct {
	Event        string         `json:"hookEventName"`
	Permission   string         `json:"permissionDecision"`
	Why          string         `json:"permissionDecisionReason"`
	UpdatedInput jsontext.Value `json:"updatedInput"`
	Context      string         `json:"additionalContext"`
	Decision     *struct {
		Behavior     string         `json:"behavior"`
		UpdatedInput jsontext.Value `json:"updatedInput"`
		Permissions  jsontext.Value `json:"updatedPermissions"`
		Message      string         `json:"message"`
		Interrupt    bool           `json:"interrupt"`
	} `json:"decision"`
	UpdatedToolOutput    jsontext.Value `json:"updatedToolOutput"`
	UpdatedMCPToolOutput jsontext.Value `json:"updatedMCPToolOutput"`
	ClassifierContext    *string        `json:"classifierContext"`
	InitialUserMessage   *string        `json:"initialUserMessage"`
	SessionTitle         *string        `json:"sessionTitle"`
	ReloadSkills         *bool          `json:"reloadSkills"`
	SuppressPrompt       *bool          `json:"suppressOriginalPrompt"`
	Retry                *bool          `json:"retry"`
	Action               string         `json:"action"`
	Content              jsontext.Value `json:"content"`
}

// blockEvents take "decision": "block" at the top of the answer.
var blockEvents = []string{
	"UserPromptSubmit", "UserPromptExpansion", "PostToolUse", "PostToolUseFailure", "Stop", "SubagentStop", "PreCompact",
	"PostToolBatch", "TaskCreated", "TaskCompleted", "TeammateIdle", "ConfigChange", "PreModelSwitch", "Elicitation",
	"ElicitationResult",
}

func decodeAnswer(event, text string) (answer, error) {
	var read output
	if json.Unmarshal([]byte(text), &read) != nil {
		return answer{}, errOutput
	}
	result := answer{top: map[string]jsontext.Value{}, specific: map[string]jsontext.Value{}}
	if read.Continue != nil && !*read.Continue {
		result.stop, result.stopReason = true, read.StopReason
	}
	if read.SystemMessage != "" {
		result.person = []string{read.SystemMessage}
	}
	if err := pass(result.top, "terminalSequence", read.TerminalSequence); err != nil {
		return answer{}, err
	}
	switch {
	case read.Decision == "":
	case read.Decision != "block" && read.Decision != "approve":
		return answer{}, errOutput
	case event == "PreToolUse" && read.Decision == "approve":
		result.decision, result.reason = allow, read.Reason
	case event == "PreToolUse" || slices.Contains(blockEvents, event) && read.Decision == "block":
		result.decision, result.reason = deny, read.Reason
	}
	if read.Specific == nil {
		return result, nil
	}
	specific := read.Specific
	if specific.Event != event {
		return answer{}, fmt.Errorf("%w: \"hookEventName\" is not %q", errOutput, event)
	}
	if specific.Context != "" {
		result.context = []string{specific.Context}
	}
	if err := specific.decide(event, &result); err != nil {
		return answer{}, err
	}
	if result.input != nil && result.input.Kind() != '{' {
		return answer{}, errOutput
	}
	return result, errors.Join(
		passValue(result.specific, "updatedToolOutput", specific.UpdatedToolOutput),
		passValue(result.specific, "updatedMCPToolOutput", specific.UpdatedMCPToolOutput),
		pass(result.specific, "classifierContext", specific.ClassifierContext),
		pass(result.specific, "initialUserMessage", specific.InitialUserMessage),
		pass(result.specific, "sessionTitle", specific.SessionTitle),
		pass(result.specific, "reloadSkills", specific.ReloadSkills),
		pass(result.specific, "suppressOriginalPrompt", specific.SuppressPrompt),
	)
}

// decide reads what the hook decides about the event.
func (s *specificOutput) decide(event string, result *answer) error {
	switch event {
	case "PreToolUse":
		switch s.Permission {
		case "":
		case allow, ask, deny:
			result.decision, result.reason = s.Permission, s.Why
		case "defer":
			result.decision, result.reason = ask, s.Why
		default:
			return errOutput
		}
		result.input = s.UpdatedInput
	case "PreModelSwitch":
		if !slices.Contains([]string{"", allow, ask, deny}, s.Permission) {
			return errOutput
		}
		if s.Permission != "" && result.decision != deny {
			result.decision, result.reason = s.Permission, s.Why
		}
	case "PermissionDenied":
		return pass(result.specific, "retry", s.Retry)
	case "Elicitation", "ElicitationResult":
		return s.reply(result)
	case "PermissionRequest":
		if decision := s.Decision; decision != nil {
			if decision.Behavior != allow && decision.Behavior != deny {
				return errOutput
			}
			result.decision, result.reason = decision.Behavior, decision.Message
			result.input, result.permissions = decision.UpdatedInput, decision.Permissions
			result.interrupt = decision.Interrupt
		}
	}
	return nil
}

// reply reads the answer to a question of an MCP server. A block wins over it, as in Claude Code.
func (s *specificOutput) reply(result *answer) error {
	switch s.Action {
	case "":
	case "decline":
		result.decision = deny
	case "accept", "cancel":
		if result.decision == deny {
			return nil
		}
		if s.Action == "accept" {
			if err := passValue(result.specific, "content", s.Content); err != nil {
				return err
			}
		}
		return pass(result.specific, "action", &s.Action)
	default:
		return errOutput
	}
	return nil
}

func pass[T any](into map[string]jsontext.Value, name string, value *T) error {
	if value == nil {
		return nil
	}
	encoded, err := json.Marshal(*value)
	if err != nil {
		return fmt.Errorf("encode %q: %w", name, err)
	}
	into[name] = encoded
	return nil
}

func passValue(into map[string]jsontext.Value, name string, value jsontext.Value) error {
	if value != nil {
		into[name] = value.Clone()
	}
	return nil
}
