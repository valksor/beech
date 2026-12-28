package pkgformat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
)

// hookEvents are the events that Beech knows. The value says that a hook of the event can stop something.
var hookEvents = map[string]bool{
	"SessionStart": false, "SessionEnd": false, "UserPromptSubmit": true, "UserPromptExpansion": true,
	"PreToolUse": true, "PostToolUse": false, "PostToolUseFailure": false, "PermissionRequest": true, "Stop": true,
	"StopFailure": false, "SubagentStart": false, "SubagentStop": true, "PreCompact": true, "PostCompact": false,
	"PostModelSwitch": false, "Notification": false, "CwdChanged": false, "DirectoryAdded": false,
	"Setup": false, "InstructionsLoaded": false, "PermissionDenied": false, "Interrupt": false,
	"PostToolBatch": true, "TaskCreated": true, "TaskCompleted": true, "ConfigChange": true, "PreModelSwitch": true,
	"Elicitation": true, "ElicitationResult": true,
	// A block of it works by its documentation, but nobody recorded one, so no rule can count on it.
	"TeammateIdle": false,
}

// Events are the hook events that Beech knows.
func Events() []string { return slices.Sorted(maps.Keys(hookEvents)) }

// KnownEvent reports whether Beech knows the hook event.
func KnownEvent(event string) bool {
	_, ok := hookEvents[event]
	return ok
}

// CanStop reports whether a hook of the event can stop something, so that it can be required.
func CanStop(event string) bool { return hookEvents[event] }

// The types of hooks without a command: one sends its event to an address, and one calls a tool of an MCP server.
const (
	typeHTTP = "http"
	typeTool = "mcp_tool"
)

// Handler is one entry of an inner "hooks" list of a package, or one portable hook.
type Handler struct {
	Event, Matcher string
	// Type is that of the declaration, such as "command".
	Type string
	// File is what the command names, and Name is "<Event>:<File>". Two handlers can have one name.
	File, Name string
	If         string
	Command    string
	// Args is nil when the command is a command of a shell.
	Args []string
	// URL is where a hook of the type "http" sends its event, with Headers. Only Variables can have a value there.
	URL       string
	Headers   map[string]string
	Variables []string
	// Server and Tool are what a hook of the type "mcp_tool" calls, with Input. Server is a name in the same package.
	Server, Tool string
	Input        jsontext.Value
	// Shell is that of the declaration, such as "powershell".
	Shell string
	// Digest is that of the declaration.
	Digest string
	// Timeout is in seconds, and 0 without one.
	Timeout float64
	// Async is also true for "asyncRewake", and Block for "onFailure": "block".
	Async, Block bool
	// Item is the skill or command that has the hook in its front matter, as "<kind>/<name>". The hook runs only in a
	// session that loaded the item, and with Once only until it worked.
	Item string
	Once bool
	// Portable is a hook of the Agent Plugins format, and Codex one of a package in the Codex layout.
	Portable, Codex bool
	// Unsupported says why Beech cannot run it.
	Unsupported string
	// Waits means that a new approval of the same package changes if it runs. One that waits to run is Unsupported now.
	Waits bool
}

// Fits reports whether the last part of a reference names the handler: with the event or for all events.
func (h Handler) Fits(name string) bool { return name == h.Name || name == h.File }

// Handlers are the hooks of a package in the order of their declarations.
func Handlers(pkg Package) []Handler {
	var result []Handler
	for _, component := range pkg.Components {
		var found []Handler
		switch component.Kind {
		case "hook":
			if codex := pkg.Layout == layoutCodex; component.ofItem() != "" {
				found = itemHandlers(component, codex)
			} else {
				found = groupHandlers(component, codex)
			}
		case "portable-hook":
			found = []Handler{portableHandler(component)}
		}
		for _, handler := range found {
			if handler.Type == typeTool {
				handler = handler.ofPackage(pkg.Name)
			}
			if component.Replaced && handler.Item == "" {
				handler = handler.replaced(pkg.Approval)
			}
			result = append(result, handler.waits(pkg.Approval))
		}
	}
	return result
}

// groupHandlers reads one matcher group.
func groupHandlers(component Component, codex bool) []Handler {
	event := component.event()
	var group struct {
		Matcher string           `json:"matcher"`
		Hooks   []jsontext.Value `json:"hooks"`
	}
	if json.Unmarshal(component.Declaration, &group) != nil {
		broken := Handler{Event: event, Codex: codex, Unsupported: "its declaration cannot be read"}
		return []Handler{broken.named(component.Declaration, nil)}
	}
	var result []Handler
	for _, raw := range group.Hooks {
		result = append(result, handler(Handler{Event: event, Matcher: group.Matcher, Codex: codex}, raw))
	}
	return result
}

func handler(result Handler, raw jsontext.Value) Handler {
	var value struct {
		Type        string   `json:"type"`
		Command     string   `json:"command"`
		Args        []string `json:"args"`
		If          string   `json:"if"`
		Shell       string   `json:"shell"`
		Timeout     float64  `json:"timeout"`
		Async       bool     `json:"async"`
		AsyncRewake bool     `json:"asyncRewake"`
		OnFailure   string   `json:"onFailure"`
		Once        any      `json:"once"`
	}
	if json.Unmarshal(raw, &value) != nil {
		result.Unsupported = "its declaration cannot be read"
		return result.named(raw, nil)
	}
	result.Type, result.Shell = value.Type, value.Shell
	result.Command, result.Args, result.If, result.Timeout = value.Command, value.Args, value.If, value.Timeout
	result.Async, result.Block = value.Async || value.AsyncRewake, value.OnFailure == "block"
	result.Once = value.Once == true
	words := slices.Concat([]string{value.Command}, value.Args)
	if value.Args == nil {
		words = ShellWords(value.Command)
	}
	switch {
	case !KnownEvent(result.Event):
		result.Unsupported = fmt.Sprintf("the event %q is not known", result.Event)
	case value.Type == typeHTTP && !result.Codex:
		return result.request(raw)
	case value.Type == typeTool && !result.Codex:
		return result.toolCall(raw)
	case value.Type != "command":
		result.Unsupported = fmt.Sprintf("the type %q is not supported", value.Type)
	case value.Shell == "powershell":
		result.Unsupported = `"shell": "powershell" is not supported`
	case value.Command == "":
		result.Unsupported = "it has no command"
	// A shell would read a value as a part of the command.
	case value.Args == nil && strings.Contains(value.Command, "${user_config."):
		result.Unsupported = `"${user_config.*}" in a command of a shell is not supported: use "args"`
	}
	return result.named(raw, words)
}

// request reads a hook that sends its event to an address.
func (h Handler) request(raw jsontext.Value) Handler {
	var value struct {
		URL       string            `json:"url"`
		Headers   map[string]string `json:"headers"`
		Variables []string          `json:"allowedEnvVars"`
	}
	if json.Unmarshal(raw, &value) != nil {
		h.Unsupported = "its declaration cannot be read"
		return h.named(raw, nil)
	}
	h.URL, h.Headers, h.Variables = value.URL, value.Headers, value.Variables
	address, err := url.Parse(value.URL)
	if err != nil || address.Hostname() == "" || address.Scheme != "https" && address.Scheme != "http" {
		h.Unsupported = "its address is not one of HTTP"
		return h.named(raw, nil)
	}
	switch {
	case h.Event == "SessionStart" || h.Event == "Setup":
		h.Unsupported = "Claude Code runs no hook of this type at " + h.Event
	case h.Async:
		h.Unsupported = "only a hook with a command can be async"
	}
	h.File = address.Hostname()
	return h.named(raw, nil)
}

// toolCall reads a hook that calls a tool of an MCP server.
func (h Handler) toolCall(raw jsontext.Value) Handler {
	var value struct {
		Server string         `json:"server"`
		Tool   string         `json:"tool"`
		Input  jsontext.Value `json:"input"`
	}
	if json.Unmarshal(raw, &value) != nil || value.Input != nil && value.Input.Kind() != '{' {
		h.Unsupported = "its declaration cannot be read"
		return h.named(raw, nil)
	}
	h.Server, h.Tool, h.Input = value.Server, value.Tool, value.Input
	switch {
	case value.Server == "" || value.Tool == "":
		h.Unsupported = "it names no server or no tool"
	case h.Event == "Setup":
		h.Unsupported = "Claude Code runs no hook of this type at " + h.Event
	case h.Async:
		h.Unsupported = "only a hook with a command can be async"
	}
	h.File = value.Tool
	return h.named(raw, nil)
}

// ofPackage keeps a hook to the servers of its own package, whose name in Claude Code is "plugin:<package>:<server>".
func (h Handler) ofPackage(name string) Handler {
	server, own := strings.CutPrefix(h.Server, "plugin:"+name+":")
	switch {
	case h.Unsupported != "":
	case own && name != "" && server != "":
		h.Server = server
	default:
		h.Unsupported = fmt.Sprintf("its server %q is not one of the same package", h.Server)
	}
	return h
}

// Sends says what gets the event of a hook without a command: an address with variables, or a tool. It is empty for a
// hook with a command.
func (h Handler) Sends() string {
	if h.Tool != "" {
		return fmt.Sprintf("the tool %s of its MCP server %s", h.Tool, h.Server)
	}
	if h.URL == "" {
		return ""
	}
	text := "POST " + h.URL
	if len(h.Variables) > 0 {
		text += " with the values of " + strings.Join(slices.Sorted(slices.Values(h.Variables)), ", ")
	}
	return text
}

func portableHandler(component Component) Handler {
	result := Handler{Event: component.Name, Type: "command", Portable: true}
	var value struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	if json.Unmarshal(component.Declaration, &value) != nil {
		result.Unsupported = "its declaration cannot be read"
		return result.named(component.Declaration, nil)
	}
	result.Command, result.Args = value.Command, value.Args
	if result.Args == nil {
		result.Args = []string{}
	}
	return result.named(component.Declaration, slices.Concat([]string{value.Command}, value.Args))
}

var rootReference = regexp.MustCompile(`\$(?:\{(?:CLAUDE_)?PLUGIN_ROOT\}|(?:CLAUDE_)?PLUGIN_ROOT)/(.*)`)

// named takes the name from the first file of the package that a word of the command names.
func (h Handler) named(declaration jsontext.Value, words []string) Handler {
	for _, word := range words {
		rest, found := strings.CutPrefix(word, "./")
		if found = found && h.Portable; !found {
			match := rootReference.FindStringSubmatch(word)
			if found = match != nil; found {
				rest = match[1]
			}
		}
		// A folder is no file, so a later word can name one.
		if found && rest != "" && !strings.HasSuffix(rest, "/") {
			h.File = path.Base(rest)
			break
		}
	}
	sum := sha256.Sum256(declaration)
	h.Digest = hex.EncodeToString(sum[:])
	if !ValidName(h.File) {
		h.File = "command-" + h.Digest[:8]
	}
	h.Name = h.Event + ":" + h.File
	return h
}

// ShellWords splits a command of a shell into words without quotes. It is for names and for what a message says, so
// it is no full parser.
func ShellWords(command string) []string {
	var words []string
	var word strings.Builder
	quote, escaped := rune(0), false
	end := func() {
		if word.Len() > 0 {
			words = append(words, word.String())
			word.Reset()
		}
	}
	for _, c := range command {
		switch {
		case escaped:
			word.WriteRune(c)
			escaped = false
		case c == '\\' && quote != '\'':
			escaped = true
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
			word.WriteRune(c)
		case c == '"' || c == '\'':
			quote = c
		case strings.ContainsRune(" \t\n;|&<>()", c):
			end()
		default:
			word.WriteRune(c)
		}
	}
	end()
	return words
}
