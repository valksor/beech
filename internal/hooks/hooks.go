// Package hooks runs the hooks of packages for one event of a client, and makes one answer of theirs.
package hooks

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
)

// Request is one run of "beech hook".
type Request struct {
	Client string
	// Ask passes an "ask" of a hook on to the client. It is a deny without it.
	Ask bool
	// Caller has the working directory and the role of "beech hook".
	Caller catalog.Caller
	Env    []string
	Input  []byte
	// Clean makes text that a hook printed safe for the terminal of a person.
	Clean func(string) string
	// Ran, when set, gets the event and the last of the hooks that failed for it, or nil.
	Ran func(event string, failed *Failure)
	// Call calls a tool for a hook. Without it, such a hook fails.
	Call Caller
	// Prompts, when set, reports whether a person can start the person-only commands in this client.
	Prompts func() bool
}

// Failure is one hook that failed. It has no text that the hook printed.
type Failure struct{ Package, Hook, Reason string }

// found is one hook as both directories of the event give it.
type found struct {
	catalog.Hook
	// view is that of a directory that turns the hook on, and gives the values of its package.
	view  catalog.View
	needs []catalog.Requirement
	// project is a hook of the project itself, which is in no package.
	project bool
}

type runner struct {
	request Request
	event   event
	// project is the view of the project directory, and views has it and that of the directory of the event.
	project catalog.View
	views   []catalog.View
	// projectDir is the project directory, as the client names it.
	projectDir   string
	hooks        []*found
	requirements []catalog.Requirement
	// directory is where a hook starts, and home is that of the client.
	directory, home string
	// ending ends with a signal to "beech hook" and at the total time limit.
	ending context.Context
	// lastFailure is that of the last run that failed, in the order of the hooks.
	lastFailure *Failure
	// started is the package of a command that a person runs now, and canStart keeps the answer of the privacy check.
	started  string
	canStart *bool
	// fixed, own and ownInput are those of a ToolEvent.
	fixed    bool
	own      string
	ownInput jsontext.Value
	// ownProjectHooks means that the client runs the hooks of the project itself.
	ownProjectHooks bool
}

// Run returns what "beech hook" prints for the event. It is nothing when there is nothing to say.
func Run(ctx context.Context, request Request) ([]byte, error) {
	switch {
	case request.Client != ClaudeCode && request.Client != Codex:
		return nil, fmt.Errorf("the client %q is not known: give %q or %q", request.Client, ClaudeCode, Codex)
	case request.Client == Codex && request.Ask:
		return nil, errors.New(`--ask cannot be used here: Codex continues with the call after an "ask"`)
	}
	event, err := readEvent(request.Client, request.Input)
	if err != nil {
		return nil, err
	}
	var failed *Failure
	if request.Ran != nil {
		defer func() { request.Ran(event.name, failed) }()
	}
	if event.ofBeech() {
		event.keepCall()
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, Limits(request.Client, event.name).Total)
	defer cancel()
	r := &runner{
		request: request, event: event, ending: ctx, home: value(request.Env, "HOME"),
		ownProjectHooks: request.Client == ClaudeCode,
	}
	if err := r.load(); err != nil {
		return nil, err
	}
	verdict, err := r.forClient()
	failed = r.lastFailure
	if err != nil {
		return nil, err
	}
	r.follow(verdict)
	return r.reply(verdict)
}

// load finds the hooks of the event and makes its calls.
func (r *runner) load() error {
	r.projectDir = ProjectDirectory(r.request.Client, r.request.Env, r.request.Caller.Dir)
	if !filepath.IsAbs(r.event.directory) {
		r.event.directory = r.projectDir
	}
	r.find()
	if err := r.identify(); err != nil {
		return err
	}
	if err := r.event.translate(r.project); err != nil {
		return err
	}
	return r.event.split(r.request.Client)
}

// identify gives the event the session ID that counts: that of a host, and none with a handle that does not work.
func (r *runner) identify() (err error) {
	id := r.project.Session.ClientID(r.event.session)
	if id == r.event.session {
		return nil
	}
	if r.event.session = id; id != "" {
		r.event.fields, err = r.event.fields.with("session_id", id)
		return err
	}
	r.event.fields = maps.Clone(r.event.fields)
	delete(r.event.fields, "session_id")
	return nil
}

// ProjectDirectory is that of "beech hook": the one that Claude Code names, and else its own working directory.
func ProjectDirectory(client string, env []string, dir string) string {
	if set := value(env, "CLAUDE_PROJECT_DIR"); client == ClaudeCode && set != "" {
		return set
	}
	return dir
}

// find resolves the project directory and that of the event, because the rules of both count.
func (r *runner) find() {
	r.directory = r.event.directory
	if nearest := existing(r.directory); nearest != r.directory {
		r.directory = existing(r.projectDir)
	}
	views := []catalog.View{r.resolve(existing(r.projectDir))}
	if other := existing(r.event.directory); !scope.SameDir(other, existing(r.projectDir)) {
		views = append(views, r.resolve(other))
	}
	r.project, r.views = views[0], views
	r.merge(views)
}

func (r *runner) resolve(directory string) catalog.View {
	caller := r.request.Caller
	if directory != "" {
		caller.Dir, caller.DirErr = directory, nil
	}
	return catalog.Resolve(caller)
}

// merge takes each handler once, on when one of the directories turns it on.
func (r *runner) merge(views []catalog.View) {
	known, required := map[string]*found{}, map[string]bool{}
	for _, view := range views {
		for _, hook := range view.Hooks() {
			key := hook.Package + " " + strconv.Itoa(hook.Place)
			kept, ok := known[key]
			if !ok {
				kept = &found{Hook: hook, view: view}
				known[key] = kept
				r.hooks = append(r.hooks, kept)
				continue
			}
			if kept.Reason != "" && hook.Reason == "" {
				kept.Reason, kept.view = "", view
			}
			kept.Named, kept.Open = kept.Named || hook.Named, kept.Open || hook.Open
		}
		for _, requirement := range view.Requirements() {
			if key := requirement.Rule + " " + requirement.Hook; !required[key] {
				required[key] = true
				r.requirements = append(r.requirements, requirement)
			}
		}
	}
	if !r.ownProjectHooks {
		for _, hook := range projectHooks(r.project) {
			r.hooks = append(r.hooks, &found{Hook: hook, view: r.project, project: true})
		}
	}
	for _, hook := range r.hooks {
		for _, requirement := range r.requirements {
			if requirement.Fits(hook.Hook) {
				hook.needs = append(hook.needs, requirement)
			}
		}
	}
}

// personCanStart reports whether a person can start the person-only items with the session ID: the host has commands,
// or the client offers them as prompts. It asks the client once.
func (r *runner) personCanStart() bool {
	if r.canStart == nil {
		can := r.project.Session.Commands || r.request.Prompts != nil && r.request.Prompts()
		r.canStart = &can
	}
	return *r.canStart
}

// allowed keeps what a package can send of a session to the hooks that guard it, when the session may hold text that
// a person asked for. The hooks of the package of a command that a person runs are what the person asked for.
func (r *runner) allowed(h *found) bool {
	if h.Package == r.started || r.event.session != "" && (!h.Private || r.personCanStart()) {
		return true
	}
	return len(h.needs) > 0 || Guards(h.Hook)
}

// Withheld reports whether the privacy rule can keep the hook from running: it does where a person cannot start the
// person-only commands of its package.
func Withheld(h catalog.Hook) bool { return h.Private && !Guards(h) }

// Guards reports whether the hook runs also when the privacy rule applies: a rule names it, or it can stop a call.
func Guards(h catalog.Hook) bool { return h.Named || beforeTool(h.Event) && !h.Async }

// native reports whether the hook gets the event as the client sent it, and not as Claude Code would.
func (h *found) native() bool {
	return h.Codex || h.Portable || strings.Contains(h.Matcher, "apply_patch")
}

// runs reports whether the hook can run for the event at all.
func (r *runner) runs(e event, h *found) bool {
	return h.Reason == "" && h.Unsupported == "" && h.Event == e.name && r.loaded(h)
}

// fit is the call as the hook gets it, if its matcher takes it. weak says that an allow and a changed input of the
// hook have no effect.
func fit(matcher, name string, c call) (_ call, weak, ok bool) {
	if matches(matcher, name, c.names) {
		return c, false, true
	}
	renamed, monitor := c.monitored(name)
	return renamed, true, monitor && matches(matcher, name, renamed.names)
}

// jobs are the runs of hooks for one form of the event.
func (r *runner) jobs(e event) []job {
	var result []job
	for index, h := range r.hooks {
		if !r.runs(e, h) || !r.allowed(h) {
			continue
		}
		if h.Portable && e.name == "SessionStart" && !slices.Contains(portableSources, e.fields.text("source")) {
			continue
		}
		// Claude Code has no servers yet when it starts, so it does not run such a hook there.
		if h.Tool != "" && e.name == "SessionStart" &&
			slices.Contains([]string{"startup", "resume"}, e.fields.text("source")) {
			continue
		}
		// A portable hook sees a patch only as the files that it changes, so it needs a patch that Beech can read.
		if e.unreadable && (h.Portable || !h.native()) {
			if matches(h.Matcher, e.name, []string{"Edit", "MultiEdit"}) || matches(h.Matcher, e.name, []string{"Write"}) {
				result = append(result, job{index: index, hook: h, unreadable: true})
			}
			continue
		}
		calls := e.calls
		if h.native() {
			calls = e.own
		}
		for _, c := range calls {
			got, weak, ok := fit(h.Matcher, e.name, c)
			if !ok || h.If != "" && (!toolEvent(e.name) || !holds(h.If, got, r.event.directory, r.home)) {
				continue
			}
			// A rule for Bash on a Monitor command cannot allow or change that command.
			weak = weak || got.fields.text("tool_name") == "Monitor" && strings.HasPrefix(h.If, "Bash")
			if h.Package == r.own {
				got.fields = maps.Clone(got.fields)
				got.fields["tool_input"] = r.ownInput
			}
			result = append(result, job{index: index, hook: h, call: got, weak: weak && beforeTool(e.name)})
		}
	}
	return result
}

// missing are the requirements that no hook serves for the event, so what they guard must not happen.
func (r *runner) missing(e event) []catalog.Requirement {
	calls := e.calls
	if e.unreadable {
		calls = e.own
	}
	var result []catalog.Requirement
	for _, requirement := range r.requirements {
		served := func(c call) bool {
			return slices.ContainsFunc(r.hooks, func(h *found) bool {
				if !requirement.Fits(h.Hook) || !r.runs(e, h) || h.Async {
					return false
				}
				_, _, ok := fit(h.Matcher, e.name, c)
				return ok || h.native() && slices.ContainsFunc(e.own, func(own call) bool {
					_, _, ok := fit(h.Matcher, e.name, own)
					return ok
				})
			})
		}
		unserved := slices.ContainsFunc(requirement.Events, func(stored config.HookEvent) bool {
			return stored.Event == e.name && slices.ContainsFunc(calls, func(c call) bool {
				_, _, ok := fit(stored.Matcher, e.name, c)
				return ok && !served(c)
			})
		})
		if unserved {
			result = append(result, requirement)
		}
	}
	return result
}

// existing is the folder, or the nearest one above it that is there.
func existing(dir string) string {
	for dir != "" {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return dir
}

// value is the value of a name in an environment, or "".
func value(env []string, name string) string {
	for _, entry := range env {
		if found, ok := strings.CutPrefix(entry, name+"="); ok {
			return found
		}
	}
	return ""
}
