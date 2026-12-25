package host

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/server"
	"github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/store"
)

type sessionParams struct {
	Action      string    `json:"action"`
	Handle      string    `json:"handle"`
	Key         string    `json:"key"`
	Directory   string    `json:"directory"`
	Role        *string   `json:"role"`
	SessionID   *string   `json:"session_id"`
	Client      string    `json:"client"`
	Profile     string    `json:"profile"`
	ClientHooks *bool     `json:"client_hooks"`
	Events      *[]string `json:"events"`
	Tools       *[]string `json:"tools"`
	Person      *bool     `json:"person"`
	Commands    bool      `json:"commands"`
	Helper      *string   `json:"helper"`
	Off         *[]string `json:"off"`
	HookFailure string    `json:"hook_failure"`
	Sandbox     string    `json:"sandbox"`
	// MaxGrants is what "sandbox": "required" accepts.
	MaxGrants *config.Grant `json:"max_grants"`
	// The four of a child session.
	Parent    string `json:"parent"`
	ParentKey string `json:"parent_key"`
	Agent     string `json:"agent"`
	ReadOnly  bool   `json:"read_only"`
}

// actions are the params of each action of "session".
var actions = map[string][]string{
	"new": {
		"directory", "role", "session_id", "client", "profile", "client_hooks", "events", "tools", "person", "commands",
		"helper", "off", "hook_failure", "sandbox", "max_grants", "parent", "parent_key", "agent", "read_only",
	},
	"change": {"handle", "key", "session_id", "off", "person", "events", "tools", "client_hooks", "helper", "role"},
	"attach": {"handle", "key"},
	"end":    {"handle", "key"},
}

// identity is what a host gets of a session that it made.
type identity struct {
	Handle string `json:"handle"`
	Key    string `json:"key"`
}

// answerOfSession is the result of each action. An action leaves out what it does not say.
type answerOfSession struct {
	*identity   `json:",embed"`
	*stored     `json:",embed"`
	*briefing   `json:",embed"`
	Send        hooks.Send        `json:"send"`
	Environment map[string]string `json:"environment,omitzero"`
	Removed     *[]string         `json:"removed,omitzero"`
	Problems    []string          `json:"problems"`
}

// stored is what "attach" gives back.
type stored struct {
	Directory   string   `json:"directory"`
	Role        string   `json:"role"`
	SessionID   string   `json:"session_id"`
	Client      string   `json:"client"`
	Profile     string   `json:"profile"`
	ClientHooks bool     `json:"client_hooks"`
	Events      []string `json:"events"`
	Tools       []string `json:"tools"`
	Person      bool     `json:"person"`
	Commands    bool     `json:"commands"`
	Helper      string   `json:"helper"`
	Off         []string `json:"off"`
	HookFailure string   `json:"hook_failure"`
	Agent       string   `json:"agent,omitzero"`
	ReadOnly    bool     `json:"read_only,omitzero"`
	// Sandbox and MaxGrants are those of "new".
	Sandbox   string       `json:"sandbox"`
	MaxGrants config.Grant `json:"max_grants"`
}

func (c *connection) session(ctx context.Context, params jsontext.Value) (any, error) {
	var in sessionParams
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	allowed, known := actions[in.Action]
	if !known {
		return nil, refused(codeBadRequest, `"action" must be new, change, attach or end`)
	}
	var given map[string]jsontext.Value
	if err := decode(params, &given); err != nil {
		return nil, err
	}
	for _, key := range slices.Sorted(maps.Keys(given)) {
		if key != "action" && !slices.Contains(allowed, key) {
			return nil, refused(codeBadRequest, "the action %q has no param %q", in.Action, key)
		}
	}
	home, err := store.Open()
	if err != nil {
		return nil, err
	}
	c.noticing.Lock()
	defer c.noticing.Unlock()
	switch in.Action {
	case "new":
		if in.Parent != "" {
			return c.createChild(home, in, given)
		}
		return c.create(home, in)
	case "change":
		return c.change(ctx, home, in, given)
	case "attach":
		return c.attach(home, in)
	}
	return c.finish(ctx, home, in)
}

// changes are the params of "change" that have a value to change.
func changes(given map[string]jsontext.Value) []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(given)), func(key string) bool {
		return key == "action" || key == "handle" || key == "key"
	})
}

func (c *connection) create(home store.Store, in sessionParams) (any, error) {
	switch {
	case in.ParentKey != "" || in.Agent != "" || in.ReadOnly:
		return nil, refused(codeBadRequest, `"parent_key", "agent" and "read_only" are for a child: give "parent"`)
	case in.HookFailure != "" && in.HookFailure != session.DenyFailures:
		return nil, refused(codeBadRequest, `"hook_failure" must be %q`, session.DenyFailures)
	case in.Client != "" && in.Client != config.ClientClaude && in.Client != config.ClientCodex:
		return nil, refused(codeBadRequest, `"client" must be %s or %s`, config.ClientClaude, config.ClientCodex)
	case !filepath.IsAbs(in.Directory):
		return nil, refused(codeBadRequest, `"directory" must be an absolute path`)
	}
	location, err := scope.Locate(in.Directory)
	if err == nil {
		var info os.FileInfo
		if info, err = os.Stat(location.Dir); err == nil && !info.IsDir() {
			err = errors.New("it is no folder")
		}
	}
	if err != nil {
		return nil, refused(codeBadRequest, `"directory" is not a folder that Beech can read`)
	}
	content := session.Session{
		Directory: location.Dir, Client: in.Client, Profile: in.Profile, HookFailure: in.HookFailure,
		Commands: in.Commands,
	}
	if err := in.confine(&content); err != nil {
		return nil, err
	}
	if err := in.apply(home, &content); err != nil {
		return nil, err
	}
	covered, err := check(home, content)
	if err != nil {
		return nil, err
	}
	if err := needsSandbox(covered.view, content.Client); err != nil {
		return nil, err
	}
	handle, key, folder, err := session.New(home, content)
	if err != nil {
		return nil, err
	}
	c.own(folder)
	c.follow(home, handle, folder)
	return answerOfSession{
		identity: &identity{handle, key}, Send: covered.send, Problems: covered.problems,
		Environment: map[string]string{session.Env: handle},
	}, nil
}

// apply puts the values that are given into the session, and checks each one.
func (in sessionParams) apply(home store.Store, content *session.Session) error {
	if in.Role != nil {
		if err := knownRole(home, *in.Role); err != nil {
			return err
		}
		content.Role = *in.Role
	}
	if in.Events != nil {
		for _, event := range *in.Events {
			if hooks.HostFields(event) == nil {
				return refused(codeUnknownEvent, "no host can send the event %q", event)
			}
		}
		content.Events = *in.Events
	}
	if in.Tools != nil {
		if slices.Contains(*in.Tools, "") {
			return refused(codeBadRequest, `a name in "tools" is empty`)
		}
		content.Tools = *in.Tools
	}
	if in.Off != nil {
		for _, ref := range *in.Off {
			if _, _, err := reference(ref); err != nil {
				return refused(codeBadRequest, `%q in "off" is not a reference`, ref)
			}
		}
		content.Off = *in.Off
	}
	set := func(value *string, to *string) {
		if value != nil {
			*to = *value
		}
	}
	set(in.SessionID, &content.ID)
	set(in.Helper, &content.Helper)
	if in.ClientHooks != nil {
		content.ClientHooks = *in.ClientHooks
	}
	if in.Person != nil {
		content.Person = *in.Person
	}
	return nil
}

// knownRole accepts "" for no role.
func knownRole(home store.Store, role string) error {
	if role == "" || role == scope.DefaultRole {
		return nil
	}
	// reason: a broken file leaves the last valid copy, which the view reports
	settings, _ := config.Load(home.Dir())
	if _, ok := settings.Roles[role]; !ok {
		return refused(codeUnknownRole, "no role is %q", role)
	}
	return nil
}

// reference reads a reference of "off": that of a rule, or a server reference with "/<tool>" behind it. tool is that
// name, and ref what comes before it.
func reference(text string) (ref config.Ref, tool string, err error) {
	if ref, err = config.ParseRef(text); err == nil {
		return ref, "", nil
	}
	parts := 4 // <package>/server/<server>/<tool>
	if strings.HasPrefix(text, store.OwnRef("")) {
		parts = 3
	}
	split := strings.SplitN(text, "/", parts)
	if len(split) < parts || split[parts-1] == "" {
		return config.Ref{}, "", err
	}
	ref, err = config.ParseRef(strings.Join(split[:parts-1], "/"))
	if err == nil && ref.Kind != config.KindServer {
		err = errors.New("only a server has tools")
	}
	return ref, split[parts-1], err
}

// own lets this connection use the session without its key.
func (c *connection) own(folder string) {
	c.lock.Lock()
	defer c.lock.Unlock()
	c.owned[folder] = true
}

// named finds the session of the handle, for a caller that has its key or made it here.
func (c *connection) named(home store.Store, handle, key string) (string, session.Session, error) {
	if handle == "" {
		return "", session.Session{}, refused(codeBadRequest, `"handle" is missing`)
	}
	folder := session.Folder(home, handle)
	content, err := session.Load(folder)
	switch {
	case errors.Is(err, session.ErrUnknown):
		return "", session.Session{}, refused(codeUnknownSession, "no session has this handle")
	case err != nil:
		return "", session.Session{}, err
	}
	c.lock.Lock()
	owned := c.owned[folder]
	c.lock.Unlock()
	if key == "" && !owned || key != "" && !content.HasKey(key) {
		return "", session.Session{}, refused(codeWrongKey, "the key of this session is wrong or missing")
	}
	return folder, content, nil
}

// open is named for a session that must not have ended, and that no parent has ended. A child has the values of its
// parents.
func (c *connection) open(home store.Store, handle, key string) (string, session.Session, error) {
	folder, content, err := c.named(home, handle, key)
	if err != nil {
		return folder, content, err
	}
	over := content.Over(folder)
	if over == nil {
		content, over = session.Inherit(home, content)
	}
	if over != nil {
		return folder, content, refused(codeEndedSession, "the session or its parent ended or was not used for 30 days")
	}
	return folder, content, nil
}

func (c *connection) change(
	ctx context.Context, home store.Store, in sessionParams, given map[string]jsontext.Value,
) (any, error) {
	changed := changes(given)
	if len(changed) == 0 {
		return nil, refused(codeBadRequest, `"change" needs a value to change`)
	}
	folder, current, err := c.open(home, in.Handle, in.Key)
	if err != nil {
		return nil, err
	}
	if current.Parent != "" && slices.ContainsFunc(changed, func(key string) bool {
		return key != "session_id" && key != "off"
	}) {
		return nil, refused(codeBadRequest, `a child session can change only "session_id" and "off"`)
	}
	// What changed before is told first, and what this request changes is not told again.
	c.look()
	var answer answerOfSession
	// Under the lock, so that two changes at the same time cannot each drop the other, and an error writes nothing.
	err = session.Change(ctx, folder, func(content *session.Session) error {
		earlier, err := session.Inherit(home, *content)
		if err != nil {
			return err
		}
		before := refs(viewOf(earlier, earlier.Off))
		if err := in.apply(home, content); err != nil {
			return err
		}
		next, err := session.Inherit(home, *content)
		if err != nil {
			return err
		}
		covered, err := check(home, next)
		if err != nil {
			return err
		}
		loaded, err := session.Loaded(folder)
		if err != nil {
			return err
		}
		after := refs(covered.view)
		removed := slices.DeleteFunc(before, func(ref string) bool {
			return slices.Contains(after, ref) || !slices.Contains(loaded, ref)
		})
		answer = answerOfSession{Send: covered.send, Removed: &removed, Problems: covered.problems}
		return nil
	})
	if err != nil {
		return nil, err
	}
	session.Used(folder)
	if _, known := c.followed[folder]; known {
		c.follow(home, in.Handle, folder)
	}
	return answer, nil
}

// refs are the references of what a view has for an agent or a person.
func refs(view catalog.View) []string {
	entries, _ := server.Entries(view) // reason: check reports the same problems
	result := make([]string, len(entries))
	for i, entry := range entries {
		result[i] = entry.Ref
	}
	return result
}

func (c *connection) attach(home store.Store, in sessionParams) (any, error) {
	folder, content, err := c.open(home, in.Handle, in.Key)
	if err != nil {
		return nil, err
	}
	covered, err := check(home, content)
	if err != nil {
		return nil, err
	}
	c.own(folder)
	c.look()
	c.follow(home, in.Handle, folder)
	session.Used(folder)
	// An empty list, and not null, so that a host can read it without a second form.
	list := func(values []string) []string { return append([]string{}, values...) }
	return answerOfSession{
		stored: &stored{
			Directory: content.Directory, Role: content.Role, SessionID: content.ID, Client: content.Client,
			Profile: content.Profile, ClientHooks: content.ClientHooks, Events: list(content.Events),
			Tools: list(content.Tools), Person: content.Person, Commands: content.Commands, Helper: content.Helper,
			Off: list(content.Off), HookFailure: content.HookFailure, Agent: content.Agent, ReadOnly: content.ReadOnly,
			Sandbox: content.Sandbox, MaxGrants: content.MaxGrants,
		},
		Send: covered.send, Problems: covered.problems, Environment: map[string]string{session.Env: in.Handle},
	}, nil
}

// finish ends a session. One that has ended stays as it is.
func (c *connection) finish(ctx context.Context, home store.Store, in sessionParams) (any, error) {
	folder, _, err := c.named(home, in.Handle, in.Key)
	if err != nil {
		return nil, err
	}
	if err := session.End(ctx, folder); err != nil {
		return nil, err
	}
	delete(c.followed, folder)
	// The stored answers have texts of hooks.
	if err := os.RemoveAll(filepath.Join(folder, store.SessionCalls)); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}
