// Package servers reads the declaration of an MCP server into one form. It starts and contacts nothing.
package servers

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/valksor/beech/internal/pkgformat"
)

// The transports of a server.
const (
	Stdio = "stdio"
	HTTP  = "http"
	SSE   = "sse"
)

// layoutOwn marks the declaration of a server that a person added. It is read as in the Claude layout.
const layoutOwn = "own"

// maxSeconds keeps a declared time limit inside what a duration holds.
const maxSeconds = 1e9

// Definition is one declared server. Its texts are as declared, until Fill returns a copy.
type Definition struct {
	Transport string
	Command   string
	Args      []string
	Env       map[string]string
	// Dir is the working folder.
	Dir     string
	URL     string
	Headers map[string]string
	// HeadersHelper is a command that prints more headers. It reads its variables itself.
	HeadersHelper string
	// The keys of Codex that name a variable without "${...}".
	EnvVariables    []string
	BearerVariable  string
	HeaderVariables map[string]string

	StartupTimeout, ToolTimeout time.Duration
	EnabledTools, DisabledTools []string

	// Variables are the names that a person stores a value for.
	Variables []string
	// Options are the userConfig keys that the declaration names.
	Options []string
	// Unread are the keys that Beech does not read.
	Unread []string
	// OAuth is what the declaration says about a login to the server.
	OAuth OAuth

	layout string
	// bundle is true for a server of an MCP bundle, and lists are what Spread gives it.
	bundle bool
	lists  map[string][]string
}

// packageName finds a name that only a package has a value for.
var packageName = regexp.MustCompile(`\b(CLAUDE_)?PLUGIN_(ROOT|DATA)\b`)

// ReadOwn reads the declaration of a server that a person added. It has no package folder, so it names none, and it
// has no folder that a relative path could start at.
func ReadOwn(component pkgformat.Component) (Definition, error) {
	fail := func(format string, args ...any) (Definition, error) {
		return Definition{}, fmt.Errorf("the MCP server %q: "+format, append([]any{component.Name}, args...)...)
	}
	if found := packageName.Find(component.Declaration); found != nil {
		return fail("%s is for packages, and a server that you added has no package folder", found)
	}
	d, err := Read(component, layoutOwn)
	switch {
	case err != nil:
		return Definition{}, err
	case !strings.Contains(d.Command, "${") && RelativeProgram(d.Command):
		return fail("the program %q is a relative path: give an absolute path, or a name that is looked up", d.Command)
	}
	// An unfilled folder stays as text, so only the project can stand for an absolute one.
	if _, err := d.workingDir(d.Dir, Folders{}); err != nil {
		return fail("%w", err)
	}
	return d, nil
}

// RelativeProgram reports a command that is a path, and not an absolute one.
func RelativeProgram(command string) bool {
	return strings.Contains(command, "/") && !filepath.IsAbs(command)
}

// Read turns the declaration of a component of the kind "mcp-server" into a definition.
func Read(component pkgformat.Component, layout string) (Definition, error) {
	d, err := read(component, layout)
	if err != nil {
		return Definition{}, fmt.Errorf("the MCP server %q: %w", component.Name, err)
	}
	return d, nil
}

func read(component pkgformat.Component, layout string) (Definition, error) {
	d := Definition{layout: layout, bundle: strings.HasPrefix(component.File, pkgformat.BundlesFolder+"/")}
	if component.Name == "" {
		return d, errors.New("it has no name")
	}
	if component.Waits {
		return d, errors.New("it is from an MCP bundle, which was not supported when you approved it: " +
			"run \"beech source update\"")
	}
	var keys map[string]jsontext.Value
	if err := json.Unmarshal(component.Declaration, &keys); err != nil || keys == nil {
		return d, errors.New("the declaration is not an object")
	}
	var err error
	if d.Transport, err = transport(keys); err != nil {
		return d, err
	}
	// Each key that is read leaves the map, so that the rest is what Beech does not read.
	var failed []error
	take := func(key string, target any) {
		raw, ok := keys[key]
		if !ok {
			return
		}
		delete(keys, key)
		if raw.Kind() == 'n' {
			failed = append(failed, fmt.Errorf("%q is null", key))
		} else if err := json.Unmarshal(raw, target); err != nil {
			failed = append(failed, fmt.Errorf("%q: %w", key, err))
		}
	}
	codex := layout != pkgformat.LayoutAgentPlugins
	var httpHeaders map[string]string
	if d.Transport == Stdio {
		take("command", &d.Command)
		take("args", &d.Args)
		take("env", &d.Env)
		take("cwd", &d.Dir)
		if codex {
			var names []variableName
			take("env_vars", &names)
			for _, name := range names {
				d.EnvVariables = append(d.EnvVariables, string(name))
			}
		}
		if d.Command == "" {
			failed = append(failed, errors.New(`"command" is empty`))
		}
	} else {
		take("url", &d.URL)
		take("headers", &d.Headers)
		if codex {
			take("headersHelper", &d.HeadersHelper)
			take("http_headers", &httpHeaders)
			take("bearer_token_env_var", &d.BearerVariable)
			take("env_http_headers", &d.HeaderVariables)
		}
		if d.URL == "" {
			failed = append(failed, errors.New(`"url" is empty`))
		}
	}
	var unread []string
	if codex && d.Transport != Stdio {
		var problems []error
		unread, problems = d.readOAuth(take)
		failed = append(failed, problems...)
	}
	if codex {
		var startup, tool *float64
		take("startup_timeout_sec", &startup)
		take("tool_timeout_sec", &tool)
		for _, limit := range []struct {
			key    string
			from   *float64
			target *time.Duration
		}{{"startup_timeout_sec", startup, &d.StartupTimeout}, {"tool_timeout_sec", tool, &d.ToolTimeout}} {
			switch {
			case limit.from == nil:
			case *limit.from <= 0 || *limit.from > maxSeconds:
				failed = append(failed, fmt.Errorf("%q is not a number of seconds above 0", limit.key))
			default:
				*limit.target = time.Duration(*limit.from * float64(time.Second))
			}
		}
		take("enabled_tools", &d.EnabledTools)
		take("disabled_tools", &d.DisabledTools)
	}
	d.Unread = slices.Sorted(slices.Values(append(slices.Collect(maps.Keys(keys)), unread...)))
	if len(failed) > 0 {
		return d, errors.Join(failed...)
	}
	if err := d.addHeaders(httpHeaders); err != nil {
		return d, err
	}

	seen, options := map[string]bool{}, map[string]bool{}
	d.substitute(func(name string) (string, bool) {
		if key, ok := OptionName(name); ok {
			options[key] = true
		} else if !fromBeech(name) {
			seen[name] = true
		}
		return "", false
	})
	d.Variables, d.Options = slices.Sorted(maps.Keys(seen)), slices.Sorted(maps.Keys(options))
	// A shell would read a value as a part of the command.
	if strings.Contains(d.HeadersHelper, "${user_config.") {
		return d, errors.New("\"headersHelper\" cannot use ${user_config.*}: read CLAUDE_PLUGIN_OPTION_<KEY> in it")
	}
	return d, nil
}

// transport reads "type", or finds the transport by "command" and "url". It removes "type".
func transport(keys map[string]jsontext.Value) (string, error) {
	_, command := keys["command"]
	_, url := keys["url"]
	raw, typed := keys["type"]
	delete(keys, "type")
	var kind string
	if typed {
		if err := json.Unmarshal(raw, &kind); err != nil {
			return "", fmt.Errorf("\"type\": %w", err)
		}
	}
	switch {
	case command && url:
		return "", errors.New(`it has both "command" and "url"`)
	case !typed && command, kind == Stdio && command:
		return Stdio, nil
	case !typed && url, (kind == HTTP || kind == "streamable-http") && url:
		return HTTP, nil
	case kind == SSE && url:
		return SSE, nil
	case !typed:
		return "", errors.New(`it has no "command" and no "url"`)
	case kind == Stdio:
		return "", errors.New(`the type "stdio" needs a "command"`)
	case kind == HTTP || kind == "streamable-http" || kind == SSE:
		return "", fmt.Errorf("the type %q needs a \"url\"", kind)
	}
	return "", fmt.Errorf("the type %q is not supported", kind)
}

// variableName is one entry of "env_vars": a text, or an object with "name".
type variableName string

// UnmarshalJSONFrom reads both forms.
func (v *variableName) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	raw, err := decoder.ReadValue()
	if err != nil {
		return err
	}
	var name string
	if raw.Kind() == '{' {
		var object struct {
			Name string `json:"name"`
		}
		err = json.Unmarshal(raw, &object)
		name = object.Name
	} else {
		err = json.Unmarshal(raw, &name)
	}
	if err == nil && name == "" {
		err = errors.New("a variable has no name")
	}
	*v = variableName(name)
	return err
}

// addHeaders merges "http_headers", and refuses a header that two keys set.
func (d *Definition) addHeaders(more map[string]string) error {
	names := slices.Collect(maps.Keys(d.Headers))
	names = slices.AppendSeq(names, maps.Keys(more))
	names = slices.AppendSeq(names, maps.Keys(d.HeaderVariables))
	if d.BearerVariable != "" {
		names = append(names, "Authorization")
	}
	slices.Sort(names)
	seen := map[string]bool{}
	for _, name := range names {
		if seen[strings.ToLower(name)] {
			return fmt.Errorf("the header %q is set twice", name)
		}
		seen[strings.ToLower(name)] = true
	}
	if len(more) > 0 {
		if d.Headers == nil {
			d.Headers = map[string]string{}
		}
		maps.Copy(d.Headers, more)
	}
	return nil
}

// ReadsUndeclared reports whether the server can read a variable that the definition does not name.
func (d Definition) ReadsUndeclared() bool { return d.Transport == Stdio || d.HeadersHelper != "" }
