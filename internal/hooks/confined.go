package hooks

import (
	"errors"
	"slices"
)

// Without the grant "decide", a confined hook could run any command through the client with these.
var (
	// changedResults are those that replace what a tool said.
	changedResults = []string{"updatedToolOutput", "updatedMCPToolOutput"}
	// dropped count as not said: they speak as the person, to the classifier of permissions or to the terminal.
	droppedSpecific = []string{"initialUserMessage", "classifierContext"}
)

const droppedTop = "terminalSequence"

var errDecide = errors.New("it changed the input or the result of a tool, and a hook in the sandbox needs the grant " +
	"\"decide\" for that")

// undecided takes out of the answer of a confined hook what it may not do. Deny, ask, context and block stay.
func undecided(result *answer) error {
	if result.input != nil || slices.ContainsFunc(changedResults, func(name string) bool {
		return result.specific[name] != nil
	}) {
		return errDecide
	}
	if result.decision == allow {
		result.decision, result.reason = "", ""
	}
	result.permissions = nil
	delete(result.top, droppedTop)
	for _, name := range droppedSpecific {
		delete(result.specific, name)
	}
	return nil
}
