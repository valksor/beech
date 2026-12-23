// Package server is the MCP server that a client starts.
package server

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/scope"
)

// Caller is what the client passed at start. A caller with an error gets nothing.
type Caller struct {
	Dir     string
	DirErr  error
	Role    string
	RoleErr error
}

type status struct {
	Directory     string `json:"directory" jsonschema:"project directory, with symlinks resolved"`
	MainDirectory string `json:"main_directory,omitempty" jsonschema:"the same directory in the main checkout, for a Git worktree"`
	Role          string `json:"role,omitempty"`
	Problem       string `json:"problem,omitempty" jsonschema:"why nothing is available"`
}

// New makes the server. It contacts nothing and reads no configuration, so startup always completes.
func New(caller Caller) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "beech", Version: "0"}, nil)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "status",
		Description: "Show the directory and the role that Beech uses for this session.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, status, error) {
		return nil, caller.status(), nil
	})
	return server
}

// status locates the directory again on each call, because a worktree can change during a session.
func (c Caller) status() status {
	result := status{Directory: c.Dir, Role: c.Role}
	err := errors.Join(c.DirErr, c.RoleErr)
	if c.DirErr == nil {
		location, locateErr := scope.Locate(c.Dir)
		if locateErr == nil {
			result.Directory, result.MainDirectory = location.Dir, location.MainDir
		}
		err = errors.Join(err, locateErr)
	}
	if err != nil {
		result.Problem = err.Error()
	}
	return result
}
