package hooks

import (
	"errors"
	"fmt"
	"slices"

	"github.com/valksor/beech/internal/launch"
)

// Without the grant "decide", a confined hook could run any command through the client with these.
var (
	// changedResults are those that replace what a tool said.
	changedResults = []string{"updatedToolOutput", "updatedMCPToolOutput"}
	// dropped count as not said: they speak as the person, to the classifier of permissions or to the terminal.
	droppedSpecific = []string{"initialUserMessage", "classifierContext", "retry"}
)

const droppedTop = "terminalSequence"

var errDecide = errors.New("it changed the input or the result of a tool or answered a question, and a hook in the sandbox needs the grant " +
	"\"decide\" for that")

// hereDocumentError is the failure of a hook whose shell could not write a here-document: it did not work, whatever it
// answered.
type hereDocumentError string

func (e hereDocumentError) Error() string { return string(e) }

// shellFailed is err, or that the shell could not write a here-document, which counts before it.
func shellFailed(hereDocument string, err error) error {
	if hereDocument != "" {
		return hereDocumentError(hereDocument)
	}
	return err
}

// keepDeny is the failure of a run, with the deny of a guard that said no although its shell failed: a failure that
// blocks nothing must not open what the hook closed.
func (r *runner) keepDeny(j job, said, failed answer, cause error) answer {
	var lost hereDocumentError
	if !errors.As(cause, &lost) || said.decision != deny || stops(r.event.name) || failed.decision != "" {
		return failed
	}
	failed.decision, failed.reason = deny, neutral
	if j.hook.Open {
		failed.reason = said.reason
	}
	return failed
}

// noteRefused tells the person which hosts the sandbox refused. The hook chose their names, so a role that gets no
// text of the hook does not get them.
func noteRefused(j job, result *answer, hosts []string) {
	for _, host := range hosts {
		if !j.hook.Open {
			host = "a host"
		}
		result.person = append(result.person,
			fmt.Sprintf("Beech: the hook %s of %s: %s", j.hook.Name, j.hook.Package, launch.Refused(host)))
	}
}

// undecided takes out of the answer of a confined hook what it may not do. Deny, ask, context and block stay.
func undecided(result *answer) error {
	if result.input != nil || slices.ContainsFunc(changedResults, func(name string) bool {
		return result.specific[name] != nil
	}) || string(result.specific["action"]) == `"accept"` {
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
