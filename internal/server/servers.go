package server

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/upstream"
)

const (
	kindTool   = "tool"
	kindServer = "server"

	// maxToolDescription and maxShownSchema keep the answer of search small.
	maxToolDescription = 500
	maxShownSchema     = 4 << 10
	schemasShown       = 5
	// loadedLine is the width of the line that load of a server has for each tool.
	loadedLine = 200
)

// savedTools are the tools of the saved list that the caller can know about. found is false without a list.
func savedTools(view catalog.View, server catalog.Server) (tools []*mcp.Tool, readOnly []string, found bool, err error) {
	list, found, err := upstream.Saved(view.Home, server)
	if err != nil || !found {
		return nil, nil, false, err
	}
	readOnly = marked(view, server, list.Tools)
	return visible(view, server, list.Tools, readOnly), readOnly, true, nil
}

// found is what search has of the tools and the servers. It contacts nothing.
type found struct {
	tools, servers, contents []match
	// schemas are the input schemas of the tools that are small enough to show, by tool name.
	schemas  map[string]json.RawMessage
	problems []string
}

func (f *found) problem(err error) {
	if err != nil {
		f.problems = append(f.problems, err.Error())
	}
}

// showSchemas gives the first tool matches their input schema.
func (f *found) showSchemas(matches []match) {
	shown := 0
	for i, next := range matches {
		if next.Kind != kindTool || shown == schemasShown {
			continue
		}
		shown++
		if schema, ok := f.schemas[next.Name]; ok {
			matches[i].InputSchema = schema
		}
	}
}

func searchServers(view catalog.View, kind string, contains func(texts ...string) bool) found {
	result := found{schemas: map[string]json.RawMessage{}}
	servers := offered(view)
	if len(servers) == 0 || kind != "" && !slices.Contains([]string{kindTool, kindServer, kindResource, kindPrompt}, kind) {
		return result
	}
	entries, err := storedEntries()
	result.problem(err)
	var byName, others []match
	for _, server := range servers {
		tools, readOnly, saved, err := savedTools(view, server)
		result.problem(err)
		contents, err := contentMatches(view, server, kind, contains)
		result.problem(err)
		result.contents = append(result.contents, contents...)
		if kind == "" || kind == kindTool {
			forms := formsIn(view, server, tools)
			for _, tool := range tools {
				next := result.toolMatch(server, tool, readOnly, forms)
				// A short form does not have the whole name of its tool.
				full := toolName(server, tool.Name)
				switch {
				case !contains(next.Name, full, next.Package, tool.Description):
				case contains(next.Name) || contains(full):
					byName = append(byName, next)
				default:
					others = append(others, next)
				}
			}
		}
		next := serverMatch(server, entries, len(tools), saved)
		if content, found, _ := savedContent(view, server); found && !content.Listed && next.Note == "" {
			next.Note = "load it to list its resources and prompts"
		}
		if (kind == "" || kind == kindServer) && contains(next.Name, next.Package, next.Description) {
			result.servers = append(result.servers, next)
		}
	}
	result.tools = append(byName, others...)
	return result
}

// formsIn are the forms of the tools for a caller with direct tools, and else nil.
func formsIn(view catalog.View, server catalog.Server, tools []*mcp.Tool) map[string]directForm {
	if !view.Direct {
		return nil
	}
	return directForms(server, tools)
}

// reach is how the caller gets a tool: its name, the tool of Beech that calls it, and why it has none. forms is nil
// for a caller without direct tools.
func reach(server catalog.Server, tool string, readOnly []string, forms map[string]directForm) (name, with, left string) {
	form, direct := forms[tool]
	switch {
	case !direct:
		return toolName(server, tool), callWith(server, tool, readOnly), ""
	case form.left != "":
		return form.name, "", form.left
	}
	return form.name, form.name, ""
}

// toolMatch keeps the schema aside, because only the first matches show it.
func (f *found) toolMatch(server catalog.Server, tool *mcp.Tool, readOnly []string, forms map[string]directForm) match {
	name, call, note := reach(server, tool.Name, readOnly, forms)
	if note != "" {
		note = "not a tool of Beech: " + note
	}
	schema, err := json.Marshal(tool.InputSchema)
	if err != nil {
		f.problem(fmt.Errorf("write the schema of %s: %w", name, err))
	} else if len(schema) <= maxShownSchema {
		f.schemas[name] = schema
	}
	return match{
		Name: name, Kind: kindTool, Description: catalog.Short(tool.Description, maxToolDescription),
		Package: server.PackageName(), CallWith: call, Note: note,
	}
}

// serverMatch says in its note what to do before its tools can be called. saved means that tools has a count.
func serverMatch(server catalog.Server, entries []secrets.Entry, tools int, saved bool) match {
	from := "of the package"
	if server.Own() {
		from = server.Of()
	}
	result := match{
		Name: server.Name, Kind: kindServer, Package: server.PackageName(),
		Description: fmt.Sprintf("MCP server %q %s", server.Declared, from),
	}
	if saved {
		result.Tools = &tools
	}
	if missing := upstream.Missing(server, entries); len(missing) > 0 {
		result.Note = upstream.MissingError(server, missing).Error()
	} else if !saved {
		result.Note = "load it to list its tools"
	}
	return result
}

// storedEntries says which values are stored. It needs no key.
func storedEntries() ([]secrets.Entry, error) {
	home, err := store.Open()
	if err != nil {
		return nil, err
	}
	return secrets.Open(home, "").Entries()
}

func oneServerOnly(in loadInput) error {
	if in.File != "" || in.Arguments != "" {
		return errors.New(`"file" and "arguments" are only for a skill, command or agent`)
	}
	return nil
}

// loadTool describes one tool, from the saved list and else from the server.
func (s *session) loadTool(ctx context.Context, view catalog.View, modes upstream.Modes, in loadInput) (
	string, error,
) {
	wanted, err := oneTarget(view, in.Name)
	if err != nil {
		return "", err
	}
	if err := oneServerOnly(in); err != nil {
		return "", err
	}
	server := wanted.server
	// reason: a list that cannot be read is written again by the connection
	tools, readOnly, saved, _ := savedTools(view, server)
	if !saved {
		if tools, readOnly, err = s.listed(ctx, view, server, modes); err != nil {
			return "", err
		}
	}
	forms := formsIn(view, server, tools)
	tool, err := one(view, server, asked(tools, forms, in.Name, wanted.tool), in.Name)
	if err != nil {
		return "", err
	}
	name, with, left := reach(server, tool.Name, readOnly, forms)
	call := fmt.Sprintf("Call it with %s: {\"tool\": %q, \"arguments\": {...}}", with, name)
	switch {
	case left != "":
		call = "It is not a tool of Beech: " + left + "."
	case view.Direct:
		call = "Call it by its name, with the arguments of its input schema."
	}
	var text strings.Builder
	fmt.Fprintf(&text, "Tool %s of the MCP server %q %s.\n%s\n", name, server.Name, server.Of(), call)
	for _, part := range []struct {
		title string
		value any
	}{{"Hints of the server", tool.Annotations}, {"Input schema", tool.InputSchema}, {"Output schema", tool.OutputSchema}} {
		// Not the first version, which would write "<" as a code.
		data, err := jsonv2.Marshal(part.value, jsonv2.Deterministic(true))
		if err != nil {
			return "", fmt.Errorf("write the %s of the tool: %w", strings.ToLower(part.title), err)
		}
		if string(data) != "null" {
			fmt.Fprintf(&text, "%s: %s\n", part.title, data)
		}
	}
	if tool.Description != "" {
		fmt.Fprintf(&text, "\n%s\n", tool.Description)
	}
	record(ctx, view, server.Ref()+"/"+tool.Name)
	return text.String(), nil
}

// asked is what pick finds. A name that search gives a direct tool wins over the other names of a tool.
func asked(tools []*mcp.Tool, forms map[string]directForm, given, tool string) []*mcp.Tool {
	if i := slices.IndexFunc(tools, func(t *mcp.Tool) bool { return forms[t.Name].name == given }); i >= 0 {
		return tools[i : i+1]
	}
	return pick(tools, tool)
}

// listed connects, and reads the tools that the caller can know about.
func (s *session) listed(ctx context.Context, view catalog.View, server catalog.Server, modes upstream.Modes) (
	tools []*mcp.Tool, readOnly []string, err error,
) {
	err = on(ctx, s.pool, view, server, modes, func(connection *upstream.Session) error {
		all, err := connection.List(ctx)
		if err != nil {
			return err
		}
		readOnly = marked(view, server, all)
		tools = visible(view, server, all, readOnly)
		if connection.HasContent() && readable(view, server) {
			// reason: the tools work without them, and a load of one says what is wrong
			_, _ = connection.Content(ctx, true)
		}
		return nil
	})
	return tools, readOnly, located(err, view)
}

// loadServer connects to the server, and names its tools.
func (s *session) loadServer(
	ctx context.Context, view catalog.View, server catalog.Server, modes upstream.Modes, in loadInput,
) (string, error) {
	if err := oneServerOnly(in); err != nil {
		return "", err
	}
	tools, readOnly, err := s.listed(ctx, view, server, modes)
	if err != nil {
		return "", err
	}
	var text strings.Builder
	next := "load a tool for its schema."
	if view.Direct {
		// A client fetches a changed list only a moment after this answer.
		next = "Call a tool by its name. If your client does not have it yet, call it once more. " +
			"load a tool for its schema."
	}
	fmt.Fprintf(&text, "MCP server %q %s: %s. %s\n", server.Name, server.Of(), catalog.Plural(len(tools), kindTool), next)
	forms := formsIn(view, server, tools)
	for _, tool := range tools {
		name, with, left := reach(server, tool.Name, readOnly, forms)
		switch {
		case left != "":
			name += " (not a tool of Beech: " + left + ")"
		case !view.Direct:
			name += " (" + with + ")"
		}
		fmt.Fprintf(&text, "- %s: %s\n", name, catalog.Short(tool.Description, loadedLine))
	}
	// reason: they were just saved, and the tools are the answer without them
	content, _, _ := savedContent(view, server)
	text.WriteString(contentNames(server, content))
	record(ctx, view, server.Ref())
	return text.String(), nil
}
