package server

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/lsp"
)

const toolLSP = "lsp"

type lspInput struct {
	Action string `json:"action" jsonschema:"diagnostics, definition, references, hover or symbols"`
	File   string `json:"file" jsonschema:"a file in the project directory. It also chooses the language server"`
	Line   int    `json:"line,omitempty" jsonschema:"line of the place, from 1: for definition, references and hover"`
	Symbol string `json:"symbol,omitempty" jsonschema:"the name on that line"`
	Column int    `json:"column,omitempty" jsonschema:"instead of symbol: the column, from 1"`
	Query  string `json:"query,omitempty" jsonschema:"for symbols: find this name in the whole project, not only the symbols of the file"`
}

// claudeOperations are the names of the actions in the LSP tool of Claude Code, which the hooks of packages know.
// Claude Code has no operation for diagnostics.
var claudeOperations = map[string]string{
	lsp.Diagnostics: lsp.Diagnostics, lsp.Definition: "goToDefinition", lsp.References: "findReferences",
	lsp.Hover: "hover", lsp.Symbols: "documentSymbol",
}

// registerLSP lists the tool only when the caller gets a language server.
func (s *session) registerLSP(view catalog.View) {
	found := view.LanguageServers()
	var refs, texts []string
	confined := true
	for _, server := range found {
		refs = append(refs, server.Ref())
		confined = confined && server.Confined()
		texts = append(texts, server.Name+" ("+
			strings.Join(slices.Sorted(maps.Keys(server.Definition.Languages)), " ")+")")
	}
	s.languages.Keep(refs)
	description := ""
	if len(found) > 0 {
		// Without the sandbox a language server is a program as each other: it can run the build of the project.
		description = catalog.Short("Ask a language server about a file of the project: its problems, where a name is "+
			"defined or used, what it is, or the symbols. The first call starts the server. Servers: "+
			strings.Join(texts, ", ")+".", maxDescription)
	}
	listed := fmt.Sprint(confined, description)
	if listed == s.lspListed {
		return
	}
	s.lspListed = listed
	if description == "" {
		s.server.RemoveTools(toolLSP)
		return
	}
	mcp.AddTool(s.server, &mcp.Tool{
		Name: toolLSP, Description: description, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: confined},
	}, s.lsp)
}

func (s *session) lsp(ctx context.Context, request *mcp.CallToolRequest, in lspInput) (*mcp.CallToolResult, any, error) {
	ctx, request, refused := s.answeredAsk(ctx, request)
	if refused != nil {
		return refused, nil, nil
	}
	view := s.look()
	file, chosen, err := chooseLSP(view, in)
	if err != nil {
		return answered(view, nil, err), nil, nil
	}
	unconfined := func(server catalog.LanguageServer) bool { return !server.Confined() }
	if slices.ContainsFunc(chosen, unconfined) && !s.gotAsWrite(toolLSP) {
		s.lock.Lock()
		s.lspListed = "" // so that the client hears of the list again
		s.registerLSP(view)
		s.lock.Unlock()
		return answered(view, nil, staleMark(view, toolLSP)), nil, nil
	}
	operation := claudeOperations[in.Action]
	if in.Action == lsp.Symbols && in.Query != "" {
		operation = "workspaceSymbol"
	}
	var packages []string
	for _, server := range chosen {
		packages = append(packages, server.Package.Key)
	}
	around := aroundCall(view, request, "LSP", map[string]any{
		"operation": operation, "filePath": file.Path, "line": in.Line, "character": in.Column,
		"symbol": in.Symbol, "query": in.Query,
	})
	around.event.Fixed, around.of = true, strings.Join(slices.Compact(packages), ", ")
	if _, denied := around.before(ctx); denied != nil {
		return denied, nil, nil
	}
	query := lsp.Query{Action: in.Action, Line: in.Line, Column: in.Column, Symbol: in.Symbol, Name: in.Query}
	var texts []string
	var failed []error
	for _, server := range chosen {
		text, err := s.languages.Ask(ctx, view, server, file, query)
		if err != nil {
			failed = append(failed, err)
			continue
		}
		if len(chosen) > 1 {
			text = server.Name + ":\n" + text
		}
		texts = append(texts, text)
	}
	result := &mcp.CallToolResult{}
	switch {
	case len(texts) == 0:
		result.SetError(errors.Join(failed...))
	case len(failed) > 0 && in.Action == lsp.Diagnostics:
		// Each server finds other problems, so one that is missing counts.
		texts = append(texts, errors.Join(failed...).Error())
		fallthrough
	default:
		result.Content = []mcp.Content{&mcp.TextContent{Text: strings.Join(texts, "\n\n")}}
	}
	return around.after(ctx, result, strings.Join(texts, "\n\n")), nil, nil
}

// chooseLSP reads the file, and finds the servers for it.
func chooseLSP(view catalog.View, in lspInput) (lsp.File, []catalog.LanguageServer, error) {
	if claudeOperations[in.Action] == "" {
		return lsp.File{}, nil, fmt.Errorf("the action %q is unknown: use %s", in.Action,
			strings.Join(slices.Sorted(maps.Keys(claudeOperations)), ", "))
	}
	file, err := lsp.Open(view.Directory, in.File)
	if err != nil {
		return lsp.File{}, nil, err
	}
	chosen := slices.DeleteFunc(view.LanguageServers(), func(s catalog.LanguageServer) bool {
		return lsp.Extension(file.Path, s.Definition.Languages) == ""
	})
	if len(chosen) == 0 {
		return lsp.File{}, nil, fmt.Errorf("no language server is for files as %q", filepath.Base(file.Path))
	}
	return file, chosen, nil
}
