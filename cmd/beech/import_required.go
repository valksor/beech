package main

import (
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/transfer"
)

// requiredChanges say what a rule of the file changes for the hooks that the rule here requires and keeps.
func requiredChanges(old, next config.Rule) []string {
	var kept bool
	var notes []string
	for _, before := range old.Required {
		i := slices.IndexFunc(next.Required, func(r config.Required) bool { return r.Hook == before.Hook })
		if i < 0 {
			continue
		}
		kept = true
		after := next.Required[i]
		differ := func(what string, from, to []string) {
			slices.Sort(from)
			slices.Sort(to)
			if !slices.Equal(from, to) {
				notes = append(notes, "The required hook "+before.Hook+" now has "+what+" "+named(to)+", and not "+
					named(from)+".")
			}
		}
		differ("the events", eventNames(before.Events), eventNames(after.Events))
		differ("the needed programs", slices.Clone(before.Programs), slices.Clone(after.Programs))
		differ("the answer", strings.Fields(before.Answer), strings.Fields(after.Answer))
	}
	if kept && (old.Global != next.Global || old.Directory != next.Directory && !scope.SameDir(old.Directory, next.Directory)) {
		notes = append([]string{"The required hooks of this rule now guard " + where(next) + ", and not " + where(old) + "."},
			notes...)
	}
	return notes
}

func eventNames(events []config.HookEvent) []string {
	var names []string
	for _, event := range events {
		names = append(names, strings.TrimSpace(event.Event+" "+event.Matcher))
	}
	return names
}

func where(rule config.Rule) string {
	if rule.Global {
		return "each directory"
	}
	return transfer.Portable(rule.Directory)
}
