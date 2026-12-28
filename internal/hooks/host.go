package hooks

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
)

// hostEvents are those that a host can send, and the field of Claude Code of each of its own.
var hostEvents = map[string]map[string]string{
	"PreToolUse":         toolFields(nil),
	"PostToolUse":        toolFields(map[string]string{"result": "tool_response"}),
	"PostToolUseFailure": toolFields(map[string]string{"error": "error"}),
	"PermissionRequest":  {"tool": "tool_name", "input": "tool_input"},
	"UserPromptSubmit":   {"prompt": "prompt"},
	"SessionStart":       {"source": "source"},
	"Stop":               stopFields,
	"SubagentStop":       stopFields,
	"SubagentStart":      {"agent": "agent_type"},
	"PreCompact":         {"trigger": "trigger", "instructions": "custom_instructions"},
	"PermissionDenied":   toolFields(map[string]string{"reason": "reason"}),
	"TaskCreated":        taskFields,
	"TaskCompleted":      taskFields,
	"Interrupt":          {"source": "source", "reason": "reason"},
	"PreModelSwitch":     {"from": "from_model", "to": "to_model"},
	"PostModelSwitch":    {"from": "from_model", "to": "to_model"},
	"Notification":       {"type": "notification_type", "message": "message"},
	"SessionEnd":         {"reason": "reason"},
	"CwdChanged":         {"directory": "old_cwd"},
	"DirectoryAdded":     {"directory": "directory", "source": "source"},
}

var stopFields = map[string]string{"message": "last_assistant_message", "agent": "agent_type", "continued": "stop_hook_active"}

var taskFields = map[string]string{"id": "task_id", "subject": "task_subject", "description": "task_description"}

func toolFields(more map[string]string) map[string]string {
	result := map[string]string{"tool": "tool_name", "input": "tool_input", "call_id": "tool_use_id"}
	for name, field := range more {
		result[name] = field
	}
	return result
}

// HostFields are the fields of an event that a host can send, by their names of the host, with those of Claude Code.
// It is nil for an event that no host sends.
func HostFields(event string) map[string]string { return hostEvents[event] }

// HostEvent is one event that a host sends itself.
type HostEvent struct {
	// Client selects the tool names. It can be empty.
	Client, Name string
	// Directory is the current one. That of the project is the one of the caller.
	Directory string
	Caller    catalog.Caller
	Env       []string
	Clean     func(string) string
	// Call is that of a Request.
	Call Caller
	// Members are those of the event, by their names in Claude Code.
	Members map[string]jsontext.Value
}

// HostAnswer is what all hooks of an event of a host say.
type HostAnswer struct {
	Decision string         `json:"decision"`
	Reason   string         `json:"reason,omitzero"`
	Message  string         `json:"message,omitzero"`
	Context  string         `json:"context,omitzero"`
	Input    jsontext.Value `json:"input,omitzero"`
	Result   jsontext.Value `json:"result,omitzero"`
	EndTurn  bool           `json:"end_turn"`
	Continue bool           `json:"continue"`
	Hooks    []Ran          `json:"hooks"`
}

// ErrToolShape says that Beech cannot read the tool call. It never quotes it.
var ErrToolShape = errors.New("beech cannot read the input of this tool")

// RunHost runs the hooks of the event. An error means that the host cannot know what the hooks allow.
func RunHost(ctx context.Context, sent HostEvent) (_ HostAnswer, err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("a fault of Beech stopped the hooks")
		}
	}()
	client := sent.Client
	if client == "" {
		client = ClaudeCode
	}
	none := HostAnswer{Decision: noResult, Hooks: []Ran{}}
	ctx, cancel := context.WithTimeout(ctx, Limits(ClaudeCode, sent.Name).Total)
	defer cancel()
	r := &runner{
		request: Request{Client: client, Env: sent.Env, Caller: sent.Caller, Clean: sent.Clean, Call: sent.Call}, ending: ctx,
		projectDir: sent.Caller.Dir, home: value(sent.Env, "HOME"), ownProjectHooks: sent.Client == ClaudeCode,
	}
	name, err := encode(sent.Name)
	if err != nil {
		return none, err
	}
	directory, err := encode(sent.Directory)
	if err != nil {
		return none, err
	}
	members := fields{"hook_event_name": name, "cwd": directory}
	for field, content := range sent.Members {
		members[field] = content
	}
	r.event = event{name: sent.Name, directory: sent.Directory, fields: members}
	// Beech runs the hooks of its own tools itself.
	if toolEvent(sent.Name) && strings.HasPrefix(members.text("tool_name"), beechTools) {
		return none, nil
	}
	r.find()
	if err := r.identify(); err != nil {
		return none, err
	}
	if err := r.event.split(client); err != nil {
		return none, err
	}
	if r.event.unreadable {
		return none, ErrToolShape
	}
	call, err := r.shareable()
	if err != nil {
		return none, err
	}
	result, err := r.once(call, byHost)
	if err != nil {
		return none, err
	}
	r.follow(result)
	// Only a person that the host can ask keeps an "ask", and only before the call.
	r.request.Ask = r.project.Session.Person && sent.Name == "PreToolUse"
	r.refuseAsk(&result)
	return r.hostAnswer(result)
}

// denying are the events that a hook can refuse. A block of the others is a text for the agent.
var denying = []string{"PreToolUse", "PermissionRequest", "UserPromptSubmit", "PreCompact", "PreModelSwitch", "TaskCreated", "TaskCompleted"}

// hostAnswer writes the verdict for a host, with only what the event can do.
func (r *runner) hostAnswer(v verdict) (HostAnswer, error) {
	name := r.event.name
	answer := HostAnswer{Decision: noResult, EndTurn: v.stop || v.interrupt, Hooks: v.ran}
	if answer.Hooks == nil {
		answer.Hooks = []Ran{}
	}
	contexts, person, reasons := v.contexts, v.person, v.reasons
	// A client stops its agent at "continue": false, so the call must not happen either.
	if beforeTool(name) && v.stop {
		if v.decision != deny {
			v.decision, reasons = deny, nil
		}
		reasons = append(slices.Clone(reasons), v.stopReasons...)
	}
	if v.decision == ask {
		reasons, person = []string{AskText}, append(slices.Clone(person), v.asked...)
	}
	switch {
	case stops(name):
		if v.decision == deny && !v.stop {
			answer.Continue, answer.Reason = true, joined(reasons)
		}
	case v.decision == deny && !slices.Contains(denying, name):
		contexts = append(slices.Clone(contexts), reasons...)
	case v.decision != "":
		answer.Decision, answer.Reason = v.decision, joined(reasons)
		if v.decision == deny && answer.Reason == "" {
			answer.Reason = neutral
		}
	}
	if v.stop && len(v.stopReasons) > 0 && !beforeTool(name) {
		person = append(slices.Clone(person), v.stopReasons...)
	}
	if name == "PreCompact" || slices.Contains(contextEvents, name) {
		answer.Context = joined(contexts)
	}
	if len(person) > 0 {
		answer.Message = r.request.Clean(strings.Join(person, "\n"))
	}
	switch {
	case answer.Decision == ask:
		// The host must run exactly what it asked the person about.
		if answer.Input = v.input; answer.Input == nil {
			answer.Input = r.event.fields["tool_input"]
		}
	case answer.Decision != deny:
		answer.Input = v.input
	}
	if name == "PostToolUse" {
		answer.Result = v.specific["updatedToolOutput"]
		if answer.Result == nil && strings.HasPrefix(r.event.fields.text("tool_name"), "mcp__") {
			answer.Result = v.specific["updatedMCPToolOutput"]
		}
		if answer.Result != nil && answer.Result.Kind() == 'n' {
			answer.Result = nil
		}
	}
	return answer, nil
}
