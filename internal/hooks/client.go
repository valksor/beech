package hooks

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/pkgformat"
)

// beechTools starts the names of the tools of "beech mcp", and of its prompts.
const beechTools = "mcp__beech__"

// lenient keeps an event that has bad UTF-8 readable, so that such a text cannot switch hooks off.
var lenient = jsontext.AllowInvalidUTF8(true)

// fields are the members of an event, as the client sent them.
type fields map[string]jsontext.Value

// text is the value of a member that is a string, or "".
func (f fields) text(name string) string {
	var result string
	if json.Unmarshal(f[name], &result, lenient) != nil {
		return ""
	}
	return result
}

func (f fields) flag(name string) bool { return string(f[name]) == "true" }

// with is a copy that has one member more, or another one.
func (f fields) with(name string, value any) (fields, error) {
	encoded, err := json.Marshal(value, lenient, json.Deterministic(true))
	if err != nil {
		return nil, fmt.Errorf("encode %q of the event: %w", name, err)
	}
	result := fields{}
	for key, kept := range f {
		result[key] = kept
	}
	result[name] = encoded
	return result, nil
}

// call is the event as a hook gets it. One patch of Codex or OpenCode gives a call for each file.
type call struct {
	fields fields
	// names are those that a matcher can give it. They are nil when the event has nothing to match.
	names []string
	// paths are of the files that the call reads or writes, and command is that of a shell.
	paths   []string
	command string
	patch   []operation
	// part is one file of a patch. A changed input of it cannot be written back.
	part bool
}

// event is one event of a client.
type event struct {
	name, session, directory string
	fields                   fields
	// calls are for hooks that know the form of Claude Code, and own for those that know that of the client.
	calls, own []call
	// unreadable is a patch that Beech cannot read, so that there are no calls for Claude-shaped hooks.
	unreadable bool
	// item is the command that a person started as a prompt of Beech.
	item *catalog.Item
}

// errInput never quotes the input.
var errInput = errors.New("the input is not a JSON object with a hook event")

func readEvent(client string, input []byte) (event, error) {
	result := event{fields: fields{}}
	if json.Unmarshal(input, &result.fields, lenient) != nil {
		return event{}, errInput
	}
	if client == OpenCode {
		var err error
		if result.fields, err = fromOpenCode(result.fields); err != nil {
			return event{}, err
		}
	}
	result.name, result.session = result.fields.text("hook_event_name"), result.fields.text("session_id")
	switch {
	case result.name == "":
		return event{}, errInput
	case !known(client, result.name):
		return event{}, fmt.Errorf("%s has no hook event %q that Beech knows", client, result.name)
	}
	result.directory = result.fields.text("cwd")
	return result, nil
}

// ofBeech reports whether the event is about a tool of "beech mcp", which runs the hooks of it itself.
func (e event) ofBeech() bool {
	if !toolEvent(e.name) || !strings.HasPrefix(e.fields.text("tool_name"), beechTools) {
		return false
	}
	var server struct {
		Source string `json:"source"`
	}
	// reason: without "mcp_server" the source stays empty, and the server is Beech
	_ = json.Unmarshal(e.fields["mcp_server"], &server, lenient)
	return server.Source != "project" && server.Source != "local"
}

// translate gives a hook the package's own name of a command that a person started as a prompt of Beech.
func (e *event) translate(view catalog.View) error {
	name, found := strings.CutPrefix(e.fields.text("command_name"), beechTools)
	if e.name != "UserPromptExpansion" || !found || e.fields.text("command_source") != "mcp" {
		return nil
	}
	items := view.Items
	i := slices.IndexFunc(items, func(item catalog.Item) bool { return item.Name == name && item.Invocable() })
	if i < 0 {
		return nil
	}
	e.item = &items[i]
	command := items[i].Package + ":" + items[i].Info.Name
	prompt := strings.TrimSpace("/" + command + " " + e.fields.text("command_args"))
	for _, set := range [][2]string{
		{"command_name", command}, {"expansion_type", "slash_command"}, {"command_source", "plugin"}, {"prompt", prompt},
	} {
		var err error
		if e.fields, err = e.fields.with(set[0], set[1]); err != nil {
			return err
		}
	}
	return nil
}

// split makes the calls of the event. One of Codex, and a patch of OpenCode, is mapped to the form of Claude Code.
func (e *event) split(client string) error {
	native := newCall(client, e.name, e.fields)
	e.calls, e.own = []call{native}, []call{native}
	tool := e.fields.text("tool_name")
	switch {
	case !patches(client) || !toolEvent(e.name):
		return nil
	case tool == "apply_patch":
		return e.splitPatch(native)
	case tool == "Bash" && client == Codex:
		var output string
		if e.name != "PostToolUse" || json.Unmarshal(e.fields["tool_response"], &output, lenient) != nil {
			return nil
		}
		mapped, err := e.fields.with("tool_response", map[string]any{
			"stdout": output, "stderr": "", "interrupted": false, "isImage": false,
		})
		if err != nil {
			return err
		}
		e.calls = []call{newCall(client, e.name, mapped)}
	}
	return nil
}

func (e *event) splitPatch(native call) error {
	operations, err := readPatch(native.command, e.directory)
	if err != nil {
		e.calls, e.unreadable = nil, true
		return nil
	}
	native.command, native.patch = "", operations
	for _, o := range operations {
		native.paths = append(native.paths, o.path)
		if o.to != "" {
			native.paths = append(native.paths, o.to)
		}
	}
	e.own, e.calls = []call{native}, nil
	add := func(tool, path string, input map[string]any) error {
		input["file_path"] = path
		mapped, err := e.fields.with("tool_input", input)
		if err != nil {
			return err
		}
		if mapped, err = mapped.with("tool_name", tool); err != nil {
			return err
		}
		names := []string{tool}
		if tool == "Edit" {
			names = []string{"Edit", "MultiEdit"}
		}
		e.calls = append(e.calls, call{fields: mapped, names: names, paths: []string{path}, part: true})
		return nil
	}
	for _, o := range operations {
		switch o.kind {
		case "add":
			err = add("Write", o.path, map[string]any{"content": o.content})
		default:
			err = add("Edit", o.path, map[string]any{"old_string": o.old, "new_string": o.new})
		}
		if err == nil && o.to != "" {
			err = add("Edit", o.to, map[string]any{"old_string": o.old, "new_string": o.new})
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// newCall reads of an event what a matcher and an "if" see.
func newCall(client, name string, event fields) call {
	result := call{fields: event}
	if !toolEvent(name) {
		field, matched := valueFields[name]
		switch {
		case name == "PreModelSwitch" || name == "PostModelSwitch":
			result.names = modelNames(event.text(field))
		case matched:
			result.names = []string{event.text(field)}
		}
		return result
	}
	result.names = toolNames(client, event.text("tool_name"))
	var input fields
	// reason: a tool can have an input that is no object, which then has no path and no command
	_ = json.Unmarshal(event["tool_input"], &input, lenient)
	result.command = input.text("command")
	for _, field := range []string{"file_path", "notebook_path", "path"} {
		if path := input.text(field); path != "" {
			result.paths = append(result.paths, path)
		}
	}
	return result
}

// known reports whether the client has the event and Beech knows it.
func known(client, name string) bool {
	if client == ClaudeCode {
		return pkgformat.KnownEvent(name)
	}
	return slices.Contains(Events(client), name)
}

// monitored is the call as a hook with a "Bash" matcher gets a command of the Monitor tool.
func (c call) monitored(event string) (call, bool) {
	if !beforeTool(event) || c.fields.text("tool_name") != "Monitor" {
		return c, false
	}
	renamed, err := c.fields.with("tool_name", "Bash")
	if err != nil {
		return c, false // reason: a string always encodes
	}
	c.fields, c.names = renamed, []string{"Bash"}
	return c, true
}
