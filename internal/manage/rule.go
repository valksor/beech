package manage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/scope"
)

// CommandStart is how much of a command names a hook that no file names.
const CommandStart = 60

// RequiredHooks makes "required" of a rule from the three flags, with the events that each hook has now.
func RequiredHooks(view catalog.View, names, programs, explicit []string) ([]config.Required, error) {
	var result []config.Required
	for _, text := range names {
		if slices.ContainsFunc(result, func(r config.Required) bool { return r.Hook == text }) {
			continue
		}
		ref, err := config.ParseRef(text)
		if err != nil {
			return nil, fmt.Errorf("--required: %w", err)
		}
		if ref.Kind != config.KindHook {
			return nil, fmt.Errorf("--required: %q is not a hook", text)
		}
		required := config.Required{Hook: text}
		var item string
		for _, hook := range view.Hooks() {
			if hook.Package != ref.PackageRef() || !hook.Fits(ref.Name) {
				continue
			}
			switch {
			case hook.Item != "":
				item = hook.Item
				continue
			case hook.Unsupported != "":
				return nil, fmt.Errorf("%q cannot be required: %s", text, hook.Unsupported)
			case hook.Async:
				return nil, fmt.Errorf("%q cannot be required: it runs after the answer, so it cannot stop anything", text)
			case !pkgformat.CanStop(hook.Event):
				return nil, fmt.Errorf("%q cannot be required: a hook of %s cannot stop anything", text, hook.Event)
			}
			event := config.HookEvent{Event: hook.Event, Matcher: hook.Matcher}
			if !slices.Contains(required.Events, event) {
				required.Events = append(required.Events, event)
			}
		}
		if len(required.Events) == 0 && item != "" {
			return nil, fmt.Errorf("%q cannot be required: it runs only after its %s was loaded", text,
				strings.Replace(item, "/", " ", 1))
		}
		if len(required.Events) == 0 {
			return nil, fmt.Errorf("--required: no installed package has the hook %q: \"beech source show\" lists them", text)
		}
		result = append(result, required)
	}
	entry := func(flag, hook string) (*config.Required, error) {
		i := slices.IndexFunc(result, func(r config.Required) bool { return r.Hook == hook })
		if i < 0 {
			return nil, fmt.Errorf("%s: %q is not given with --required", flag, hook)
		}
		return &result[i], nil
	}
	for _, text := range programs {
		at := strings.LastIndex(text, "=")
		if at < 0 || at == len(text)-1 {
			return nil, errors.New("--required-program takes <hook>=<program>")
		}
		required, err := entry("--required-program", text[:at])
		if err != nil {
			return nil, err
		}
		required.Programs = append(required.Programs, text[at+1:])
	}
	for _, text := range explicit {
		required, err := entry("--required-explicit", text)
		if err != nil {
			return nil, err
		}
		required.Answer = config.AnswerExplicit
	}
	return result, nil
}

// RequiredText says what a required hook guards and needs.
func RequiredText(required config.Required) string {
	var events []string
	for _, event := range required.Events {
		events = append(events, strings.TrimSpace(event.Event+" "+event.Matcher))
	}
	text := required.Hook + " (" + strings.Join(events, ", ")
	if len(required.Programs) > 0 {
		text += "; programs " + strings.Join(required.Programs, " ")
	}
	if required.Answer != "" {
		text += "; answer " + required.Answer
	}
	return text + ")"
}

// HookLines describe the hooks that a rule turns on.
func HookLines(view catalog.View, rule config.Rule) []string {
	var lines []string
	for _, hook := range view.RuleHooks(rule) {
		text := fmt.Sprintf("  hook %s %s", hook.Package, hook.Name)
		if hook.Matcher != "" {
			text += " on " + hook.Matcher
		}
		if command := UnnamedCommand(hook); command != "" {
			text += " [" + command + "]"
		}
		switch {
		case hook.Unsupported != "":
			text += " (does not run: " + hook.Unsupported + ")"
		case hooks.Withheld(hook):
			text += " (runs only where a person can start the person-only commands of its package: the privacy rule)"
		case hook.Async:
			text += " (" + AsyncNote + ")"
		}
		lines = append(lines, text)
	}
	return lines
}

// RuleNotes are what a person reads before they approve a rule with hooks.
func RuleNotes(view catalog.View, rule config.Rule) []string {
	notes := HookLines(view, rule)
	if len(notes) > 0 {
		notes = append([]string{"Hooks that this rule turns on. They run outside the sandbox of the client:"}, notes...)
	}
	for _, required := range rule.Required {
		notes = append(notes, "Required: "+RequiredText(required))
	}
	if len(rule.Required) > 0 {
		notes = append(notes, "When a required hook cannot run or fails (not installed, turned off, a program that is "+
			"missing, a time limit), Beech blocks what it guards. An \"off\" of another rule does not turn it off.")
	}
	if len(rule.Sandbox) > 0 {
		notes = append(notes, "Sandbox: the programs of "+strings.Join(rule.Sandbox, ", ")+" run in the sandbox of "+
			"Beech, also their hooks. \"*\" is each package that this rule turns on. They get more only with "+
			"\"beech grant set\".")
	}
	for _, key := range slices.Sorted(maps.Keys(rule.Home)) {
		notes = append(notes, MirrorNote("the programs of "+key, rule.Home[key]))
	}
	return notes
}

// UnnamedCommand is the start of the command of a hook whose name does not come from a file.
func UnnamedCommand(hook catalog.Hook) string {
	if !strings.HasPrefix(hook.File, "command-") {
		return ""
	}
	return catalog.Short(hook.Command, CommandStart)
}

// Requirement is what a rule requires, as the three flags of "beech rule set" say it.
type Requirement struct {
	Hooks, Programs, Explicit []string
}

// SetRule makes or replaces the rule of this name. It takes what is required from the hooks that are installed now.
func (m Manager) SetRule(ctx context.Context, rule config.Rule, required Requirement) (*Change, error) {
	return m.Config(ctx, func(settings *config.Config) (Edit, error) {
		rule := rule
		view := m.installed()
		var err error
		if rule.Required, err = RequiredHooks(view, required.Hooks, required.Programs, required.Explicit); err != nil {
			return Edit{}, err
		}
		result := Edit{Title: "rule " + rule.Name, New: rule, Notes: RuleNotes(view, rule)}
		before := slices.Clone(settings.Rules)
		if i := ruleIndex(settings, rule.Name); i >= 0 {
			result.Old, settings.Rules[i] = settings.Rules[i], rule
		} else {
			settings.Rules = append(settings.Rules, rule)
		}
		result.Notes = append(result.Notes, RuleLosses(view, before, settings.Rules, rule.Name)...)
		return result, nil
	})
}

// RemoveRule removes the rule of this name.
func (m Manager) RemoveRule(ctx context.Context, name string) (*Change, error) {
	return m.Config(ctx, func(settings *config.Config) (Edit, error) {
		i := ruleIndex(settings, name)
		if i < 0 {
			return Edit{}, fmt.Errorf("no rule has the name %q: \"beech rule list\" shows the names", name)
		}
		result := Edit{Title: "rule " + name, Old: settings.Rules[i]}
		before := slices.Clone(settings.Rules)
		settings.Rules = slices.Delete(settings.Rules, i, i+1)
		result.Notes = RuleLosses(m.installed(), before, settings.Rules, name)
		return result, nil
	})
}

// installed is the view for what is installed. Rules and roles do not change which packages and hooks are.
func (m Manager) installed() catalog.View {
	return catalog.Resolve(catalog.Caller{Role: scope.DefaultRole, Dir: m.Caller.Dir, DirErr: m.Caller.DirErr})
}

func ruleIndex(settings *config.Config, name string) int {
	return slices.IndexFunc(settings.Rules, func(r config.Rule) bool { return r.Name == name })
}
