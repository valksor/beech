package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/scope"
)

// installedView gives the installed packages and their hooks. Rules and roles do not change which there are.
func installedView() catalog.View {
	caller := catalog.Caller{Role: scope.DefaultRole}
	caller.Dir, caller.DirErr = os.Getwd()
	return catalog.Resolve(caller)
}

// requiredHooks makes "required" of a rule from the three flags, with the events that each hook has now.
func requiredHooks(view catalog.View, names, programs, explicit []string) ([]config.Required, error) {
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
		for _, hook := range view.Hooks() {
			if hook.Package != ref.PackageRef() || !hook.Fits(ref.Name) {
				continue
			}
			switch {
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

// requiredText says what a required hook guards and needs.
func requiredText(required config.Required) string {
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

// asyncNote says what an async hook cannot do.
const asyncNote = "async: Beech does not wait for it or use its answer, and asyncRewake wakes nobody"

// hookLines describe the hooks that a rule turns on.
func hookLines(view catalog.View, rule config.Rule) []string {
	var lines []string
	for _, hook := range view.RuleHooks(rule) {
		text := fmt.Sprintf("  hook %s %s", hook.Package, hook.Name)
		if hook.Matcher != "" {
			text += " on " + hook.Matcher
		}
		if command := unnamedCommand(hook); command != "" {
			text += " [" + command + "]"
		}
		switch {
		case hook.Unsupported != "":
			text += " (does not run: " + hook.Unsupported + ")"
		case hooks.Withheld(hook):
			text += " (runs only where a person can start the person-only commands of its package: the privacy rule)"
		case hook.Async:
			text += " (" + asyncNote + ")"
		}
		lines = append(lines, text)
	}
	return lines
}

// ruleNotes are what a person reads before they approve a rule with hooks.
func ruleNotes(view catalog.View, rule config.Rule) []string {
	notes := hookLines(view, rule)
	if len(notes) > 0 {
		notes = append([]string{"Hooks that this rule turns on. They run outside the sandbox of the client:"}, notes...)
	}
	for _, required := range rule.Required {
		notes = append(notes, "Required: "+requiredText(required))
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
		notes = append(notes, mirrorNote("the programs of "+key, rule.Home[key]))
	}
	return notes
}
