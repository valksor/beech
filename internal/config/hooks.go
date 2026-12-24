package config

import (
	"fmt"
	"strings"

	"github.com/valksor/beech/internal/pkgformat"
)

// AnswerExplicit is the "answer" of a required hook that must give a decision.
const AnswerExplicit = "explicit"

// Required is one hook that a rule requires: what it stops is blocked when it cannot run.
type Required struct {
	// Hook is "<package>@<marketplace>/hook/<Event>:<file>" or ".../hook/<file>".
	Hook string `json:"hook"`
	// Programs are those that the hook needs on its PATH.
	Programs []string `json:"programs,omitzero"`
	Answer   string   `json:"answer,omitzero"`
	// Events are those of the hook when the rule was made, so that Beech knows what to block without the hook.
	Events []HookEvent `json:"events,omitzero"`
}

// HookEvent is an event and a matcher of a required hook.
type HookEvent struct {
	Event   string `json:"event"`
	Matcher string `json:"matcher,omitzero"`
}

// RequiredHooks are the references of the required hooks of a rule.
func (r Rule) RequiredHooks() []string {
	var result []string
	for _, required := range r.Required {
		result = append(result, required.Hook)
	}
	return result
}

// Takes reports whether a reference, such as one of "off", takes in the hook: its package, or a hook of the same name.
func (r Ref) Takes(hook Ref) bool {
	if r.PackageRef() != hook.PackageRef() || (r.Kind != "" && r.Kind != KindHook) {
		return false
	}
	if r.Kind == "" {
		return true
	}
	event, file := cutHook(r.Name)
	otherEvent, otherFile := cutHook(hook.Name)
	return file == otherFile && (event == "" || otherEvent == "" || event == otherEvent)
}

// validHookName accepts "<Event>:<file>" and "<file>".
func validHookName(name string) bool {
	event, file := cutHook(name)
	return pkgformat.ValidName(file) && (file == name || pkgformat.ValidName(event))
}

// cutHook splits "<Event>:<file>". The event is empty for a name of all events.
func cutHook(name string) (event, file string) {
	event, file, found := strings.Cut(name, ":")
	if !found {
		return "", event
	}
	return event, file
}

func checkRequired(key string, rule Rule) error {
	for i, required := range rule.Required {
		key := fmt.Sprintf("%s.required[%d]", key, i)
		ref, err := ParseRef(required.Hook)
		switch {
		case err != nil:
			return fmt.Errorf("%q: %w", key+".hook", err)
		case ref.Kind != KindHook:
			return fmt.Errorf("%q: %q is not a hook", key+".hook", required.Hook)
		case required.Answer != "" && required.Answer != AnswerExplicit:
			return fmt.Errorf("%q: %q is not %q", key+".answer", required.Answer, AnswerExplicit)
		case len(required.Events) == 0:
			return fmt.Errorf("%q has no event, so nothing would be blocked without the hook", key+".events")
		}
		for _, event := range required.Events {
			if !pkgformat.CanStop(event.Event) {
				return fmt.Errorf("%q: a hook of %q cannot stop anything", key+".events", event.Event)
			}
		}
		for _, program := range required.Programs {
			if program == "" || strings.Contains(program, "/") {
				return fmt.Errorf("%q: %q is not the name of a program", key+".programs", program)
			}
		}
		for _, text := range rule.Off {
			if off, err := ParseRef(text); err == nil && off.Takes(ref) {
				return fmt.Errorf("%q: %q is required, and %q turns it off in the same rule", key+".hook", required.Hook, text)
			}
		}
	}
	return nil
}
