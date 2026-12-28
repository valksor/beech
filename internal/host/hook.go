package host

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"maps"
	"path/filepath"
	"slices"

	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/server"
	"github.com/valksor/beech/internal/store"
)

// hook runs the hooks of one event of the host.
func (c *connection) hook(ctx context.Context, params jsontext.Value) (any, error) {
	var given map[string]jsontext.Value
	if err := decode(params, &given); err != nil {
		return nil, err
	}
	var handle, key, event, directory string
	for name, into := range map[string]*string{"handle": &handle, "key": &key, "event": &event, "cwd": &directory} {
		if value, ok := given[name]; ok && json.Unmarshal(value, into) != nil {
			return nil, refused(codeBadRequest, "the param %q has a wrong type", name)
		}
	}
	fields := hooks.HostFields(event)
	switch {
	case event == "":
		return nil, refused(codeBadRequest, `"event" is missing`)
	case fields == nil:
		return nil, refused(codeUnknownEvent, "no host can send the event %q", event)
	}
	members, err := eventMembers(event, fields, given)
	if err != nil {
		return nil, err
	}
	home, err := store.Open()
	if err != nil {
		return nil, err
	}
	_, content, err := c.open(home, handle, key)
	if err != nil {
		return nil, err
	}
	switch {
	case directory == "":
		directory = content.Directory
	case !filepath.IsAbs(directory):
		return nil, refused(codeBadRequest, `"cwd" must be an absolute path`)
	}
	if event == "CwdChanged" {
		if members["new_cwd"], err = jsontext.AppendQuote(nil, directory); err != nil {
			return nil, refused(codeBadRequest, `"cwd" is not a valid text`)
		}
	}
	tools := server.NewHookTools()
	// reason: the hooks have answered, and a server that does not end well changes nothing
	defer func() { _ = tools.Close() }()
	answer, err := hooks.RunHost(ctx, hooks.HostEvent{
		Client: content.Client, Name: event, Directory: directory, Caller: caller(handle, content), Env: c.env,
		Clean: c.clean, Call: tools.Call, Members: members,
	})
	switch {
	case errors.Is(err, hooks.ErrToolShape):
		return nil, refused(codeToolShape, "%v", err)
	case err != nil:
		return nil, refused(codeInternal, "%s", c.clean(err.Error()))
	}
	return answer, nil
}

// eventMembers checks the fields of the event, and gives each its name of Claude Code.
func eventMembers(event string, fields map[string]string, given map[string]jsontext.Value) (
	map[string]jsontext.Value, error,
) {
	members := map[string]jsontext.Value{}
	truncated := false
	for _, name := range slices.Sorted(maps.Keys(given)) {
		value := given[name]
		field := fields[name]
		switch {
		case name == "handle" || name == "key" || name == "event" || name == "cwd":
			continue
		case name == "truncated" && fields["result"] != "":
			if json.Unmarshal(value, &truncated) != nil {
				return nil, refused(codeBadRequest, "the param %q has a wrong type", name)
			}
			continue
		case field == "":
			return nil, refused(codeBadRequest, "the event %s has no param %q", event, name)
		case value.Kind() == 'n':
			continue
		}
		switch kind := value.Kind(); {
		case name == "input" && kind != '{':
			return nil, refused(codeToolShape, `"input" must be an object`)
		case name == "continued" && kind != 't' && kind != 'f',
			name != "input" && name != "result" && name != "continued" && kind != '"':
			return nil, refused(codeBadRequest, "the param %q has a wrong type", name)
		}
		members[field] = value
	}
	if fields["tool"] != "" {
		var tool string
		if json.Unmarshal(members["tool_name"], &tool) != nil || tool == "" || members["tool_input"] == nil {
			return nil, refused(codeBadRequest, `the event %s needs "tool" and "input"`, event)
		}
	}
	switch result := members["tool_response"]; {
	case truncated && result != nil:
		return nil, refused(codeBadRequest, `give "result" or "truncated", not both`)
	case truncated:
		members["tool_response"], members["beech_truncated"] = jsontext.Value("{}"), jsontext.Value("true")
	case len(result) > resultLimit:
		return nil, refused(codeTooLarge, `"result" is longer than %d bytes: send "truncated": true`, resultLimit)
	}
	if fields["continued"] != "" && members["stop_hook_active"] == nil {
		members["stop_hook_active"] = jsontext.Value("false")
	}
	return members, nil
}
