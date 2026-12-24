package server

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"os"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/launch"
)

const kindProgram = "program"

// programInput are the arguments of a declared program, as they are in run.
type programInput struct {
	Args      []string `json:"args"`
	Directory string   `json:"directory"`
	Timeout   *int     `json:"timeout_seconds"`
}

func programSchema(program catalog.Program) map[string]any {
	properties := map[string]any{
		"directory":       map[string]any{"type": "string", "description": "working folder below the project directory"},
		"timeout_seconds": map[string]any{"type": "integer", "description": "time limit: 120 by default, from 1 to 600"},
	}
	if program.Arguments {
		properties["args"] = map[string]any{
			"type": "array", "items": map[string]any{"type": "string"}, "description": "arguments behind the command",
		}
	}
	return map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
}

// programDescription is the one that the person gave, or else says what the program is.
func programDescription(program catalog.Program) string {
	if program.Description != "" {
		return program.Description
	}
	return "A program of the package " + program.Package + " that a person declared as read-only."
}

func offeredPrograms(view catalog.View) []catalog.Program {
	return slices.DeleteFunc(slices.Clone(view.Programs), func(p catalog.Program) bool { return !p.Offered() })
}

// runDeclared starts a declared program for a call of call_read or of its own tool.
func (s *session) runDeclared(
	ctx context.Context, view catalog.View, request *mcp.CallToolRequest, program catalog.Program,
	arguments json.RawMessage,
) *mcp.CallToolResult {
	var in programInput
	// Not the first version, which would accept a key in other letter case.
	if err := jsonv2.Unmarshal(arguments, &in, jsonv2.RejectUnknownMembers(true)); err != nil {
		return answered(view, nil, fmt.Errorf(`the arguments of %s are "args", "directory" and "timeout_seconds": %w`,
			program.Tool(), err))
	}
	limit, err := timeLimit(in.Timeout)
	if err != nil {
		return answered(view, nil, err)
	}
	around := aroundShell(view, request, slices.Concat(program.Command, in.Args))
	around.of = program.Package
	var denied *mcp.CallToolResult
	found, err := launch.RunDeclared(ctx, s.ending, view, os.Environ(), program, in.Args,
		launch.Call{Directory: in.Directory, Timeout: limit, Before: around.gate(ctx, &denied)})
	switch {
	case denied != nil:
		return denied
	case found == nil:
		return answered(view, nil, err)
	}
	record(ctx, view, program.Ref(program.Name))
	result, out, err := programResult(found, err)
	if err != nil {
		return answered(view, nil, err)
	}
	return around.after(ctx, result, bashResponse(out))
}

// programMatches are the declared programs that search finds.
func programMatches(view catalog.View, contains func(texts ...string) bool) []match {
	var byName, others []match
	for _, program := range offeredPrograms(view) {
		found := match{
			Name: program.Tool(), Kind: kindProgram, Description: catalog.Short(programDescription(program), maxToolDescription),
			Package: program.Package, CallWith: programCallWith(view, program), InputSchema: programSchema(program),
		}
		switch {
		case !contains(found.Name, found.Package, program.Description):
		case contains(found.Name):
			byName = append(byName, found)
		default:
			others = append(others, found)
		}
	}
	return append(byName, others...)
}

func programCallWith(view catalog.View, program catalog.Program) string {
	if view.Direct {
		return program.Tool()
	}
	return callRead
}

// loadProgram describes one declared program.
func loadProgram(ctx context.Context, view catalog.View, program catalog.Program, in loadInput) (string, error) {
	if err := oneServerOnly(in); err != nil {
		return "", err
	}
	call := fmt.Sprintf("Call it with %s: {\"tool\": %q, \"arguments\": {...}}", callRead, program.Tool())
	if view.Direct {
		call = "Call it by its name, with the arguments of its input schema."
	}
	schema, err := jsonv2.Marshal(programSchema(program), jsonv2.Deterministic(true))
	if err != nil {
		return "", fmt.Errorf("write the input schema of %s: %w", program.Tool(), err)
	}
	record(ctx, view, program.Ref(program.Name))
	return fmt.Sprintf("Program %s of the package %s, which a person declared as read-only.\n%s\nIt runs: %s\n"+
		"Input schema: %s\n\n%s\n",
		program.Tool(), program.Package, call, catalog.ShellLine(program.Command), schema, programDescription(program)), nil
}
