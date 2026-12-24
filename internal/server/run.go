package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/launch"
)

const (
	defaultSeconds = 120
	maxSeconds     = 600

	runDescription = "Run a program of a package outside the sandbox of your shell, for example when it must write. " +
		"It starts only programs of that package: a name in its bin folder, a path to one of its executable files, " +
		"or node, python3, python, ruby, php, sh or bash with the path of one of its scripts."
)

type runInput struct {
	Package   string   `json:"package" jsonschema:"package name, or <package>@<marketplace>"`
	Command   []string `json:"command" jsonschema:"the program of the package, then its arguments"`
	Directory string   `json:"directory,omitempty" jsonschema:"working folder below the project directory"`
	Input     string   `json:"input,omitempty" jsonschema:"text for standard input"`
	Timeout   *int     `json:"timeout_seconds,omitempty" jsonschema:"time limit: 120 by default, from 1 to 600"`
}

type runOutput struct {
	ExitCode     int      `json:"exit_code" jsonschema:"-1 if the program did not end by itself"`
	Stdout       string   `json:"stdout"`
	Stderr       string   `json:"stderr"`
	Warnings     []string `json:"warnings,omitempty"`
	DroppedBytes int64    `json:"dropped_bytes,omitempty" jsonschema:"bytes of output that were cut"`
}

func (s *session) run(ctx context.Context, request *mcp.CallToolRequest, in runInput) (
	*mcp.CallToolResult, runOutput, error,
) {
	ctx, request, refused := s.answeredAsk(ctx, request)
	if refused != nil {
		return refused, runOutput{}, nil
	}
	view := catalog.Resolve(s.caller)
	limit, err := timeLimit(in.Timeout)
	if err != nil {
		return nil, runOutput{}, err
	}
	around := aroundShell(view, request, in.Command)
	around.of = in.Package
	var denied *mcp.CallToolResult
	found, err := launch.Run(ctx, s.ending, view, os.Environ(), launch.Call{
		Package: in.Package, Command: in.Command, Directory: in.Directory, Input: in.Input, Timeout: limit,
		Before: around.gate(ctx, &denied),
	})
	switch {
	case denied != nil:
		return denied, runOutput{}, nil
	case found == nil:
		return nil, runOutput{}, withProblems(err, view)
	}
	result, out, err := programResult(found, err)
	if err != nil {
		return nil, out, err
	}
	result = around.after(ctx, result, bashResponse(out))
	// The SDK writes the structured content again from out, so out must not have what a hook replaced.
	if around.replaced != nil {
		out = runOutput{ExitCode: out.ExitCode, Stdout: textOf(around.replaced)}
	}
	// Without an error or a text of a hook, the SDK makes the answer from the output.
	if !result.IsError && around.replaced == nil && len(around.notes) == 0 {
		return nil, out, nil
	}
	return result, out, nil
}

// timeLimit is the time that a call gives its program.
func timeLimit(given *int) (time.Duration, error) {
	seconds := defaultSeconds
	if given != nil {
		seconds = *given
	}
	if seconds < 1 || seconds > maxSeconds {
		return 0, fmt.Errorf("timeout_seconds is %d: use 1 to %d", seconds, maxSeconds)
	}
	return time.Duration(seconds) * time.Second, nil
}

// programResult is the answer for a program that was not refused: its output, also when it failed.
func programResult(found *launch.Result, failed error) (*mcp.CallToolResult, runOutput, error) {
	out := runOutput{
		ExitCode: found.ExitCode, Stdout: found.Stdout, Stderr: found.Stderr,
		Warnings: found.Warnings, DroppedBytes: found.Dropped,
	}
	// The SDK leaves the output out of a tool error, so it is set here.
	data, encodeErr := json.Marshal(out)
	if encodeErr != nil {
		return nil, runOutput{}, fmt.Errorf("encode the result: %w", encodeErr)
	}
	result := &mcp.CallToolResult{
		IsError: failed != nil || out.ExitCode != 0, StructuredContent: json.RawMessage(data),
	}
	if failed != nil {
		result.Content = append(result.Content, &mcp.TextContent{Text: failed.Error()})
	}
	result.Content = append(result.Content, &mcp.TextContent{Text: string(data)})
	return result, out, nil
}
