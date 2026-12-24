package catalog

import (
	"fmt"
	"slices"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/store"
)

// Session is what the session of a host gives a caller. The zero value is a caller without one.
type Session struct {
	// Given means that the caller has a handle, or values of it that cannot be used.
	Given bool
	// Err says why the handle gives no items.
	Err error
	// ID is the session ID of the host, and Role its role. Both can be empty.
	ID, Role string
	// Off are references of what the host turned off.
	Off []string
	// DenyFailures makes each failure of a hook that can stop an action a deny.
	DenyFailures bool
	// Maximum, when set, confines each program and is the largest grant that the host accepts.
	Maximum *config.Grant
	// Folder is where the session is stored. It is empty with an error.
	Folder string
	// Person means that the host can ask a person, about the calls of the tools that it sends with these events.
	Person        bool
	Events, Tools []string
	// Commands means that a person can type commands in the host, so that the hooks of a private package may run.
	Commands bool
	// Helper is what "load" gives for an agent when the host starts helpers itself.
	Helper string
	// Agents and ReadOnly are the limits of a child session.
	Agents   []string
	ReadOnly bool
}

// bySession marks in place of a rule name what the session turns off. No rule name has a space.
const bySession = "session of the host"

// ClientID is the session ID that hooks see, when the client gave id. A handle that does not work gives none, so that
// a choice that a package keeps for a session is not lost.
func (s Session) ClientID(id string) string {
	switch {
	case !s.Given:
		return id
	case s.Err != nil:
		return ""
	case s.ID != "":
		return s.ID
	}
	return id
}

// limit gives the caller the role of the session.
func (s Session) limit(caller Caller) Caller {
	switch {
	case s.Err != nil || s.Role == "" || caller.RoleErr != nil:
	case caller.RoleGiven && caller.Role != s.Role:
		caller.RoleErr = fmt.Errorf("the role of the session is %q and the client asks for %q: use one value",
			s.Role, caller.Role)
	default:
		caller.Role, caller.RoleGiven = s.Role, true
	}
	return caller
}

func offBy(rule string) string {
	if rule == bySession {
		return "the " + bySession
	}
	return fmt.Sprintf("the rule %q", rule)
}

// ToolOff reports whether the session, or the agent of a child session, turns off one tool of the server.
func (v View) ToolOff(server Server, tool string) bool {
	word := ClaudeWord(tool)
	return slices.Contains(v.Session.Off, server.Ref()+"/"+tool) ||
		server.only != nil && !slices.Contains(server.only, word) || slices.Contains(server.denied, word)
}

// InstalledRef reports whether the reference names something that is installed, or a server that a person added.
func (v View) InstalledRef(ref config.Ref) bool {
	if ref.Own() {
		return slices.ContainsFunc(v.Servers, func(s Server) bool { return s.Ref() == store.OwnRef(ref.Name) })
	}
	return v.resolved != nil && v.resolved.absent(ref, nil) == ""
}

// Revision is the commit that the package "<package>@<marketplace>" is from, or nothing.
func (v View) Revision(key string) string { return v.packages[key].revision }
