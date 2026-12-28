package hooks

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
)

// The clients that run "beech hook".
const (
	ClaudeCode = "claude-code"
	Codex      = "codex"
	OpenCode   = "opencode"
)

// checkClient refuses a client that has no "beech hook", and "--ask" where the client has no use for it.
func checkClient(request Request) error {
	switch {
	case !slices.Contains([]string{ClaudeCode, Codex, OpenCode}, request.Client):
		return fmt.Errorf("the client %q is not known: give %q, %q or %q", request.Client, ClaudeCode, Codex, OpenCode)
	case request.Ask && config.NoAsk(request.Client) != "":
		return errors.New("--ask cannot be used here: " + config.NoAsk(request.Client))
	}
	return nil
}

// Limit is the time that a client gives the entry of Beech, and the time that Beech gives the hooks of one event.
type Limit struct{ Entry, Total time.Duration }

// Limits are those of one event of a client. The entry of the client has the first one as its "timeout".
func Limits(client, event string) Limit {
	switch {
	case event == "SessionEnd" && client == Codex:
		return Limit{3 * time.Second, 2500 * time.Millisecond}
	case event == "SessionEnd":
		return Limit{30 * time.Second, 28 * time.Second}
	}
	return Limit{600 * time.Second, 590 * time.Second}
}

// Events are those of the client that Beech knows.
func Events(client string) []string {
	switch client {
	case Codex:
		return slices.Clone(codexEvents)
	case OpenCode:
		return slices.Clone(openCodeEvents)
	}
	return pkgformat.Events()
}

var codexEvents = []string{
	"SessionStart", "SessionEnd", "UserPromptSubmit", "PreToolUse", "PostToolUse", "PermissionRequest", "Stop",
	"SubagentStart", "SubagentStop", "PreCompact", "PostCompact",
}

// timeout is how long one hook can run. seconds is its declared "timeout", or 0.
func timeout(event string, seconds float64) time.Duration {
	switch {
	case seconds > 0:
		return time.Duration(min(seconds, 24*60*60) * float64(time.Second))
	case slices.Contains([]string{"UserPromptSubmit", "PreModelSwitch", "PostModelSwitch", "Interrupt"}, event):
		return 30 * time.Second
	case event == "SessionEnd":
		return 5 * time.Second
	}
	return 600 * time.Second
}

// toolEvent reports whether the event is about one tool call, so that a matcher and an "if" see the tool.
func toolEvent(event string) bool {
	return slices.Contains([]string{
		"PreToolUse", "PostToolUse", "PostToolUseFailure", "PermissionRequest", "PermissionDenied",
	}, event)
}

// beforeTool reports whether a hook of the event can change the input of a tool.
func beforeTool(event string) bool { return event == "PreToolUse" || event == "PermissionRequest" }

func stops(event string) bool { return event == "Stop" || event == "SubagentStop" }

// valueFields name the field that a matcher sees, for the events that are not about a tool. Those without an entry
// ignore the matcher.
var valueFields = map[string]string{
	"SessionStart": "source", "SessionEnd": "reason", "Notification": "notification_type",
	"SubagentStart": "agent_type", "SubagentStop": "agent_type", "PreCompact": "trigger", "PostCompact": "trigger",
	"PostModelSwitch": "to_model", "UserPromptExpansion": "command_name", "StopFailure": "error",
	"DirectoryAdded": "source", "Setup": "trigger", "InstructionsLoaded": "load_reason", "Interrupt": "source",
	"ConfigChange": "source", "PreModelSwitch": "to_model", "Elicitation": "mcp_server_name",
	"ElicitationResult": "mcp_server_name",
}
