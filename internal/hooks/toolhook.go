package hooks

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"regexp"
	"strings"

	"github.com/valksor/beech/internal/catalog"
)

// ToolCall is the call of a tool that a hook of the type "mcp_tool" is.
type ToolCall struct {
	// View is that of the directory that turns the hook on. Its role and its session decide what the hook can call.
	View catalog.View
	Env  []string
	// Package is "<package>@<marketplace>", and Server the name in it.
	Package, Server, Tool string
	Arguments             jsontext.Value
	// Session is that of the client, and OwnProjectHooks as that of a ToolEvent.
	Session         string
	OwnProjectHooks bool
}

// Caller calls the tool and gives its text. The hooks of the call run too, but none that calls a tool itself, so that no
// hook can lead to itself.
type Caller func(ctx context.Context, call ToolCall) (string, error)

// eventPath is how the input of such a hook names a part of the event.
var eventPath = regexp.MustCompile(`\$\{([A-Za-z0-9_.-]+)\}`)

// call calls the tool of the hook and reads the answer.
func (r *runner) call(j job, input []byte) (answer, error) {
	h := j.hook
	if r.request.Call == nil {
		return answer{}, errors.New("a hook that calls a tool does not run around the call of another hook")
	}
	pkg := r.confined(h)
	// The server starts with the rules of one directory, so those of the other one must not ask for more.
	if own := h.view.Confine(h.view.ProgramPackage(h.Package)); pkg.Confined && !own.Confined {
		return answer{}, errors.New("a rule of the other directory of the event confines its package")
	}
	if err := r.programs(h, r.request.Env); err != nil {
		return answer{}, err
	}
	arguments, err := fillInput(h.Input, input)
	if err != nil {
		return answer{}, err
	}
	limit := timeout(r.event.name, h.Timeout)
	ctx, cancel := context.WithTimeout(r.ending, limit)
	defer cancel()
	text, err := r.request.Call(ctx, ToolCall{
		View: h.view, Env: r.request.Env, Package: h.Package, Server: h.Server, Tool: h.Tool, Arguments: arguments,
		Session: r.event.session, OwnProjectHooks: r.ownProjectHooks,
	})
	if ended := r.ended(ctx, limit); err != nil && ended != nil {
		return answer{}, ended
	}
	if err != nil {
		return answer{}, err
	}
	return r.said(j, text, !pkg.Confined || pkg.Grant.Decide)
}

// said reads the text of an answer that came without an exit code.
func (r *runner) said(j job, text string, decides bool) (answer, error) {
	text = strings.TrimSpace(text)
	if len(text) > responseLimit {
		return answer{}, errors.New("its answer is over the limit of 1 MB")
	}
	if text != "" && (!strings.HasPrefix(text, "{") || !strings.HasSuffix(text, "}")) {
		// A tool that also answers an agent can say anything. Only who counts on the hook needs a decision that can be read.
		if j.hook.URL != "" || r.strict(j.hook) {
			return answer{}, errOutput
		}
		return answer{}, nil
	}
	result, err := readAnswer(r.event.name, 0, text, "", true)
	if err == nil && !decides {
		err = undecided(&result)
	}
	return result, err
}

// fillInput puts the parts of the event into the texts of the declared input. A part that is not there is empty.
func fillInput(declared, event jsontext.Value) (jsontext.Value, error) {
	if declared == nil {
		return jsontext.Value("{}"), nil
	}
	var arguments, members map[string]any
	if json.Unmarshal(declared, &arguments) != nil || json.Unmarshal(event, &members, lenient) != nil {
		return nil, errors.New("its input cannot be read")
	}
	var failed error
	var fill func(value any) any
	fill = func(value any) any {
		switch value := value.(type) {
		case string:
			return eventPath.ReplaceAllStringFunc(value, func(found string) string {
				text, err := partOf(members, strings.Split(found[2:len(found)-1], "."))
				failed = errors.Join(failed, err)
				return text
			})
		case []any:
			for i := range value {
				value[i] = fill(value[i])
			}
		case map[string]any:
			for name := range value {
				value[name] = fill(value[name])
			}
		}
		return value
	}
	fill(arguments)
	if failed != nil {
		return nil, failed
	}
	return encode(arguments)
}

// partOf is the part of the event at the path: a text as it is, and anything else as JSON.
func partOf(value any, path []string) (string, error) {
	for _, name := range path {
		members, _ := value.(map[string]any)
		value = members[name]
	}
	switch value := value.(type) {
	case nil:
		return "", nil
	case string:
		return value, nil
	}
	text, err := encode(value)
	return string(text), err
}
