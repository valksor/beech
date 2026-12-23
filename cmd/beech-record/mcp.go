package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// lines records each complete line of a stream as one JSON value.
type lines struct {
	log     recorder
	kind    string
	partial []byte
}

func (l *lines) Write(p []byte) (int, error) {
	l.partial = append(l.partial, p...)
	for {
		line, rest, found := bytes.Cut(l.partial, []byte("\n"))
		if !found {
			return len(p), nil
		}
		l.partial = rest
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if err := l.log.add(l.kind, json.RawMessage(line)); err != nil {
			return 0, err
		}
	}
}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

type markArgs struct {
	Mark string `json:"mark" jsonschema:"text that comes back"`
}

func serveMCP(log recorder) error {
	if err := log.add("mcp-start", process()); err != nil {
		return err
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "beech-record", Version: "0"},
		&mcp.ServerOptions{Instructions: "Recorded server instructions."})
	read := &mcp.ToolAnnotations{ReadOnlyHint: true}
	hold := func(_ context.Context, _ *mcp.CallToolRequest, in markArgs) (*mcp.CallToolResult, any, error) {
		if err := log.add("call-start", in.Mark); err != nil {
			return nil, nil, err
		}
		time.Sleep(time.Second)
		return text("mark " + in.Mark), nil, log.add("call-end", in.Mark)
	}
	mcp.AddTool(server, &mcp.Tool{Name: "read_mark", Description: "Return a mark. Read only.", Annotations: read}, hold)
	// Claude Code hides MCP tools behind its own tool search, except tools with this mark.
	mcp.AddTool(server, &mcp.Tool{
		Name: "always", Description: "Return a mark. Always listed.", Annotations: read,
		Meta: mcp.Meta{"anthropic/alwaysLoad": true},
	}, hold)
	mcp.AddTool(server, &mcp.Tool{Name: "write_mark", Description: "Return a mark. Not marked as read only."}, hold)
	mcp.AddTool(server, &mcp.Tool{Name: "fail", Description: "Always fail.", Annotations: read},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			result := text("recorded failure")
			result.IsError = true
			return result, nil, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "ask", Description: "Ask the person a question.", Annotations: read},
		func(_ context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			// Protocol 2026-07-28 has no request from server to client: the client repeats the call with the answer.
			response, answered := req.Params.InputResponses["allow"]
			if !answered {
				return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"allow": &mcp.ElicitParams{
					Message:         "beech-record: allow this?",
					RequestedSchema: &jsonschema.Schema{Type: "object", Properties: map[string]*jsonschema.Schema{"yes": {Type: "boolean"}}},
				}}}, nil, log.add("question", "allow")
			}
			answer, ok := response.(*mcp.ElicitResult)
			if !ok {
				return nil, nil, fmt.Errorf("unexpected answer type %T", response)
			}
			return text("question answered: " + answer.Action), nil, log.add("answer", answer.Action)
		})
	server.AddPrompt(&mcp.Prompt{Name: "greet", Description: "A test prompt.", Arguments: []*mcp.PromptArgument{{Name: "who"}}},
		func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			if err := log.add("prompt", req.Params.Arguments); err != nil {
				return nil, err
			}
			return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: "Greet " + req.Params.Arguments["who"]}}}}, nil
		})
	transport := &mcp.IOTransport{
		Reader: io.NopCloser(io.TeeReader(os.Stdin, &lines{log: log, kind: "mcp-in"})),
		Writer: os.Stdout,
	}
	return server.Run(context.Background(), transport)
}
