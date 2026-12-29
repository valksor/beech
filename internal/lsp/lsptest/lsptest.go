// Package lsptest is a language server for tests. A test binary runs it as its own program.
package lsptest

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Marker is the first argument of a test binary that is the server. The second one is its mode.
const Marker = "beech-test-lsp"

type server struct {
	mode string
	out  io.Writer
	log  *os.File
	text map[string]string
}

type message struct {
	ID     *json.RawMessage `json:"id,omitempty"`
	Method string           `json:"method,omitempty"`
	Params json.RawMessage  `json:"params,omitempty"`
	Result json.RawMessage  `json:"result,omitempty"`
	Error  any              `json:"error,omitempty"`
}

// Main serves and ends the process when the arguments ask for it. It writes each message that it got to the file in
// LSP_LOG. The mode is "pull" for diagnostics only when asked, "mute" for none, "silent" for no answer, "exit" for an
// end at the start, "crash" for one at a hover, "orphan" for one whose child keeps the output, "deaf" for one that reads
// nothing after its start, "flood" for output without an end, or "busy" for work that never ends.
func Main() {
	if len(os.Args) < 3 || os.Args[1] != Marker {
		return
	}
	s := &server{mode: os.Args[2], out: os.Stdout, text: map[string]string{}}
	fmt.Fprintln(os.Stderr, "the soil is "+os.Getenv("SOIL"))
	switch s.mode {
	case "exit":
		os.Exit(3)
	case "flood":
		for {
			if _, err := os.Stdout.Write(make([]byte, 64<<10)); err != nil {
				os.Exit(0)
			}
		}
	}
	if name := os.Getenv("LSP_LOG"); name != "" {
		file, err := os.OpenFile(name, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // reason: of the test
		if err != nil {
			panic(err)
		}
		s.log = file
	}
	in := bufio.NewReader(os.Stdin)
	for {
		data, err := read(in)
		if err != nil {
			os.Exit(0)
		}
		if s.log != nil {
			_, _ = fmt.Fprintf(s.log, "%s\n", data)
		}
		var m message
		if err := json.Unmarshal(data, &m); err != nil {
			panic(err)
		}
		if s.mode != "silent" {
			s.handle(m)
		}
	}
}

func read(in *bufio.Reader) ([]byte, error) {
	length := 0
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			return nil, err
		}
		if line = strings.TrimSpace(line); line == "" {
			data := make([]byte, length)
			_, err := io.ReadFull(in, data)
			return data, err
		}
		_, _ = fmt.Sscanf(line, "Content-Length: %d", &length)
	}
}

func (s *server) send(value map[string]any) {
	value["jsonrpc"] = "2.0"
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	_, _ = fmt.Fprintf(s.out, "Content-Type: x\r\nContent-Length: %d\r\n\r\n%s", len(data), data)
}

func span(line, character int) map[string]any {
	at := map[string]int{"line": line, "character": character}
	return map[string]any{"start": at, "end": at}
}

// weeds are the problems of a text: each line with "weed".
func (s *server) weeds(uri string) []any {
	found := []any{}
	for i, line := range strings.Split(s.text[uri], "\n") {
		if at := strings.Index(line, "weed"); at >= 0 {
			found = append(found, map[string]any{
				"range": span(i, at), "severity": 2, "source": "garden", "code": 7, "message": "a weed near " + os.Getenv("SOIL"),
			})
		}
	}
	return found
}

func (s *server) handle(m message) {
	var params struct {
		TextDocument struct {
			URI     string `json:"uri"`
			Version int    `json:"version"`
			Text    string `json:"text"`
		} `json:"textDocument"`
		ContentChanges []struct {
			Text string `json:"text"`
		} `json:"contentChanges"`
		Position struct {
			Line      int `json:"line"`
			Character int `json:"character"`
		} `json:"position"`
	}
	_ = json.Unmarshal(m.Params, &params) // reason: other messages have other parameters
	uri := params.TextDocument.URI
	reply := func(result any) { s.send(map[string]any{"id": m.ID, "result": result}) }
	publish := func() {
		if s.mode != "pull" && s.mode != "mute" {
			s.send(map[string]any{"method": "textDocument/publishDiagnostics", "params": map[string]any{
				"uri": uri, "version": params.TextDocument.Version, "diagnostics": s.weeds(uri),
			}})
		}
	}
	switch m.Method {
	case "initialize":
		capabilities := map[string]any{
			"definitionProvider": true, "referencesProvider": map[string]any{}, "hoverProvider": true,
			"documentSymbolProvider": true, "workspaceSymbolProvider": s.mode != "pull",
		}
		if s.mode == "pull" {
			capabilities["diagnosticProvider"] = map[string]any{"interFileDependencies": true}
		}
		reply(map[string]any{"capabilities": capabilities})
	case "initialized":
		if s.mode == "deaf" {
			time.Sleep(time.Minute) // a test that fails must not leave it for long
		}
		for i, method := range []string{"workspace/applyEdit", "workspace/workspaceFolders", "soil/unknown"} {
			s.send(map[string]any{"id": fmt.Sprint("s", i), "method": method, "params": map[string]any{}})
		}
		s.send(map[string]any{"id": "conf", "method": "workspace/configuration", "params": map[string]any{
			"items": []any{map[string]any{"section": "garden.water"}, map[string]any{"section": "none.such"}},
		}})
		if s.mode == "busy" {
			s.send(map[string]any{"method": "$/progress", "params": map[string]any{
				"token": 1, "value": map[string]any{"kind": "begin", "title": "reading"},
			}})
		}
	case "textDocument/didOpen":
		s.text[uri] = params.TextDocument.Text
		publish()
	case "textDocument/didChange":
		s.text[uri] = params.ContentChanges[0].Text
		publish()
	case "textDocument/diagnostic":
		reply(map[string]any{"kind": "full", "items": s.weeds(uri)})
	case "textDocument/definition":
		reply(map[string]any{"targetUri": uri, "targetRange": span(0, 0), "targetSelectionRange": span(0, 4)})
	case "textDocument/references":
		reply([]any{
			// Its path comes before that of each project, so that the order does not depend on the folder of the test.
			map[string]any{"uri": "file:///0lib/seeds%20old.gd", "range": span(8, 1)},
			map[string]any{"uri": uri, "range": span(1, 0)}, map[string]any{"uri": uri, "range": span(0, 4)},
			map[string]any{"uri": uri, "range": span(1, 0)},
		})
	case "textDocument/hover":
		if s.mode == "orphan" {
			child := exec.Command("sleep", "30")
			child.Stdout = os.Stdout
			if err := child.Start(); err != nil {
				panic(err)
			}
		}
		if s.mode == "crash" || s.mode == "orphan" {
			os.Exit(4)
		}
		reply(map[string]any{"contents": []any{
			map[string]any{"language": "garden", "value": fmt.Sprintf("at %d:%d", params.Position.Line, params.Position.Character)},
			"soil " + os.Getenv("SOIL"),
		}})
	case "textDocument/documentSymbol":
		reply([]any{map[string]any{
			"name": "bed", "kind": 5, "range": span(0, 0), "selectionRange": span(0, 4),
			"children": []any{map[string]any{"name": "row", "kind": 6, "detail": "()", "range": span(1, 0), "selectionRange": span(1, 2)}},
		}})
	case "workspace/symbol":
		found := []any{map[string]any{"name": "beds", "kind": 12, "location": map[string]any{
			"uri": "file:///lib/seeds.gd", "range": span(0, 0),
		}}}
		for known := range s.text {
			found = append(found, map[string]any{"name": "bed", "kind": 5, "containerName": "garden",
				"location": map[string]any{"uri": known, "range": span(0, 4)}})
		}
		reply(found)
	case "shutdown":
		reply(nil)
	case "exit":
		os.Exit(0)
	}
}
