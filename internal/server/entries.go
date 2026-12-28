package server

import (
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
)

// Entry is one item, server, tool or program of the catalog that a host gets and that "beech show --json" prints.
type Entry struct {
	Ref         string `json:"ref"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	// Package is "<package>@<marketplace>", or nothing for what a person added.
	Package         string   `json:"package,omitempty"`
	Revision        string   `json:"revision,omitempty"`
	ArgumentHint    string   `json:"argument_hint,omitempty"`
	ArgumentNames   []string `json:"argument_names,omitempty"`
	AllowedTools    []string `json:"allowed_tools,omitempty"`
	DisallowedTools []string `json:"disallowed_tools,omitempty"`
	PersonOnly      *bool    `json:"person_only,omitempty"`
	Model           string   `json:"model,omitempty"`
	// Settings are what only the client can apply, and Skills those that an agent needs from its start.
	Settings map[string]string `json:"settings,omitempty"`
	Skills   []string          `json:"skills,omitempty"`
	// Server, ClaudeName, DirectName and ReadOnly are those of a tool of a server.
	Server      string `json:"server,omitempty"`
	ClaudeName  string `json:"claude_name,omitempty"`
	DirectName  string `json:"direct_name,omitempty"`
	ReadOnly    *bool  `json:"read_only,omitempty"`
	InputSchema any    `json:"input_schema,omitempty"`
	// ToolsListed is that of a server: false until its tools were listed once.
	ToolsListed *bool  `json:"tools_listed,omitempty"`
	Note        string `json:"note,omitempty"`
	// NeedsSandbox is what the grant of the package has above the maximum of the session, so it does not start.
	NeedsSandbox *config.Grant `json:"needs_sandbox,omitempty"`
}

// Entries lists what the caller gets, also the items that only a person may run. It contacts nothing, and it has no
// stored value. The problems are those of the saved tool lists and of the store.
func Entries(view catalog.View) (result []Entry, problems []string) {
	result = []Entry{}
	for _, item := range view.Items {
		if !item.Allowed {
			continue
		}
		key := item.PackageName()
		result = append(result, Entry{
			Ref: key + "/" + item.Info.Kind + "/" + item.Info.Name, Name: item.Name, Kind: item.Info.Kind,
			Description: item.Info.Description, Package: key, Revision: view.Revision(key),
			ArgumentHint: item.Info.ArgumentHint, ArgumentNames: item.Info.ArgumentNames,
			AllowedTools: item.Info.AllowedTools, DisallowedTools: item.Info.DisallowedTools,
			PersonOnly: &item.Info.PersonOnly, Model: item.Info.Model, Settings: item.Info.Settings, Skills: item.Info.Skills,
		})
	}
	tools, problems := serverList(view)
	result = append(result, tools...)
	for _, program := range offeredPrograms(view) {
		result = append(result, Entry{
			Ref: program.Ref(program.Name), Name: program.Tool(), Kind: kindProgram,
			Description: programDescription(program), Package: program.Package, Revision: view.Revision(program.Package),
			InputSchema: programSchema(program),
		})
	}
	markAbove(view, result)
	return result, problems
}

// serverList has the tools of the offered servers, and then the servers.
func serverList(view catalog.View) (result []Entry, problems []string) {
	servers := offered(view)
	if len(servers) == 0 {
		return nil, nil
	}
	var found found
	stored, err := storedEntries()
	found.problem(err)
	var listed []Entry
	for _, server := range servers {
		tools, readOnly, saved, err := savedTools(view, server)
		found.problem(err)
		result = append(result, toolList(view, server, tools, readOnly)...)
		match := serverMatch(server, stored, len(tools), saved)
		listed = append(listed, Entry{
			Ref: server.Ref(), Name: server.Name, Kind: kindServer, Description: match.Description,
			Package: server.PackageName(), Revision: view.Revision(server.PackageName()), ToolsListed: &saved,
			Note: match.Note,
		})
	}
	return append(result, listed...), found.problems
}

func toolList(view catalog.View, server catalog.Server, tools []*mcp.Tool, readOnly []string) []Entry {
	forms := directForms(server, tools)
	var result []Entry
	for _, tool := range tools {
		only := slices.Contains(readOnly, tool.Name)
		entry := Entry{
			Ref: server.Ref() + "/" + tool.Name, Name: toolName(server, tool.Name), Kind: kindTool,
			Description: tool.Description, Package: server.PackageName(), Revision: view.Revision(server.PackageName()),
			Server: server.Ref(), ClaudeName: server.ClaudePrefix() + catalog.ClaudeWord(tool.Name), ReadOnly: &only,
			InputSchema: tool.InputSchema,
		}
		if form := forms[tool.Name]; form.left == "" {
			entry.DirectName = form.name
		} else {
			entry.Note = "not a tool of Beech: " + form.left
		}
		result = append(result, entry)
	}
	return result
}
