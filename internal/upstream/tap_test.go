package upstream

import (
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The progress is found however the bytes are split, and only in progress messages.
func TestTap(t *testing.T) {
	progress := func(message string) string {
		return `{"jsonrpc":"2.0","method":"notifications\/progress","params":{"progressToken":"a","progress":1,` +
			`"message":"` + message + `"}}`
	}
	other := `{"jsonrpc":"2.0","id":1,"result":{"progressToken":"a","method":"notifications/progress"}}`
	for name, test := range map[string]struct {
		events bool
		sent   string
	}{
		"lines": {false, progress("one") + "\n" + other + "\r\n[" + progress("two") + "," + other + "]\n"},
		"events": {true, "event: message\ndata: " + progress("one") + "\n\nid: 2\r\ndata:" + other + "\r\n\r\n" +
			"data: [" + progress("two") + ",\ndata: " + other + "]\n\n"},
	} {
		var got []string
		reader := &tap{
			ReadCloser: io.NopCloser(iotest.OneByteReader(strings.NewReader(test.sent))), events: test.events,
			report: func(p *mcp.ProgressNotificationParams) { got = append(got, p.Message) },
		}
		through, err := io.ReadAll(reader)
		if err != nil || string(through) != test.sent {
			t.Errorf("%s: the bytes changed: %v %q", name, err, through)
		}
		if !slices.Equal(got, []string{"one", "two"}) {
			t.Errorf("%s: %v", name, got)
		}
	}
}
