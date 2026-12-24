package host

import (
	"encoding/json/jsontext"
	"maps"
	"path/filepath"
	"slices"

	"github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/store"
)

// briefing is what "new" says of a child session with an agent, so that the host can start it.
type briefing struct {
	// Brief is the text that "load" gives a plain client.
	Brief       string      `json:"brief"`
	Model       string      `json:"model"`
	ClientTools clientTools `json:"client_tools"`
	Unresolved  []string    `json:"unresolved"`
}

// clientTools are the tools of the client that the host must enforce. Without "allowed", the agent names none.
type clientTools struct {
	Allowed    *[]string `json:"allowed,omitzero"`
	Disallowed []string  `json:"disallowed"`
}

// childParams are those of "new" for a child. It gets each other value from its parent, at each use.
var childParams = []string{"action", "parent", "parent_key", "agent", "read_only", "session_id", "off"}

func (c *connection) createChild(home store.Store, in sessionParams, given map[string]jsontext.Value) (any, error) {
	for _, key := range slices.Sorted(maps.Keys(given)) {
		if !slices.Contains(childParams, key) {
			return nil, refused(codeBadRequest, "a child session gets %q from its parent: remove it", key)
		}
	}
	folder, parent, err := c.open(home, in.Parent, in.ParentKey)
	if err != nil {
		return nil, err
	}
	content := session.Session{
		Directory: parent.Directory, Parent: filepath.Base(folder), ReadOnly: in.ReadOnly,
		// The strict options stay with the child also when the folder of the parent is gone.
		HookFailure: parent.HookFailure, Sandbox: parent.Sandbox, MaxGrants: parent.MaxGrants,
	}
	if err := in.apply(home, &content); err != nil {
		return nil, err
	}
	var brief *briefing
	if in.Agent != "" {
		item, err := viewOf(parent, parent.Off).Find(in.Agent, "agent")
		if err != nil {
			return nil, refused(codeUnknownItem, "%s", c.clean(err.Error()))
		}
		content.Agent = item.PackageName() + ":" + item.Info.Name
		brief = &briefing{Model: item.Info.Model}
	}
	effective, err := session.Inherit(home, content)
	if err != nil {
		return nil, err
	}
	covered, err := check(home, effective)
	if err != nil {
		return nil, err
	}
	if err := needsSandbox(covered.view, effective.Client); err != nil {
		return nil, err
	}
	if brief != nil {
		item, err := viewOf(parent, parent.Off).Find(content.Agent, "agent")
		if err == nil {
			brief.Brief, err = covered.view.Text(item, "")
		}
		if err != nil {
			return nil, refused(codeInternal, "%s", c.clean(err.Error()))
		}
		limits := covered.view.Child
		if limits == nil {
			return nil, refused(codeInternal, "the agent of the child session is not available")
		}
		if limits.Allowed != nil {
			brief.ClientTools.Allowed = &limits.Allowed
		}
		brief.ClientTools.Disallowed = append([]string{}, limits.Disallowed...)
		brief.Unresolved = append([]string{}, limits.Unresolved...)
	}
	handle, key, made, err := session.New(home, content)
	if err != nil {
		return nil, err
	}
	c.own(made)
	c.follow(home, handle, made)
	return answerOfSession{
		identity: &identity{handle, key}, briefing: brief, Send: covered.send, Problems: covered.problems,
		Environment: map[string]string{session.Env: handle},
	}, nil
}
