package hooks

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/launch"
	"github.com/valksor/beech/internal/pkgformat"
)

const (
	// atOnce is how many hooks run at the same time.
	atOnce = 16
	// personLimit is how much of the standard error of a failed hook a person gets.
	personLimit = 500
)

// neutral stands for every text of a hook of a package that the role gives nothing of.
const neutral = "A hook blocked this."

// job is one run of one hook, for one call.
type job struct {
	// index is the place of the hook among all, which orders the texts.
	index int
	hook  *found
	call  call
	// weak says that an allow and a changed input of the hook have no effect.
	weak bool
	// unreadable is a hook that would see a file of a patch that Beech cannot read.
	unreadable bool
	answer     answer
	// took is how long the run took.
	took time.Duration
}

// run runs the hooks of the jobs at the same time and stores their answers.
func (r *runner) run(jobs []job) {
	slots := make(chan struct{}, atOnce)
	var wait sync.WaitGroup
	for i := range jobs {
		wait.Go(func() {
			// A panic would end Beech with exit code 2, which the clients read as a block.
			defer func() {
				if recover() != nil {
					jobs[i].answer = r.failed(jobs[i], errors.New("a fault of Beech itself stopped it"), "")
				}
			}()
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-r.ending.Done():
			}
			started := time.Now()
			jobs[i].answer = r.one(jobs[i])
			jobs[i].took = time.Since(started)
		})
	}
	wait.Wait()
	for _, j := range jobs {
		if j.answer.failure != nil {
			r.lastFailure = j.answer.failure
		}
	}
}

// one is the answer of one run, also when the run failed.
func (r *runner) one(j job) answer {
	result, stderr, err := r.start(j)
	refused := result.refused
	if err == nil {
		err = r.check(j, &result)
	}
	if err == nil && !result.blocked {
		r.worked(j.hook)
	}
	switch {
	case err != nil:
		result = r.keepDeny(j, result, r.failed(j, err, stderr), err)
	case !j.hook.Open:
		result = hide(r.event.name, result)
	}
	noteRefused(j, &result, refused)
	return result
}

// check applies what a rule and the client ask of an answer.
func (r *runner) check(j job, result *answer) error {
	if j.weak {
		result.input, result.permissions = nil, nil
		if result.decision == allow {
			result.decision, result.reason = "", ""
		}
	}
	for _, need := range j.hook.needs {
		if need.Answer != "" && result.decision == "" && !result.stop {
			return errors.New("it gave no decision, and the rule requires one")
		}
	}
	if result.input == nil {
		return nil
	}
	if j.call.part {
		return errors.New("it changed the input of one file of a patch, and Beech cannot write that back")
	}
	tool := j.call.fields.text("tool_name")
	if patches(r.request.Client) && (tool == "Bash" || tool == "apply_patch") {
		var input fields
		if json.Unmarshal(result.input, &input, lenient) != nil || input["command"].Kind() != '"' {
			return fmt.Errorf("its changed input has no \"command\", which %s needs for %s", r.request.Client, tool)
		}
	}
	return nil
}

// input is what the hook of the job gets on its standard input.
func (r *runner) input(j job) ([]byte, error) {
	switch {
	case j.unreadable:
		return nil, errPatch
	case j.hook.Portable:
		return portableInput(r.event.name, r.event.directory, j.call)
	}
	input, err := json.Marshal(j.call.fields, lenient, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("encode the input: %w", err)
	}
	return input, nil
}

// prepare builds the start of the hook, and says where it starts.
func (r *runner) prepare(ctx context.Context, h *found) (launch.Command, string, error) {
	if h.project {
		command, err := launch.PrepareProjectHook(r.project, r.request.Env, h.Command, h.Args)
		return command, r.directory, startError(err)
	}
	pkg := r.confined(h)
	command, err := launch.PrepareHook(ctx, r.project, r.request.Env, launch.Hook{
		Package: pkg, Command: h.Command, Args: h.Args, Portable: h.Portable,
		EnvFile: slices.Contains([]string{"SessionStart", "CwdChanged", "Setup"}, h.Event),
	})
	if err != nil {
		return launch.Command{}, "", startError(err)
	}
	if h.Portable {
		return command, pkg.Root, nil
	}
	return command, r.directory, nil
}

// confined is the package of the hook. The sandbox of each directory of the event counts, so that neither can be used
// to get around it.
func (r *runner) confined(h *found) catalog.Package {
	pkg := h.view.ProgramPackage(h.Package)
	for _, view := range r.views {
		pkg = view.Confine(pkg)
	}
	return pkg
}

// startError says why a hook cannot be prepared, without the name of the program that is not there.
func startError(err error) error {
	if errors.Is(err, launch.ErrNotOnPath) {
		return errors.New("its program is not on PATH")
	}
	return err
}

// programs looks for those that a rule requires for the hook.
func (r *runner) programs(h *found, env []string) error {
	path := value(env, "PATH")
	for _, need := range h.needs {
		for _, program := range need.Programs {
			found, err := launch.Find(program, path)
			if err != nil {
				return fmt.Errorf("the program %q is not on its PATH", program)
			}
			if err := tooOld(r.project.Home, program, found); err != nil {
				return err
			}
		}
	}
	return nil
}

// ended says which limit stopped a run, or nothing.
func (r *runner) ended(ctx context.Context, limit time.Duration) error {
	switch {
	case errors.Is(r.ending.Err(), context.DeadlineExceeded):
		return errors.New("the time limit of all hooks was reached")
	case r.ending.Err() != nil:
		return errors.New("it was stopped together with Beech")
	case ctx.Err() != nil:
		return slowError(limit.Seconds())
	}
	return nil
}

// start runs the command of the hook and reads what it printed. stderr is the end of its standard error.
func (r *runner) start(j job) (result answer, stderr string, err error) {
	h, name := j.hook, r.event.name
	input, err := r.input(j)
	if err != nil {
		return answer{}, "", err
	}
	switch {
	case h.URL != "":
		result, err = r.send(j, input)
		return result, "", err
	case h.Tool != "":
		result, err = r.call(j, input)
		return result, "", err
	}
	command, directory, err := r.prepare(r.ending, h)
	if err != nil {
		return answer{}, "", err
	}
	if err := r.programs(h, command.Env); err != nil {
		return answer{}, "", err
	}
	limit := timeout(name, h.Timeout)
	ctx, cancel := context.WithTimeout(r.ending, limit)
	defer cancel()
	ran, err := launch.RunHook(ctx, r.ending, command, directory, string(input))
	stderr = tail(ran.Stderr)
	// Also a run that fails below says which hosts it could not reach.
	defer func() { result.refused = ran.Refused }()
	switch {
	case ran.ExitCode >= 0:
	case r.ended(ctx, limit) != nil:
		return answer{}, stderr, r.ended(ctx, limit)
	case errors.Is(err, launch.ErrSandbox):
		return answer{}, "", err
	case errors.Is(err, launch.ErrNotStarted):
		return answer{}, stderr, errors.New("it cannot start")
	default:
		return answer{}, stderr, errors.New("a signal ended it")
	}
	if ran.Dropped > 0 {
		return answer{}, stderr, errors.New("its output is over the limit of 1 MB")
	}
	if h.Portable {
		result, err = readPortable(name, ran.ExitCode, ran.Stdout)
	} else {
		result, err = readAnswer(name, ran.ExitCode, ran.Stdout, ran.Stderr, r.strict(h))
		result.blocked = ran.ExitCode == 2
	}
	if err == nil && !command.Decides() {
		err = undecided(&result)
	}
	return result, stderr, shellFailed(ran.NoHereDocument, err)
}

// strict reports whether a failure of the hook blocks, so that its answer has to be one that can be read.
func (r *runner) strict(h *found) bool {
	return len(h.needs) > 0 || (h.Block || r.project.Session.DenyFailures) && !stops(r.event.name)
}

// slowError is a hook that did not end in its time, in seconds.
type slowError float64

func (e slowError) Error() string { return fmt.Sprintf("it did not end in %g seconds", float64(e)) }

// tail is the end of a text.
func tail(text string) string {
	text = strings.TrimSpace(text)
	if extra := utf8.RuneCountInString(text) - personLimit; extra > 0 {
		text = string([]rune(text)[extra:])
	}
	return text
}

// failed is what a failed hook gives: a note for the person, and a deny when its failure blocks.
func (r *runner) failed(j job, cause error, stderr string) answer {
	h := j.hook
	text := fmt.Sprintf("Beech: the hook %s of %s failed: %s", h.Name, h.Package, cause)
	result := answer{person: []string{text}, failure: &Failure{h.Package, h.Name, cause.Error()}}
	if stderr != "" && h.Open {
		result.person[0] += "\n" + r.request.Clean(stderr)
	}
	// Claude Code does not change the model when a hook is too slow to say if it may.
	_, slow := errors.AsType[slowError](cause)
	slow = slow && r.event.name == "PreModelSwitch"
	if !slow && !r.blocks(len(h.needs) > 0, h.Block) {
		return result
	}
	result.decision, result.reason = deny, text
	if !h.Open {
		result.reason = neutral
	}
	return result
}

// blocks reports whether a failure denies.
func (r *runner) blocks(required, onFailure bool) bool {
	// A host can make each failure count as that of a required hook.
	strict := r.project.Session.DenyFailures
	switch name := r.event.name; {
	case !pkgformat.CanStop(name):
		return false
	case stops(name):
		// A block while the hook already keeps the agent working would loop.
		return (required || strict) && !r.event.fields.flag("stop_hook_active")
	}
	return required || onFailure || strict
}

// hide keeps of an answer only what guards: a deny or an ask without the text of the hook, a cancel, and a changed
// input.
func hide(event string, from answer) answer {
	result := answer{input: from.input}
	if action := from.specific["action"]; string(action) == `"cancel"` {
		result.specific = map[string]jsontext.Value{"action": action}
	}
	if from.decision == ask || from.decision == deny && !stops(event) {
		result.decision, result.reason = from.decision, neutral
	}
	return result
}
