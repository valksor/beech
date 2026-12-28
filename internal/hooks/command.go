package hooks

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
)

// expansion is the event of a command that a person typed.
const expansion = "UserPromptExpansion"

// The states of a command that a person typed.
const (
	CommandHandled = "handled"
	CommandPrompt  = "prompt"
	CommandFailed  = "failed"
)

// CommandRequest is one command or skill that a person typed.
type CommandRequest struct {
	Caller catalog.Caller
	Env    []string
	// Clean makes text that a hook printed safe for the terminal of a person.
	Clean func(string) string
	// Call is that of a Request.
	Call Caller
	// Name is as the person typed it, and Arguments all that followed.
	Name, Arguments string
}

// CommandAnswer says what became of a command.
type CommandAnswer struct {
	Status string `json:"status"`
	// Reply is the text of the hook that handled the command, as the hook gave it.
	Reply   *string `json:"reply,omitzero"`
	Text    string  `json:"text,omitzero"`
	Context string  `json:"context,omitzero"`
	Reason  string  `json:"reason,omitzero"`
	// Message is for the person.
	Message string `json:"message,omitzero"`
	// Ref is the reference of the item.
	Ref string `json:"-"`
}

// NoCommandError means that the name is no command or skill that the person can start here.
type NoCommandError struct{ error }

// Command runs the hooks of a command that a person typed, and gives the text for the agent when no hook handled it.
func Command(ctx context.Context, request CommandRequest) (_ CommandAnswer, err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("a fault of Beech stopped the command")
		}
	}()
	view := catalog.Resolve(request.Caller)
	item, err := view.ForPerson(request.Name)
	if err != nil {
		for _, problem := range view.Problems {
			err = errors.Join(err, errors.New(problem))
		}
		return CommandAnswer{}, &NoCommandError{err}
	}
	ctx, cancel := context.WithTimeout(ctx, Limits(ClaudeCode, expansion).Total)
	defer cancel()
	r := &runner{
		request: Request{Client: ClaudeCode, Env: request.Env, Caller: request.Caller, Clean: request.Clean, Call: request.Call},
		ending:  ctx, projectDir: view.Directory, home: value(request.Env, "HOME"),
		started: item.PackageName(),
	}
	name := item.Package + ":" + item.Info.Name
	input, err := encode(map[string]any{
		"hook_event_name": expansion, "cwd": view.Directory, "command_name": name, "command_args": request.Arguments,
		"expansion_type": "slash_command", "command_source": "plugin",
		"prompt": strings.TrimSpace("/" + name + " " + request.Arguments),
	})
	if err != nil {
		return CommandAnswer{}, err
	}
	if r.event, err = readEvent(ClaudeCode, input); err != nil {
		return CommandAnswer{}, err
	}
	r.find()
	if err := r.identify(); err != nil {
		return CommandAnswer{}, err
	}
	if err := r.event.split(ClaudeCode); err != nil {
		return CommandAnswer{}, err
	}
	verdict, err := r.decide()
	if err != nil {
		return CommandAnswer{}, err
	}
	// Hooks that were stopped did not say whether the command may go on.
	if errors.Is(ctx.Err(), context.Canceled) {
		return CommandAnswer{}, ctx.Err()
	}
	answer := CommandAnswer{Ref: item.PackageName() + "/" + item.Info.Kind + "/" + item.Info.Name}
	person := ""
	if len(verdict.person) > 0 {
		person = request.Clean(strings.Join(verdict.person, "\n"))
	}
	ownFailed := slices.ContainsFunc(verdict.ran, func(h Ran) bool {
		return h.Package == r.started && h.Result == failed
	})
	// A block of a hook itself, and not one of Beech for a failure.
	blocked := verdict.stop || slices.ContainsFunc(verdict.ran, func(h Ran) bool { return h.Result == deny })
	switch {
	case blocked:
		reply := joined(add(slices.Clone(verdict.reasons), verdict.stopReasons...))
		answer.Status, answer.Reply, answer.Message = CommandHandled, &reply, person
	case ownFailed || verdict.decision == deny:
		answer.Status, answer.Reason = CommandFailed, person
		if answer.Reason == "" {
			answer.Reason = joined(verdict.reasons)
		}
	default:
		answer.Status, answer.Context, answer.Message = CommandPrompt, joined(verdict.contexts), person
		view.ClientSession = r.event.session
		if answer.Text, err = view.Text(item, request.Arguments); err != nil {
			return CommandAnswer{}, err
		}
		if note := StartItem(view, r.event.session, item); note != "" {
			answer.Message = strings.TrimSpace(answer.Message + "\n" + note)
		}
	}
	return answer, nil
}
