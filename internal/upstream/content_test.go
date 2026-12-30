package upstream

import (
	"bytes"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCleanContent(t *testing.T) {
	s := &Session{stored: map[string]string{"key": "sample-credential"}}
	annotation := &mcp.Annotations{Audience: []mcp.Role{"assistant"}, LastModified: "sample-credential"}
	for _, test := range []struct {
		name   string
		input  mcp.Content
		refuse bool
	}{
		{"text", &mcp.TextContent{Text: "sample-credential", Meta: mcp.Meta{"private": "hidden"}, Annotations: annotation}, false},
		{"image", &mcp.ImageContent{Data: []byte("sample-credential"), MIMEType: "image/png"}, true},
		{"audio", &mcp.AudioContent{Data: []byte("sample-credential"), MIMEType: "audio/wav"}, true},
		{"embedded", &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "garden://x", Blob: []byte("sample-credential")}}, true},
		{"safe image", &mcp.ImageContent{Data: []byte{0, 1, 2}, MIMEType: "image/png"}, false},
		{"safe audio", &mcp.AudioContent{Data: []byte{0, 1, 2}, MIMEType: "audio/wav"}, false},
		{"safe embedded", &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "garden://x", Blob: []byte{0, 1, 2}}}, false},
		{"unsupported", &mcp.ToolUseContent{}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := s.CleanContent(test.input)
			if (err != nil) != test.refuse {
				t.Fatalf("got %v, %v", got, err)
			}
			if text, ok := got.(*mcp.TextContent); ok {
				if text.Text != "[redacted]" || text.Meta != nil || text.Annotations.LastModified != "[redacted]" || text.Annotations.Audience[0] != "assistant" {
					t.Fatalf("text: %+v", text)
				}
			}
		})
	}
	part, err := s.CleanResource(&mcp.ResourceContents{URI: "garden://x", MIMEType: "application/pdf", Blob: []byte{0, 1, 2, 255}, Meta: mcp.Meta{"private": "hidden"}})
	if err != nil || !bytes.Equal(part.Blob, []byte{0, 1, 2, 255}) || part.Meta != nil {
		t.Fatalf("resource: %+v, %v", part, err)
	}
	if _, err := s.CleanResource(&mcp.ResourceContents{Blob: []byte("sample-credential")}); err == nil || strings.Contains(err.Error(), "sample-credential") {
		t.Fatalf("binary error: %v", err)
	}
}
