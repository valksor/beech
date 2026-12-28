package hooks

import (
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/store"
)

// memory is what Beech keeps of the session: that of a host by its folder, and else by the ID of the client. It is nil
// for a session that nobody named.
func memory(view catalog.View, session string) *store.HookSession {
	if folder := view.Session.Folder; folder != "" {
		session = folder
	}
	home, err := store.Open()
	if session == "" || err != nil {
		return nil
	}
	result := home.HookSession(session)
	return &result
}

func itemMark(pkg, item string) string { return pkg + "/" + item }

func onceMark(h catalog.Hook) string {
	return strings.Join([]string{h.Package, h.Item, h.Event, h.Digest}, "\x00")
}

// StartItem turns the hooks in the front matter of the item on for the session. It returns what the reader of the item
// should know when that does not work.
func StartItem(view catalog.View, session string, item catalog.Item) string {
	name := item.Info.Kind + "/" + item.Info.Name
	of := slices.DeleteFunc(view.Hooks(), func(h catalog.Hook) bool {
		return h.Package != item.PackageName() || h.Item != name || h.Reason != "" || h.Unsupported != ""
	})
	if len(of) == 0 {
		return ""
	}
	kept := memory(view, session)
	if kept == nil {
		return "Beech: the hooks of this " + item.Info.Kind + " do not run, because Beech does not know the session."
	}
	err := kept.Mark(itemMark(item.PackageName(), name))
	for _, h := range of {
		if err == nil && h.Once {
			err = kept.Unmark(onceMark(h))
		}
	}
	if err != nil {
		return "Beech: the hooks of this " + item.Info.Kind + " do not run, because Beech cannot store the session."
	}
	return ""
}

// loaded reports whether the hook can run in the session: one of an item only after the session loaded the item.
func (r *runner) loaded(h *found) bool {
	if h.Item == "" {
		return true
	}
	kept := memory(r.project, r.event.session)
	if kept == nil || !kept.Has(itemMark(h.Package, h.Item)) {
		return false
	}
	return !h.Once || !kept.Has(onceMark(h.Hook))
}

// worked ends a hook that runs once.
func (r *runner) worked(h *found) {
	if h.Item == "" || !h.Once {
		return
	}
	if kept := memory(r.project, r.event.session); kept != nil {
		// reason: without the mark the hook runs again, which is safe
		_ = kept.Mark(onceMark(h.Hook))
	}
}

// follow keeps what the event changes for the hooks of items: a command that a person started, and the end of the
// session.
func (r *runner) follow(v verdict) {
	switch {
	case r.event.name == "SessionEnd":
		if kept := memory(r.project, r.event.session); kept != nil {
			// reason: the cleanup removes what stays
			_ = kept.End()
		}
	case r.event.item != nil && v.decision != deny && !v.stop:
		// reason: the client has no place for a note here, and the command works without its hooks
		_ = StartItem(r.project, r.event.session, *r.event.item)
	}
}

// keepCall keeps the session of a call of a tool of Beech. Claude Code sends the server only the ID of the call.
func (e event) keepCall() {
	call := e.fields.text("tool_use_id")
	if e.name != "PreToolUse" || call == "" || e.session == "" {
		return
	}
	if home, err := store.Open(); err == nil {
		// reason: without it the server says that it does not know the session
		_ = home.KeepCall(call, e.session)
	}
}

// SessionOfCall is the session in which "beech hook" saw the call of a tool of Beech, or "".
func SessionOfCall(call string) string {
	home, err := store.Open()
	if call == "" || err != nil {
		return ""
	}
	return home.CallSession(call)
}
