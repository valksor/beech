package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/scope"
)

type request struct {
	ID     any    `json:"id"`
	Method string `json:"method"`
	raw    json.RawMessage
}

// recorded returns the startup messages of the first MCP server start in a client recording.
func recorded(t *testing.T, file string) []request {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "clients", file))
	if err != nil {
		t.Fatal(err)
	}
	var requests []request
	seen := map[string]bool{}
	for line := range bytes.Lines(data) {
		var record struct {
			Kind  string          `json:"kind"`
			Value json.RawMessage `json:"value"`
		}
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatal(err)
		}
		if record.Kind != "mcp-in" {
			continue
		}
		next := request{raw: record.Value}
		if err := json.Unmarshal(record.Value, &next); err != nil {
			t.Fatal(err)
		}
		if next.Method == "tools/call" {
			break
		}
		seen[next.Method] = true
		requests = append(requests, next)
	}
	if !seen["server/discover"] || !seen["tools/list"] {
		t.Fatalf("%s has no complete startup: %v", file, seen)
	}
	return requests
}

type response struct {
	ID     any `json:"id"`
	Result struct {
		Tools             []mcp.Tool `json:"tools"`
		StructuredContent status     `json:"structuredContent"`
	} `json:"result"`
	Error json.RawMessage `json:"error"`
}

// serve starts the server and returns a function that sends one request and returns its response.
func serve(t *testing.T, caller Caller) func(raw []byte, id any) response {
	t.Helper()
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- New(caller).Run(context.Background(), &mcp.IOTransport{Reader: inRead, Writer: outWrite})
	}()
	t.Cleanup(func() {
		_ = inWrite.Close() // reason: a pipe never fails to close
		if err := <-done; err != nil {
			t.Errorf("server ended with an error: %v", err)
		}
	})
	out := bufio.NewScanner(outRead)
	return func(raw []byte, id any) response {
		t.Helper()
		if _, err := inWrite.Write(append(bytes.TrimSpace(raw), '\n')); err != nil {
			t.Fatal(err)
		}
		for out.Scan() {
			var got response
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.ID == id {
				return got
			}
		}
		t.Fatalf("no response for request %v: %v", id, out.Err())
		return response{}
	}
}

// Real client startups must complete for every caller, because a host may refuse the whole turn otherwise.
func TestRecordedStartup(t *testing.T) {
	callers := map[string]Caller{
		"valid":        {Dir: t.TempDir(), Role: "full"},
		"bad role":     {Dir: t.TempDir(), RoleErr: errors.New("bad role")},
		"no directory": {DirErr: errors.New("no directory"), Role: "full"},
	}
	for _, file := range []string{"claude-code-2.1.357.jsonl", "codex-0.180.0.jsonl"} {
		for name, caller := range callers {
			t.Run(file+"/"+name, func(t *testing.T) {
				send := serve(t, caller)
				for _, req := range recorded(t, file) {
					if req.Method == "subscriptions/listen" {
						continue // its response comes only when the client ends the subscription
					}
					got := send(req.raw, req.ID)
					if got.Error != nil {
						t.Fatalf("%s: %s", req.Method, got.Error)
					}
					if req.Method == "tools/list" && (len(got.Result.Tools) != 1 || !got.Result.Tools[0].Annotations.ReadOnlyHint) {
						t.Fatalf("unexpected tools: %+v", got.Result.Tools)
					}
				}
			})
		}
	}
}

func TestStatus(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	const call = `{"jsonrpc":"2.0","id":"s","method":"tools/call","params":{"name":"status","arguments":{},"_meta":{` +
		`"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"t","version":"0"},` +
		`"io.modelcontextprotocol/clientCapabilities":{}}}}`

	got := serve(t, Caller{Dir: link, Role: "full"})([]byte(call), "s").Result.StructuredContent
	if want := (status{Directory: dir, Role: "full"}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}

	_, roleErr := scope.Role(new(string), nil)
	got = serve(t, Caller{Dir: dir, RoleErr: roleErr})([]byte(call), "s").Result.StructuredContent
	if got.Role != "" || got.Problem != roleErr.Error() {
		t.Errorf("a bad role must be a problem: %+v", got)
	}

	send := serve(t, Caller{Dir: dir, Role: "full"})
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if got := send([]byte(call), "s").Result.StructuredContent; got.Problem == "" {
		t.Errorf("a removed directory must be a problem: %+v", got)
	}
}
