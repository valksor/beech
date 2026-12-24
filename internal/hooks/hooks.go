// Package hooks runs the hooks of packages for one event of a client, and makes one answer of theirs.
package hooks

import (
	"context"
	"errors"
	"fmt"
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
}

// found is one hook as both directories of the event give it.
type found struct {
	catalog.Hook
	// view is that of a directory that turns the hook on, and gives the values of its package.
	view  catalog.View
	needs []catalog.Requirement
}

type runner struct {
	request Request
	event   event
	// project is the view of the project directory.
	project      catalog.View
	hooks        []*found
	requirements []catalog.Requirement
	// directory is where a hook starts, and home is that of the client.
	directory, home string
	// ending ends with a signal to "beech hook" and at the total time limit.
	ending context.Context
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
	if event.ofBeech() {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, Limits(request.Client, event.name).Total)
	defer cancel()
	r := &runner{request: request, event: event, ending: ctx, home: value(request.Env, "HOME")}
	if err := r.load(); err != nil {
		return nil, err
	}
	verdict, err := r.decide()
	if err != nil {
		return nil, err
	}
	return r.reply(verdict)
}

// load resolves the project directory and that of the event, because the rules of both count.
func (r *runner) load() error {
	project := r.request.Caller.Dir
	if set := value(r.request.Env, "CLAUDE_PROJECT_DIR"); r.request.Client == ClaudeCode && set != "" {
		project = set
	}
	if !filepath.IsAbs(r.event.directory) {
		r.event.directory = project
	}
	r.directory = r.event.directory
	if nearest := existing(r.directory); nearest != r.directory {
		r.directory = existing(project)
	}
	views := []catalog.View{r.resolve(existing(project))}
	if other := existing(r.event.directory); !scope.SameDir(other, existing(project)) {
		views = append(views, r.resolve(other))
	}
	r.project = views[0]
	if err := r.event.translate(r.project); err != nil {
		return err
	}
	r.merge(views)
	return r.event.split(r.request.Client)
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
	for _, hook := range r.hooks {
		for _, requirement := range r.requirements {
			if requirement.Fits(hook.Hook) {
				hook.needs = append(hook.needs, requirement)
			}
		}
	}
}

// canStart reports whether a person can start an item that only a person may run, with the session in the client.
// No client can before such items are built.
func canStart(string, string) bool { return false }

// allowed keeps what a package can send of a session to the hooks that guard it, when the session may hold text that
// a person asked for.
func (r *runner) allowed(h *found) bool {
	if r.event.session != "" && (!h.Private || canStart(r.request.Client, r.event.session)) {
		return true
	}
	return len(h.needs) > 0 || h.Named || beforeTool(h.Event)
}

// native reports whether the hook gets the event as the client sent it, and not as Claude Code would.
func (h *found) native() bool {
	return h.Codex || h.Portable || strings.Contains(h.Matcher, "apply_patch")
}

// runs reports whether the hook can run for the event at all.
func (r *runner) runs(e event, h *found) bool {
	return h.Reason == "" && h.Unsupported == "" && h.Event == e.name && !h.Async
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
		// An async hook runs after the answer. It is queued here when that is built.
		if !r.runs(e, h) || !r.allowed(h) {
			continue
		}
		if h.Portable && e.name == "SessionStart" && !slices.Contains(portableSources, e.fields.text("source")) {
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
				if !requirement.Fits(h.Hook) || !r.runs(e, h) {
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
