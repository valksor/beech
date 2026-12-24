package hooks

import (
	"cmp"
	"slices"

	"github.com/valksor/beech/internal/catalog"
)

// The results of a hook that are no decision.
const (
	noResult = "none"
	failed   = "failed"
	queuedUp = "queued"
	absent   = "missing"
)

// Ran is one hook that ran for an event, or that should have.
type Ran struct {
	Package  string `json:"package"`
	Revision string `json:"revision"`
	Hook     string `json:"hook"`
	Result   string `json:"result"`
	Duration int64  `json:"duration_ms"`
	// Decided marks a hook whose answer is the decision of the event.
	Decided bool `json:"decided"`
}

// worse orders the results of the runs of one hook for several files of a patch.
var worse = map[string]int{noResult: 0, allow: 1, ask: 2, deny: 3, failed: 4}

// queuedOf are the async hooks that wait in a queue now.
func queuedOf(later, unqueued []job) []job {
	return slices.DeleteFunc(slices.Clone(later), func(j job) bool {
		return slices.ContainsFunc(unqueued, func(o job) bool { return o.index == j.index })
	})
}

// ranHooks lists each hook once, with what it said and whether that decided.
func (r *runner) ranHooks(v verdict, jobs, waiting []job, missing []catalog.Requirement) []Ran {
	result, at := []Ran{}, map[int]int{}
	add := func(index int, one Ran) {
		i, known := at[index]
		if !known {
			at[index] = len(result)
			result = append(result, one)
			return
		}
		if worse[one.Result] > worse[result[i].Result] {
			result[i].Result = one.Result
		}
		result[i].Duration, result[i].Decided = max(result[i].Duration, one.Duration), result[i].Decided || one.Decided
	}
	of := func(j job, said string) Ran {
		return Ran{
			Package: j.hook.Package, Revision: r.project.Revision(j.hook.Package), Hook: j.hook.Name, Result: said,
		}
	}
	decided := slices.ContainsFunc(jobs, func(j job) bool { return j.answer.decision == v.decision }) ||
		len(missing) > 0 && r.blocks(true, false)
	for _, j := range jobs {
		said := cmp.Or(j.answer.decision, noResult)
		if j.answer.failure != nil {
			said = failed
		}
		one := of(j, said)
		one.Duration = j.took.Milliseconds()
		// A deny of Beech itself, such as for two changed inputs, is made by those that changed the input.
		one.Decided = v.decision != "" && (j.answer.decision == v.decision || !decided && j.answer.input != nil) ||
			v.stop && j.answer.stop
		add(j.index, one)
	}
	for _, j := range waiting {
		add(j.index, of(j, queuedUp))
	}
	seen := map[string]bool{}
	for _, requirement := range missing {
		if name := requirement.Package + " " + requirement.Name; !seen[name] && r.blocks(true, false) {
			seen[name] = true
			result = append(result, Ran{
				Package: requirement.Package, Revision: r.project.Revision(requirement.Package), Hook: requirement.Name,
				Result: absent, Decided: v.decision == deny,
			})
		}
	}
	return result
}
