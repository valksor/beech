package hooks

import (
	"cmp"
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/store"
)

// AskText is all that the agent gets of an "ask" that is a deny.
const AskText = "Beech blocked this. A yes in the chat does not unblock it. A person must do it outside the agent."

// verdict is the one answer of all hooks of an event.
type verdict struct {
	decision                  string
	reasons, contexts, person []string
	stop                      bool
	stopReasons               []string
	input, permissions        jsontext.Value
	interrupt                 bool
	top, specific             map[string]jsontext.Value
	// notes are the texts for the agent of a call that Beech makes itself.
	notes []string
	// asked are the texts for the person of an "ask", and ran are the hooks that ran.
	asked []string
	ran   []Ran
}

// decide runs the hooks and combines their answers.
func (r *runner) decide() (answer verdict, err error) {
	started := time.Now()
	defer func() {
		if len(answer.ran) != 0 || err != nil {
			store.RecordActivityAt(r.project.Home, store.HookActivity, hookOutcome(answer, err), started)
		}
	}()
	jobs, later := apart(r.jobs(r.event))
	// Before the other hooks, so that the queue has the order of the events.
	unqueued := r.enqueue(later)
	waiting := queuedOf(later, unqueued)
	r.run(jobs)
	missing := r.missing(r.event)
	var result verdict
	changed := changing(jobs)
	denied := len(missing) > 0 && r.blocks(true, false) ||
		slices.ContainsFunc(jobs, func(j job) bool { return j.answer.decision == deny })
	switch {
	case denied || len(changed) == 0:
	case r.fixed:
		h := changed[0].hook
		r.refuse(&result, fmt.Sprintf("Beech: the hook %s of %s changed the input, which would change what this call does, "+
			"so Beech blocked the call", h.Name, h.Package), h.Open)
	case len(changed) > 1:
		first, second := changed[0].hook, changed[1].hook
		r.refuse(&result, fmt.Sprintf("Beech: the hooks %s of %s and %s of %s both changed the input of the tool, so Beech "+
			"blocked the call", first.Name, first.Package, second.Name, second.Package), first.Open && second.Open)
	default:
		again, err := r.again(jobs, changed[0], &result)
		if err != nil {
			return verdict{}, err
		}
		jobs = again.jobs
		missing = append(missing, again.missing...)
		result.input = changed[0].answer.input
	}
	jobs = append(jobs, unqueued...)
	r.combine(&result, jobs, missing)
	result.ran = r.ranHooks(result, jobs, waiting, missing)
	return result, nil
}

func hookOutcome(answer verdict, err error) store.ActivityOutcome {
	switch {
	case answer.decision == deny || answer.stop:
		return store.ActivityDenied
	case answer.decision == ask:
		return store.ActivityAsk
	case slices.ContainsFunc(answer.ran, func(one Ran) bool { return one.Result == failed }):
		return store.ActivityFailed
	default:
		return store.ActivityResult(err)
	}
}

// changing are the first job of each hook that changed the input.
func changing(jobs []job) []job {
	var result []job
	for _, j := range jobs {
		if j.answer.input != nil && !slices.ContainsFunc(result, func(o job) bool { return o.index == j.index }) {
			result = append(result, j)
		}
	}
	return result
}

type round struct {
	jobs    []job
	missing []catalog.Requirement
}

// again runs the other hooks of the call with the input that one of them changed.
func (r *runner) again(first []job, changer job, result *verdict) (round, error) {
	changed, err := r.event.fields.with("tool_input", changer.answer.input)
	if err != nil {
		return round{}, err
	}
	next := r.event
	next.fields = changed
	if err := next.split(r.request.Client); err != nil {
		return round{}, err
	}
	now, _ := apart(r.jobs(next))
	second := slices.DeleteFunc(now, func(j job) bool { return j.index == changer.index })
	r.run(second)
	for _, j := range second {
		if j.answer.input != nil {
			r.refuse(result, fmt.Sprintf("Beech: the hook %s of %s changed the input again, so Beech blocked the call",
				j.hook.Name, j.hook.Package), j.hook.Open)
			break
		}
	}
	var jobs []job
	for _, j := range first {
		if j.index != changer.index {
			rerun := slices.ContainsFunc(second, func(o job) bool { return o.index == j.index })
			switch {
			// An ask stays, and the other texts are those of the new run.
			case rerun && j.answer.decision == ask:
				j.answer = answer{decision: ask, reason: j.answer.reason}
			case rerun:
				continue
			// An allow was for another input.
			case j.answer.decision == allow:
				j.answer.decision, j.answer.reason, j.answer.permissions = "", "", nil
			}
		}
		jobs = append(jobs, j)
	}
	jobs = append(jobs, second...)
	slices.SortStableFunc(jobs, func(a, b job) int { return cmp.Compare(a.index, b.index) })
	return round{jobs, r.missing(next)}, nil
}

// refuse is a deny of Beech itself. The agent gets no names of a package that the role hides.
func (r *runner) refuse(result *verdict, text string, open bool) {
	result.decision = deny
	if !open {
		result.person = append(result.person, text)
		text = neutral
	}
	result.reasons = append(result.reasons, text)
}

var rank = map[string]int{"": 0, allow: 1, ask: 2, deny: 3}

// add appends the texts that are not there yet.
func add(texts []string, more ...string) []string {
	for _, text := range more {
		if !slices.Contains(texts, text) {
			texts = append(texts, text)
		}
	}
	return texts
}

// combine adds the answers to what Beech may already have decided.
func (r *runner) combine(result *verdict, jobs []job, missing []catalog.Requirement) {
	decide := func(decision, reason string) {
		if rank[decision] > rank[result.decision] {
			result.decision, result.reasons = decision, nil
		}
		if decision == result.decision && reason != "" {
			result.reasons = add(result.reasons, reason)
		}
	}
	result.top, result.specific = map[string]jsontext.Value{}, map[string]jsontext.Value{}
	for _, j := range jobs {
		from := j.answer
		decide(from.decision, from.reason)
		// A hook that ran for several files of a patch says the same thing more than once.
		result.contexts = add(result.contexts, from.context...)
		result.notes = add(result.notes, r.notes(j)...)
		result.person = add(result.person, from.person...)
		if from.stop {
			result.stop = true
			if from.stopReason != "" {
				result.stopReasons = add(result.stopReasons, from.stopReason)
			}
		}
		if from.permissions != nil {
			result.permissions = from.permissions
		}
		result.interrupt = result.interrupt || from.interrupt
		maps.Copy(result.top, from.top)
		if from.specific["action"] != nil {
			// The values of a form belong to the answer that gave them.
			delete(result.specific, "content")
		}
		maps.Copy(result.specific, from.specific)
	}
	if r.blocks(true, false) {
		for _, requirement := range missing {
			text := fmt.Sprintf("Beech: the required hook %s is missing", requirement.Hook)
			if !requirement.Open {
				result.person = add(result.person, text)
				text = neutral
			}
			decide(deny, text)
		}
	}
	for _, j := range jobs {
		if j.answer.decision == ask && j.hook.Open {
			result.asked = append(result.asked,
				fmt.Sprintf("Beech: %s of %s asked for a person: %s", j.hook.Name, j.hook.Package, j.answer.reason))
		}
	}
}

// refuseAsk makes an "ask" a deny, unless a person is there to answer it.
func (r *runner) refuseAsk(result *verdict) {
	if result.decision != ask || r.request.Ask {
		return
	}
	result.decision, result.reasons = deny, []string{AskText}
	result.person = append(result.person, result.asked...)
}
