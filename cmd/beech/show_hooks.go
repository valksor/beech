package main

import (
	"io"
	"slices"
	"strings"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/hooks"
)

const (
	hookOn = "on"
	// blocksNote follows the state of a required hook that does not run.
	blocksNote = ", so Beech blocks what it guards"
	sendsData  = "Hooks and tools of this package can send data."
	// commandStart is how much of a command names a hook that no file names.
	commandStart = 60
)

type shownHook struct {
	Name     string `json:"name"`
	Package  string `json:"package"`
	Event    string `json:"event"`
	Matcher  string `json:"matcher,omitempty"`
	If       string `json:"if,omitempty"`
	Type     string `json:"type,omitempty"`
	Async    bool   `json:"async,omitzero"`
	Required bool   `json:"required,omitzero"`
	// Command is the start of the command, for a name that does not tell which it is.
	Command string `json:"command,omitempty"`
	// State is "on", or why the hook does not run.
	State string `json:"state"`
	// UnreadableMatcher means that the hook runs for each call of its event.
	UnreadableMatcher bool `json:"unreadable_matcher,omitzero"`
	// NotEnforced are the profiles in which the hook does not run as it should, and why.
	NotEnforced []shownGap `json:"not_enforced,omitempty"`
	// matched is what the text form shows.
	matched bool
}

type shownGap struct {
	Profile string `json:"profile"`
	Reason  string `json:"reason"`
}

// addHooks lists the hooks of each installed package, and the events of required ones that no hook has. It needs the
// profiles.
func addHooks(out *shown, view catalog.View) {
	requirements, installed := view.Requirements(), view.Hooks()
	for _, hook := range installed {
		entry := shownHook{
			Name: hook.Name, Package: hook.Package, Event: hook.Event, Matcher: hook.Matcher, If: hook.If,
			Type: hook.Type, Async: hook.Async, Command: unnamedCommand(hook),
			UnreadableMatcher: hooks.Unreadable(hook.Matcher, hook.Event), matched: hook.Matched,
		}
		entry.Required = slices.ContainsFunc(requirements, func(r catalog.Requirement) bool { return r.Fits(hook) })
		switch {
		case hook.Reason != "":
			entry.State = hook.Reason
		case hook.Unsupported != "":
			entry.State = "not supported: " + hook.Unsupported
		case hooks.Withheld(hook) && !entry.Required:
			entry.State = "off by the privacy rule, unless a person can start the person-only commands of its package"
		default:
			entry.State = hookOn
		}
		if entry.State == hookOn || entry.Required {
			entry.NotEnforced = gaps(out.Profiles, hook.Event)
		}
		if entry.State != hookOn && entry.Required {
			entry.State += blocksNote
		}
		out.Hooks = append(out.Hooks, entry)
	}
	for _, requirement := range requirements {
		for _, event := range requirement.Events {
			if slices.ContainsFunc(installed, func(h catalog.Hook) bool { return requirement.Fits(h) && h.Event == event.Event }) {
				continue
			}
			out.Hooks = append(out.Hooks, shownHook{
				Name: requirement.Name, Package: requirement.Package, Event: event.Event, Matcher: event.Matcher,
				Required: true, State: "missing" + blocksNote, NotEnforced: gaps(out.Profiles, event.Event), matched: true,
			})
		}
	}
	out.CanSendData = append(out.CanSendData, sending(view)...)
}

// unnamedCommand is the start of the command of a hook whose name does not come from a file.
func unnamedCommand(hook catalog.Hook) string {
	if !strings.HasPrefix(hook.File, "command-") {
		return ""
	}
	return catalog.Short(hook.Command, commandStart)
}

func gaps(profiles []connect.State, event string) []shownGap {
	var result []shownGap
	for _, profile := range profiles {
		reason := profile.NotEnforced(event)
		if !slices.Contains(hooks.Events(profile.Client), event) {
			reason = profile.Client + " has no " + event + " event"
		}
		if reason != "" {
			result = append(result, shownGap{profile.ID, reason})
		}
	}
	return result
}

// sending are the packages of a matching rule that keep items from agents, and can send data all the same.
func sending(view catalog.View) []string {
	private := map[string]bool{}
	for _, item := range view.Items {
		if item.Matched && item.Info.PersonOnly {
			private[item.PackageName()] = true
		}
	}
	var result []string
	for _, hook := range view.Hooks() {
		if private[hook.Package] {
			result = append(result, hook.Package)
		}
	}
	for _, server := range view.Servers {
		if !server.Own() && private[server.PackageName()] {
			result = append(result, server.PackageName())
		}
	}
	slices.Sort(result)
	return slices.Compact(result)
}

func printShownHooks(out io.Writer, view shown) {
	heading := false
	for _, hook := range view.Hooks {
		if !hook.matched {
			continue
		}
		if !heading {
			line(out, "hooks:")
			heading = true
		}
		line(out, "  %s", hookText(hook))
	}
	for _, pkg := range view.CanSendData {
		line(out, "note: %s: %s", pkg, sendsData)
	}
}

func hookText(hook shownHook) string {
	text := hook.Name + " (" + hook.Package + ")"
	if !strings.Contains(hook.Name, ":") {
		text += " of " + hook.Event
	}
	if hook.Matcher != "" {
		text += " on " + hook.Matcher
	}
	if hook.If != "" {
		text += " if " + hook.If
	}
	if hook.Command != "" {
		text += " [" + hook.Command + "]"
	}
	if hook.Type != "" && hook.Type != "command" {
		text += ", type " + hook.Type
	}
	if hook.Required {
		text += ", required"
	}
	if hook.Async {
		text += ", " + asyncNote
	}
	if hook.UnreadableMatcher {
		text += ", Beech cannot read its matcher, so it runs for each call"
	}
	text += ": " + hook.State
	for _, gap := range hook.NotEnforced {
		text += "; not enforced in " + gap.Profile + ": " + gap.Reason
	}
	return text
}

func printHookProfile(out io.Writer, profile connect.State) {
	status := profile.HookStatus
	if profile.HookDetail != "" {
		status += ": " + profile.HookDetail
	}
	line(out, "    hooks: %s", status)
	line(out, "    hook file: %s", profile.HookFile)
	if wrapper := profile.WrapperStatus; wrapper != "" {
		if profile.WrapperDetail != "" {
			wrapper += ": " + profile.WrapperDetail
		}
		line(out, "    shell wrapper: %s", wrapper)
	}
	run := profile.LastHook
	if run == nil {
		line(out, "    last hook run: never seen")
		return
	}
	line(out, "    last hook run: %s, %s", run.Time.Format(time.RFC3339), run.Event)
	if failed := run.Failure; failed != nil {
		line(out, "    last hook failure: %s, %s: %s of %s: %s", failed.Time.Format(time.RFC3339), failed.Event,
			failed.Hook, failed.Package, failed.Reason)
	}
}
