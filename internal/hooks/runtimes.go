package hooks

import (
	"fmt"
	"path/filepath"

	"github.com/valksor/beech/internal/config"
)

// tooOld says why a program that a required hook needs is not a runtime that is new enough. found is where PATH has
// it. The recorded version counts, so that no event starts the runtime.
func tooOld(home, program, found string) error {
	// reason: the view has reported a broken file, and the last valid copy applies here too
	settings, _ := config.Load(home)
	runtime, recorded := settings.Runtimes[program]
	switch {
	case !recorded || runtime.Minimum == "":
		return nil
	// Another file would run than the recorded one, so the recorded version says nothing about it.
	case found != filepath.Join(config.RuntimeDir(home), program) || config.LinkProblem(home, program, runtime) != "":
		return fmt.Errorf("the version of the program %q cannot be read, and the minimum is %s", program, runtime.Minimum)
	case runtime.Below(runtime.Version):
		return fmt.Errorf("the program %q has the version %s, below the minimum %s", program, runtime.Version,
			runtime.Minimum)
	}
	return nil
}
