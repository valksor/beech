package upstream

import (
	"bytes"
	"encoding/json"
	"io"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// tap reads the progress before the SDK does, which can give a result before it has handled what came first.
type tap struct {
	io.ReadCloser
	// events means that the bytes are a stream of server-sent events, and else one message in each line.
	events     bool
	line, data []byte
	report     func(*mcp.ProgressNotificationParams)
}

func (t *tap) Read(p []byte) (int, error) {
	n, err := t.ReadCloser.Read(p)
	for chunk := p[:n]; ; {
		before, after, found := bytes.Cut(chunk, []byte("\n"))
		t.line = append(t.line, before...)
		if !found {
			return n, err
		}
		t.take(bytes.TrimSuffix(t.line, []byte("\r")))
		t.line = t.line[:0]
		chunk = after
	}
}

// take gets one whole line.
func (t *tap) take(line []byte) {
	if !t.events {
		t.message(line)
		return
	}
	if len(line) == 0 {
		t.message(t.data)
		t.data = t.data[:0]
		return
	}
	if data, found := bytes.CutPrefix(line, []byte("data:")); found {
		if len(t.data) > 0 {
			t.data = append(t.data, '\n')
		}
		t.data = append(t.data, bytes.TrimPrefix(data, []byte(" "))...)
	}
}

// message reports a progress message. The SDK reports what is not one, so no error is kept here.
func (t *tap) message(data []byte) {
	if !bytes.Contains(data, []byte("progressToken")) {
		return
	}
	var batch []json.RawMessage
	if json.Unmarshal(data, &batch) == nil {
		for _, one := range batch {
			t.message(one)
		}
		return
	}
	var sent struct {
		Method string                          `json:"method"`
		Params *mcp.ProgressNotificationParams `json:"params"`
	}
	if json.Unmarshal(data, &sent) == nil && sent.Method == "notifications/progress" && sent.Params != nil {
		t.report(sent.Params)
	}
}
