package manage

import (
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/transfer"
)

// Wider says what the role gives that the old one did not.
func Wider(old, next config.Role) []string {
	var result []string
	if next.Write && !old.Write {
		result = append(result, "it may write")
	}
	if old.All {
		return result
	}
	if next.All {
		return append(result, "it gets all that the rules allow")
	}
	for _, list := range []struct{ old, next []string }{{old.Packages, next.Packages}, {old.Items, next.Items}} {
		for _, ref := range list.next {
			if !slices.Contains(list.old, ref) {
				result = append(result, "it gets "+ref)
			}
		}
	}
	return result
}

// RuleLosses say what the rules protect less after a change of the rule of this name. old and next are all rules.
// What another rule still does for the same folders is not lost.
func RuleLosses(view catalog.View, old, next []config.Rule, name string) []string {
	before, after := ruleNamed(old, name), ruleNamed(next, name)
	covering := slices.DeleteFunc(slices.Clone(next), func(r config.Rule) bool { return !covers(r, before) })
	covered := func(does func(config.Rule) bool) bool { return slices.ContainsFunc(covering, does) }

	offGone, offMoved := offLosses(before, after, covered)
	boxGone, boxMoved := sandboxLosses(view, before, after, covered)
	var requiredGone []string
	for _, required := range before.Required {
		same := func(r config.Required) bool { return r.Hook == required.Hook }
		if !slices.ContainsFunc(after.Required, same) &&
			!covered(func(r config.Rule) bool { return requires(r, required) }) {
			requiredGone = append(requiredGone, required.Hook)
		}
	}

	var notes []string
	add := func(label string, texts []string) {
		if len(texts) > 0 {
			notes = append(notes, label+": "+strings.Join(texts, ", "))
		}
	}
	add("No longer turned off", offGone)
	add("Removes the required hook", requiredGone)
	add("No longer in the sandbox", boxGone)
	notes = append(notes, requiredChanges(before, after)...)
	if len(offMoved) > 0 {
		notes = append(notes, "This rule now turns off "+strings.Join(offMoved, ", ")+" in "+where(after)+
			", and not in "+where(before)+".")
	}
	if len(boxMoved) > 0 {
		notes = append(notes, "This rule now puts "+strings.Join(boxMoved, ", ")+" in the sandbox in "+where(after)+
			", and not in "+where(before)+".")
	}
	return notes
}

// covered reports whether a rule that applies in each folder of the old rule does it.
type covered func(does func(config.Rule) bool) bool

// offLosses are the "off" entries that no rule keeps: those that the rule dropped, and those that moved with it.
func offLosses(before, after config.Rule, elsewhere covered) (gone, moved []string) {
	for _, text := range before.Off {
		switch off := func(r config.Rule) bool { return turnsOff(r, text) }; {
		case elsewhere(off):
		case off(after):
			moved = append(moved, text)
		default:
			gone = append(gone, text)
		}
	}
	return gone, moved
}

// sandboxLosses are offLosses for the sandbox.
func sandboxLosses(view catalog.View, before, after config.Rule, elsewhere covered) (gone, moved []string) {
	for _, entry := range before.Sandbox {
		keys, kept := []string{entry}, slices.Contains(after.Sandbox, entry)
		if entry == config.EachPackage {
			keys = view.Sandboxed(before)
		} else {
			kept = view.Sandboxes(after, entry)
		}
		held := len(keys) > 0 && !slices.ContainsFunc(keys, func(key string) bool {
			return !elsewhere(func(r config.Rule) bool { return view.Sandboxes(r, key) })
		})
		switch {
		case held || kept && covers(after, before):
		case kept && entry == config.EachPackage:
			moved = append(moved, "all that it turns on")
		case kept:
			moved = append(moved, entry)
		default:
			gone = append(gone, entry)
		}
	}
	return gone, moved
}

// ruleNamed is empty without a rule of the name, as a removal leaves it.
func ruleNamed(rules []config.Rule, name string) config.Rule {
	i := slices.IndexFunc(rules, func(r config.Rule) bool { return r.Name == name })
	if i < 0 {
		return config.Rule{}
	}
	return rules[i]
}

// covers reports whether outer applies in each folder that inner applies in.
func covers(outer, inner config.Rule) bool {
	return outer.Global || !inner.Global && outer.Directory != "" &&
		(outer.Directory == inner.Directory || catalog.Contains(outer.Directory, inner.Directory))
}

// turnsOff also counts an "off" of the whole package.
func turnsOff(rule config.Rule, text string) bool {
	if slices.Contains(rule.Off, text) {
		return true
	}
	ref, err := config.ParseRef(text)
	return err == nil && !ref.Own() && slices.Contains(rule.Off, ref.PackageRef())
}

// requires reports whether the rule requires the hook with at least what required asks for.
func requires(rule config.Rule, required config.Required) bool {
	return slices.ContainsFunc(rule.Required, func(r config.Required) bool {
		events := eventNames(r.Events)
		return r.Hook == required.Hook && (required.Answer == "" || r.Answer == required.Answer) &&
			!slices.ContainsFunc(eventNames(required.Events), func(e string) bool { return !slices.Contains(events, e) }) &&
			!slices.ContainsFunc(required.Programs, func(p string) bool { return !slices.Contains(r.Programs, p) })
	})
}

// requiredChanges say what changes for the hooks that the rule required before and requires still.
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
				notes = append(notes, "The required hook "+before.Hook+" now has "+what+" "+Named(to)+", and not "+
					Named(from)+".")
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
