package server

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/buildinfo"
	"github.com/valksor/beech/internal/catalog"
)

// Through is the tool of Beech that calls the named tool or program: call_read, or with write the one of its server.
func Through(view catalog.View, name string, write bool) (string, error) {
	if program, ok := view.Program(name); ok {
		if write {
			return "", fmt.Errorf("%s is a program that a person declared as read-only: run it with beech call", program.Tool())
		}
		return callRead, nil
	}
	found, err := oneTarget(view, name)
	switch {
	case err != nil:
		return "", withProblems(err, view)
	case !write:
		return callRead, nil
	case !view.Write:
		return "", withProblems(fmt.Errorf("the role %q may not write: %w", view.Role, view.Unavailable(name)), view)
	}
	return writePrefix + found.server.Name, nil
}

// Once calls one tool of Beech for a caller whose client can answer no question. It is the server and a client in one
// process, so the rules, roles, sessions and hooks are those of each other client. asked says that a question was
// declined.
func Once(ctx context.Context, caller catalog.Caller, tool string, arguments any) (
	result *mcp.CallToolResult, asked bool, err error,
) {
	fromClient, toServer := io.Pipe()
	fromServer, toClient := io.Pipe()
	done := make(chan error, 1)
	serving, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		ended := run(serving, caller, fromClient, toClient, false)
		// reason: a pipe never fails to close
		_, _ = toClient.Close(), fromClient.Close()
		done <- ended
	}()
	client := mcp.NewClient(&mcp.Implementation{Name: "beech", Version: buildinfo.Version}, &mcp.ClientOptions{
		ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			asked = true
			return &mcp.ElicitResult{Action: declined}, nil
		},
	})
	connected, err := client.Connect(ctx, &mcp.IOTransport{Reader: fromServer, Writer: toServer}, nil)
	if err == nil {
		result, err = connected.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: arguments})
		err = errors.Join(err, connected.Close())
	}
	// Each program that the server started ends before this returns.
	stop()
	if ended := <-done; ended != nil && !errors.Is(ended, context.Canceled) {
		err = errors.Join(err, ended)
	}
	return result, asked, err
}
