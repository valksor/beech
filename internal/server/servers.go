package server

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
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
	return visible(view, list.Tools, readOnly), readOnly, true, nil
}

// found is what search has of the tools and the servers. It contacts nothing.
type found struct {
	tools, servers []match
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
	if len(servers) == 0 || kind != "" && kind != kindTool && kind != kindServer {
		return result
	}
	entries, err := storedEntries()
	result.problem(err)
	var byName, others []match
	for _, server := range servers {
		tools, readOnly, saved, err := savedTools(view, server)
		result.problem(err)
		if kind != kindServer {
			for _, tool := range tools {
				next := result.toolMatch(server, tool, readOnly)
				switch {
				case !contains(next.Name, next.Package, tool.Description):
				case contains(next.Name):
					byName = append(byName, next)
				default:
					others = append(others, next)
				}
			}
		}
		next := serverMatch(server, entries, len(tools), saved)
		if kind != kindTool && contains(next.Name, next.Package, next.Description) {
			result.servers = append(result.servers, next)
		}
	}
	result.tools = append(byName, others...)
	return result
}

// toolMatch keeps the schema aside, because only the first matches show it.
func (f *found) toolMatch(server catalog.Server, tool *mcp.Tool, readOnly []string) match {
	name := toolName(server, tool.Name)
	schema, err := json.Marshal(tool.InputSchema)
	if err != nil {
		f.problem(fmt.Errorf("write the schema of %s: %w", name, err))
	} else if len(schema) <= maxShownSchema {
		f.schemas[name] = schema
	}
	return match{
		Name: name, Kind: kindTool, Description: short(tool.Description, maxToolDescription),
		Package: server.PackageName(), CallWith: callWith(server, tool.Name, readOnly),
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
	tool, err := one(view, server, pick(tools, wanted.tool), in.Name)
	if err != nil {
		return "", err
	}
	name := toolName(server, tool.Name)
	var text strings.Builder
	fmt.Fprintf(&text, "Tool %s of the MCP server %q %s.\n", name, server.Name, server.Of())
	fmt.Fprintf(&text, "Call it with %s: {\"tool\": %q, \"arguments\": {...}}\n",
		callWith(server, tool.Name, readOnly), name)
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
	return text.String(), nil
}

// listed connects, and reads the tools that the caller can know about.
func (s *session) listed(ctx context.Context, view catalog.View, server catalog.Server, modes upstream.Modes) (
	tools []*mcp.Tool, readOnly []string, err error,
) {
	err = s.on(ctx, view, server, modes, func(connection *upstream.Session) error {
		all, err := connection.List(ctx)
		if err != nil {
			return err
		}
		readOnly = marked(view, server, all)
		tools = visible(view, all, readOnly)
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
	fmt.Fprintf(&text, "MCP server %q %s: %s. load a tool for its schema.\n",
		server.Name, server.Of(), plural(len(tools), kindTool))
	for _, tool := range tools {
		fmt.Fprintf(&text, "- %s (%s): %s\n", toolName(server, tool.Name),
			callWith(server, tool.Name, readOnly), short(tool.Description, loadedLine))
	}
	return text.String(), nil
}
