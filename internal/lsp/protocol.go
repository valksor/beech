package lsp

import (
	"bufio"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// maxMessage keeps a server from filling the memory.
const maxMessage = 64 << 20

// maxHeader is how many lines the header of a message can have.
const maxHeader = 32

// The errors of the protocol that Beech uses.
const (
	noMethod        = -32601
	contentModified = -32801
	serverCancelled = -32802
)

// message is a request, an answer or a notification of JSON-RPC 2.0.
type message struct {
	Version string         `json:"jsonrpc"`
	ID      jsontext.Value `json:"id,omitzero"`
	Method  string         `json:"method,omitzero"`
	Params  jsontext.Value `json:"params,omitzero"`
	Result  jsontext.Value `json:"result,omitzero"`
	Error   *problem       `json:"error,omitzero"`
}

type problem struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
}

func (p *problem) Error() string { return fmt.Sprintf("%s (code %d)", p.Message, p.Code) }

// lenient reads what servers send: some give a text that is not valid, or a key twice.
var lenient = json.JoinOptions(jsontext.AllowInvalidUTF8(true), jsontext.AllowDuplicateNames(true))

func readMessage(from *bufio.Reader) (message, error) {
	length := -1
	for lines := 0; ; lines++ {
		// Only as long as the buffer, so that a server that sends no end of a line does not fill the memory.
		line, err := from.ReadSlice('\n')
		switch {
		case err != nil:
			return message{}, fmt.Errorf("read the header of a message: %w", err)
		case lines > maxHeader:
			return message{}, errors.New("the header of a message has no end")
		}
		text := strings.TrimSpace(string(line))
		if text == "" {
			break
		}
		if name, value, _ := strings.Cut(text, ":"); strings.EqualFold(name, "Content-Length") {
			if length, err = strconv.Atoi(strings.TrimSpace(value)); err != nil {
				length = -1
			}
		}
	}
	if length < 0 || length > maxMessage {
		return message{}, errors.New("a message has no valid Content-Length")
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(from, data); err != nil {
		return message{}, fmt.Errorf("read a message: %w", err)
	}
	var result message
	if err := json.Unmarshal(data, &result, lenient); err != nil {
		return message{}, fmt.Errorf("read a message: %w", err)
	}
	return result, nil
}

func writeMessage(to io.Writer, m message) error {
	m.Version = "2.0"
	data, err := json.Marshal(m, lenient)
	if err != nil {
		return fmt.Errorf("write a message: %w", err)
	}
	if _, err := to.Write(append(fmt.Appendf(nil, "Content-Length: %d\r\n\r\n", len(data)), data...)); err != nil {
		return fmt.Errorf("write a message: %w", err)
	}
	return nil
}

// position counts from 0, and Character in units of UTF-16.
type position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type span struct {
	Start position `json:"start"`
	End   position `json:"end"`
}

// location is a Location or a LocationLink.
type location struct {
	URI       string `json:"uri"`
	Range     span   `json:"range"`
	TargetURI string `json:"targetUri"`
	Target    span   `json:"targetSelectionRange"`
}

type diagnostic struct {
	Range    span           `json:"range"`
	Severity int            `json:"severity"`
	Code     jsontext.Value `json:"code"`
	Source   string         `json:"source"`
	Message  string         `json:"message"`
}

// symbol is a DocumentSymbol, a SymbolInformation or a WorkspaceSymbol.
type symbol struct {
	Name      string   `json:"name"`
	Detail    string   `json:"detail"`
	Kind      int      `json:"kind"`
	Container string   `json:"containerName"`
	Selection span     `json:"selectionRange"`
	Location  location `json:"location"`
	Children  []symbol `json:"children"`
}

// symbolKinds are the names of SymbolKind, from 1.
var symbolKinds = []string{
	"file", "module", "namespace", "package", "class", "method", "property", "field", "constructor", "enum", "interface",
	"function", "variable", "constant", "string", "number", "boolean", "array", "object", "key", "null", "enum member",
	"struct", "event", "operator", "type parameter",
}

// severities are the names of DiagnosticSeverity, from 1.
var severities = []string{"error", "warning", "information", "hint"}

// named is the name of a number of the protocol.
func named(names []string, number int, other string) string {
	if number < 1 || number > len(names) {
		return other
	}
	return names[number-1]
}
