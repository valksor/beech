package launch

import (
	"bytes"
	"sync"
	"syscall"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
)

// Refused says that the sandbox refused a host that a program asked for.
func Refused(host string) string { return "the sandbox refused the network to " + host }

// HereDocument says that the shell of a program failed at a here-document, and what a person can do.
func (c Command) HereDocument() string {
	set := "beech grant set " + c.key
	if c.key == config.ProjectKey {
		set = "beech project set <directory> --sandbox"
	}
	return "its shell could not write a here-document in the sandbox. A person can allow that with " +
		"\"--here-documents\" in \"" + set + "\""
}

// watch looks for the message of the shell in the standard error of a confined program.
type watch struct {
	lock  sync.Mutex
	tail  []byte
	found bool
	// report, when set, runs at the first find.
	report func()
}

func (w *watch) Write(data []byte) (int, error) {
	w.lock.Lock()
	defer w.lock.Unlock()
	if w.found {
		return len(data), nil
	}
	// The message can come in two parts.
	all := append(w.tail, data...)
	if w.found = bytes.Contains(all, []byte(sandbox.NoHereDocument)); w.found && w.report != nil {
		w.report()
	}
	w.tail = bytes.Clone(all[max(0, len(all)-len(sandbox.NoHereDocument)+1):])
	return len(data), nil
}

func (w *watch) seen() bool {
	if w == nil {
		return false
	}
	w.lock.Lock()
	defer w.lock.Unlock()
	return w.found
}

// watchFor is nil for a program that is not confined.
func watchFor(box *sandbox.Started) *watch {
	if box == nil {
		return nil
	}
	return &watch{}
}

// note puts into the result what the sandbox kept from the program.
func (c Command) note(result *Result, box *sandbox.Started, said *watch) {
	for _, host := range box.Refused() {
		result.Refused = append(result.Refused, host)
		result.Warnings = append(result.Warnings, Refused(host))
	}
	if said.seen() {
		result.NoHereDocument = c.HereDocument()
		result.Warnings = append(result.Warnings, result.NoHereDocument)
	}
}

// terminate asks a program to end: through its sandbox where a signal from outside does not reach it.
func terminate(group int, box *sandbox.Started) error {
	if box.Signal(syscall.SIGTERM, true) {
		return nil
	}
	return signalGroup(group, syscall.SIGTERM)
}
