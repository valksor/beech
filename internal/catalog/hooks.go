package catalog

import (
	"fmt"
	"maps"
	"slices"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
)

// Hook is one handler of an installed package, for one caller.
type Hook struct {
	pkgformat.Handler
	// Package is "<package>@<marketplace>", and Place the number of the handler among those of the package.
	Package string
	Place   int
	// Reason says why it does not run. It is empty when the rules turn it on.
	Reason string
	// Named means that a matching rule names the hook, in "items" or in "required".
	Named bool
	// Matched means that a matching rule names the package, or one that depends on it.
	Matched bool
	// Open means that the role gives something of the package.
	Open bool
	// Private means that the package has an item that only a person may run.
	Private bool
}

// Requirement is one entry of "required" of a matching rule.
type Requirement struct {
	config.Required
	Rule string
	// Package is "<package>@<marketplace>", and Name the last part of the reference.
	Package, Name string
	// Open is as that of a hook.
	Open bool
}

// Fits reports whether the requirement is for the hook.
func (r Requirement) Fits(h Hook) bool { return r.Package == h.Package && h.Fits(r.Name) }

// Hooks lists the hooks of each available package, by package and declaration. Roles do not filter them.
func (v View) Hooks() []Hook {
	var result []Hook
	for _, key := range slices.Sorted(maps.Keys(v.packages)) {
		entry := v.packages[key]
		if entry.pkg.Unavailable != "" {
			continue
		}
		private := slices.ContainsFunc(entry.pkg.Items, func(i pkgformat.Item) bool { return i.PersonOnly })
		open := v.gives(key)
		for place, handler := range pkgformat.Handlers(entry.pkg) {
			found := Hook{Handler: handler, Package: key, Place: place, Open: open, Private: private, Matched: v.resolved.named[key]}
			found.Named, found.Reason = v.resolved.hook(key, handler)
			// Only a command without a shell has its options filled in.
			if found.Reason == "" && found.Unsupported == "" && handler.Args != nil && !handler.Portable {
				words := append([]string{handler.Command}, handler.Args...)
				found.Reason = entry.unfilled(key, pkgformat.OptionReferences(words...))
			}
			result = append(result, found)
		}
	}
	return result
}

// RuleHooks are the hooks that one rule alone turns on.
func (v View) RuleHooks(rule config.Rule) []Hook {
	alone := newResolution(v.packages)
	alone.apply([]config.Rule{rule})
	v.resolved = &alone
	return slices.DeleteFunc(v.Hooks(), func(h Hook) bool { return h.Reason != "" })
}

// hook says whether a rule names the hook, and why the rules do not turn it on.
func (r *resolution) hook(key string, handler pkgformat.Handler) (named bool, reason string) {
	refs := []string{key + "/" + config.KindHook + "/" + handler.Name, key + "/" + config.KindHook + "/" + handler.File}
	required := slices.ContainsFunc(refs, func(ref string) bool { return r.required[ref] != "" })
	named = required || slices.ContainsFunc(refs, func(ref string) bool { return r.items[ref] })
	if broken := r.broken(key); broken != "" {
		return named, "the package is off: " + broken
	}
	if required {
		return named, ""
	}
	for _, ref := range append([]string{key}, refs...) {
		if rule := r.off[ref]; rule != "" {
			return named, fmt.Sprintf("the rule %q turns it off", rule)
		}
	}
	if !r.on[key] && !named {
		return named, "no matching rule turns it on"
	}
	return named, ""
}

// Requirements are the required hooks of the matching rules, also of packages that are not installed.
func (v View) Requirements() []Requirement {
	var result []Requirement
	for _, rule := range v.rules {
		for _, required := range rule.Required {
			ref, err := config.ParseRef(required.Hook)
			if err != nil {
				continue // reason: the configuration was validated
			}
			result = append(result, Requirement{
				Required: required, Rule: rule.Name, Package: ref.PackageRef(), Name: ref.Name, Open: v.gives(ref.PackageRef()),
			})
		}
	}
	return result
}

// gives reports whether the role gives something of the package: itself, or an item, server or program of it.
func (v View) gives(key string) bool {
	if v.role == nil {
		return false
	}
	if v.role.All || slices.Contains(v.role.Packages, key) {
		return true
	}
	return slices.ContainsFunc(v.role.Items, func(text string) bool {
		ref, err := config.ParseRef(text)
		return err == nil && ref.PackageRef() == key && v.resolved.has(ref)
	})
}

// requiredNotes tells a person that an "off" of another rule does not turn a required hook off.
func (r *resolution) requiredNotes(rule config.Rule) []string {
	var notes []string
	for _, text := range rule.RequiredHooks() {
		hook, err := config.ParseRef(text)
		if err != nil {
			continue // reason: the configuration was validated
		}
		for _, off := range slices.Sorted(maps.Keys(r.off)) {
			if ref, err := config.ParseRef(off); err == nil && ref.Takes(hook) {
				notes = append(notes, fmt.Sprintf("the rule %q requires %s, so it runs although the rule %q turns %s off",
					rule.Name, text, r.off[off], off))
			}
		}
	}
	return notes
}

// Prompts are the items that a person can start by name.
func (v View) Prompts() []Item {
	return slices.DeleteFunc(slices.Clone(v.Items), func(item Item) bool {
		return !item.Offered() || !item.Info.UserInvocable || item.Info.Kind == "agent"
	})
}
