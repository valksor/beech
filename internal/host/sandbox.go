package host

import (
	"fmt"
	"slices"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/session"
)

// confine puts "sandbox" and "max_grants" of "new" into the session.
func (in sessionParams) confine(content *session.Session) error {
	switch {
	case in.Sandbox != "" && in.Sandbox != session.Required:
		return refused(codeBadRequest, `"sandbox" must be %q`, session.Required)
	case in.Sandbox == "" && in.MaxGrants != nil:
		return refused(codeBadRequest, `"max_grants" needs "sandbox": %q`, session.Required)
	case in.Sandbox == "":
		return nil
	}
	if most := in.MaxGrants; most != nil {
		if most.Source != "" {
			return refused(codeBadRequest, `"max_grants" has no "source"`)
		}
		if err := config.CheckGrant("max_grants", *most); err != nil {
			return refused(codeBadRequest, "%v", err)
		}
		content.MaxGrants = *most
	}
	if err := sandbox.Available(); err != nil {
		return refused(codeSandboxNotReady, "%v", err)
	}
	content.Sandbox = in.Sandbox
	return nil
}

// aboveHook is a hook that the session would run, and whose package has a grant above the maximum.
type aboveHook struct {
	Hook  string       `json:"hook"`
	Above config.Grant `json:"above"`

	required bool
}

func hooksAbove(view catalog.View) []aboveHook {
	if view.Session.Maximum == nil {
		return nil
	}
	requirements := view.Requirements()
	var result []aboveHook
	for _, hook := range view.Hooks() {
		if hook.Reason != "" || hook.Unsupported != "" {
			continue
		}
		above := sandbox.Above(view.ProgramPackage(hook.Package), view.Directory)
		if above.Flags() == "" {
			continue
		}
		found := aboveHook{
			Hook: hook.Package + "/" + config.KindHook + "/" + hook.Name, Above: above,
			required: slices.ContainsFunc(requirements, func(r catalog.Requirement) bool { return r.Fits(hook) }),
		}
		// Two handlers can have one name.
		if i := slices.IndexFunc(result, func(o aboveHook) bool { return o.Hook == found.Hook }); i < 0 {
			result = append(result, found)
		}
	}
	return result
}

// needsSandbox refuses a new session in which a required hook would not start.
func needsSandbox(view catalog.View) error {
	hooks := slices.DeleteFunc(hooksAbove(view), func(h aboveHook) bool { return !h.required })
	if len(hooks) == 0 {
		return nil
	}
	failed := refused(codeNeedsSandbox, `a required hook would not start: its package needs more than "max_grants"`)
	failed.Data = map[string][]aboveHook{"hooks": hooks}
	return failed
}

// aboveProblems tell a person which hooks do not start, because nothing else lists a hook.
func aboveProblems(view catalog.View) []string {
	var result []string
	for _, hook := range hooksAbove(view) {
		result = append(result, fmt.Sprintf(`%s does not start: its package needs more than "max_grants": %s`,
			hook.Hook, hook.Above.Flags()))
	}
	return result
}
