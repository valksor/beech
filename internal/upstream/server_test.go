package upstream

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// marker makes the test binary act as a server.
const marker = "beech-test-server"

func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == marker {
		serve(os.Args[2], os.Args[3:])
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// serve is the program of a stdio server. The first further argument is a file for process numbers.
func serve(mode string, args []string) {
	note := func(pid int) {
		if len(args) == 0 {
			return
		}
		file, err := os.OpenFile(args[0], os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			_, err = fmt.Fprintln(file, pid)
			err = errors.Join(err, file.Close())
		}
		if err != nil {
			panic(err)
		}
	}
	note(os.Getpid())
	_, _ = fmt.Fprintln(os.Stderr, "the key is "+os.Getenv("GARDEN_KEY"))
	switch mode {
	case "exit":
		os.Exit(3)
	case "garbage":
		fmt.Println("this is not MCP")
		_, _ = io.Copy(io.Discard, os.Stdin)
	case "silent":
		_, _ = io.Copy(io.Discard, os.Stdin)
	case "stubborn":
		signal.Ignore(syscall.SIGTERM)
		time.Sleep(time.Minute) // a test that fails must not leave it for long
	case "child":
		child := exec.Command(os.Args[0], marker, "stubborn")
		child.Stdout, child.Stderr, child.Env = os.Stdout, os.Stderr, os.Environ()
		if err := child.Start(); err != nil {
			panic(err)
		}
		note(child.Process.Pid)
		serveMCP()
	default:
		serveMCP()
	}
}

func serveMCP() {
	// reason: the end of the input is the normal end
	_ = garden(os.Getenv("GARDEN_KEY")).Run(context.Background(), &mcp.StdioTransport{})
}

func text(value string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: value}}}
}

type report struct {
	Env []string `json:"env"`
	Cwd string   `json:"cwd"`
	PID int      `json:"pid"`
}

// garden is the MCP server of the tests. It gives one tool in each page, and repeats the key in a description.
func garden(key string) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "garden", Version: "1.2"}, &mcp.ServerOptions{PageSize: 1})
	object := map[string]any{"type": "object"}
	add := func(name, description string, readOnly bool, handler mcp.ToolHandler) {
		server.AddTool(&mcp.Tool{
			Name: name, Description: description, InputSchema: object,
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly},
		}, handler)
	}
	add("report", "Say where it runs", true, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		cwd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		data, err := json.Marshal(report{os.Environ(), cwd, os.Getpid()})
		return text(string(data)), err
	})
	add("dig", "Uses the key "+key, false, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return text("dug"), nil
	})
	add("die", "End the program", false, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		os.Exit(4)
		return nil, nil
	})
	add("slow", "Wait", false, func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	add("boom", "Fail", false, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return text("not reached"), nil
	})
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
			if call, ok := request.(*mcp.CallToolRequest); ok && call.Params.Name == "boom" {
				return nil, &jsonrpc.Error{Code: -32000, Message: "bad key " + key}
			}
			return next(ctx, method, request)
		}
	})
	return server
}

// pids reads the process numbers that a server noted.
func pids(t *testing.T, file string) []int {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var result []int
	for _, word := range splitLines(string(data)) {
		pid, err := strconv.Atoi(word)
		if err != nil {
			t.Fatal(err)
		}
		result = append(result, pid)
	}
	return result
}
