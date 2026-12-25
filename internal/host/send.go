package host

import (
	"fmt"
	"slices"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/store"
)

// covered is what a session with these values gets, and what its host must send.
type covered struct {
	view     catalog.View
	send     hooks.Send
	problems []string
}

// viewOf resolves what a session with these values gets, with the items of off turned off.
func viewOf(content session.Session, off []string) catalog.View {
	draft := catalog.Session{
		Given: true, ID: content.ID, Role: content.Role, Off: off, Helper: content.Helper,
		Agents: content.Agents, ReadOnly: content.ReadOnly, Maximum: content.Maximum(),
	}
	return catalog.Resolve(catalog.Caller{
		Dir: content.Directory, Role: scope.DefaultRole, Session: func() catalog.Session { return draft },
	})
}

// check refuses values with which a required hook would not run, and says what the host must send.
func check(home store.Store, content session.Session) (covered, error) {
	view := viewOf(content, content.Off)
	result := covered{view: view, problems: append([]string{}, view.Problems...)}
	if err := requiredOff(view, content); err != nil {
		return covered{}, err
	}
	for _, text := range content.Off {
		// reason: each reference was read when it was given
		if ref, _, err := reference(text); err == nil && !view.InstalledRef(ref) {
			result.problems = append(result.problems, fmt.Sprintf("%q in \"off\" names nothing that is installed", text))
		}
	}
	result.problems = append(result.problems, aboveProblems(view, content.Client)...)
	send, gaps, problem := reach(home, content, view)
	if problem != "" {
		result.problems = append(result.problems, problem)
	}
	if len(gaps) > 0 {
		failed := refused(codeNotCovered, "a required hook would not run: neither your events and tools nor the entry "+
			"of the client cover it")
		failed.Data = map[string][]hooks.Gap{"missing": gaps}
		return covered{}, failed
	}
	result.send = send
	return result, nil
}

// reach says what the host of the session must send, what no side covers, and what is wrong with the entry.
func reach(home store.Store, content session.Session, view catalog.View) (hooks.Send, []hooks.Gap, string) {
	entry, problem := clientEntry(home, content)
	send, gaps := hooks.Cover(view, hooks.Reach{
		Client: content.Client, Events: content.Events, Tools: content.Tools, Entry: entry,
	})
	return send, gaps, problem
}

// requiredOff refuses an "off" that takes in a required hook, or something that one needs.
func requiredOff(view catalog.View, content session.Session) error {
	if len(content.Off) == 0 {
		return nil
	}
	without := viewOf(content, nil)
	requirements := without.Requirements()
	failed := func(hook string) error {
		return refused(codeRequiredHook, "a rule requires %s, so \"off\" cannot turn it off", hook)
	}
	for _, requirement := range requirements {
		hook, err := config.ParseRef(requirement.Hook)
		if err != nil {
			continue // reason: the configuration was validated
		}
		for _, text := range content.Off {
			if ref, tool, err := reference(text); err == nil && tool == "" && ref.Takes(hook) {
				return failed(requirement.Hook)
			}
		}
	}
	// A package that the one of the hook needs can be off too.
	left := view.Hooks()
	for _, hook := range without.Hooks() {
		i := slices.IndexFunc(requirements, func(r catalog.Requirement) bool { return r.Fits(hook) })
		runs := func(other catalog.Hook) bool {
			return other.Package == hook.Package && other.Place == hook.Place && other.Reason == ""
		}
		if i >= 0 && hook.Reason == "" && !slices.ContainsFunc(left, runs) {
			return failed(requirements[i].Hook)
		}
	}
	return nil
}

// clientEntry says which events the entry of the client runs, as far as the files of its profile say. The problem is
// for a person.
func clientEntry(home store.Store, content session.Session) (runs func(event string) bool, problem string) {
	none := func(string) bool { return false }
	if !content.ClientHooks {
		return none, ""
	}
	const without = `, so Beech does not count on the hook entry of the client`
	// reason: a broken file leaves the last valid copy, which the view reports
	settings, _ := config.Load(home.Dir())
	i := slices.IndexFunc(settings.Profiles, func(p config.Profile) bool {
		return p.Client == content.Client && content.Profile != "" &&
			(p.ID() == content.Profile || p.Directory == content.Profile || scope.SameDir(p.Directory, content.Profile))
	})
	if i < 0 {
		return none, `"client" and "profile" name no profile of "beech connect"` + without
	}
	state, err := connect.Inspect(home.Dir(), settings.Profiles[i])
	if err != nil || state.HookStatus != connect.Present && state.HookStatus != connect.Different {
		return none, "the profile has no hook entry that Beech can read" + without
	}
	if state.HookStatus == connect.Different {
		problem = `the hook entry of the client is not as "beech connect" prints it: ` + state.HookDetail
	}
	events := hooks.Events(content.Client)
	return func(event string) bool {
		return slices.Contains(events, event) && state.NotEnforced(event) == ""
	}, problem
}
