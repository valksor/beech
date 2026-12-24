package upstream

import (
	"bytes"
	"cmp"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	redacted = "[redacted]"
	// minSecret keeps a short value, such as a zone number, from being taken out of each text.
	minSecret = 4
	// stderrShown is how much of standard error a person sees.
	stderrShown = 4 << 10
)

// secretTexts are what a server got and must not come back in a text of Beech, the longest first.
func (s *Session) secretTexts() []string {
	var found []string
	for _, value := range s.stored {
		found = append(found, value)
	}
	found = append(found, s.secretOptions...)
	if s.web != nil {
		found = append(found, s.web.printedTexts()...)
		if s.web.login != nil {
			found = append(found, s.web.login.secrets()...)
		}
	}
	found = slices.DeleteFunc(found, func(text string) bool { return len(text) < minSecret })
	slices.SortFunc(found, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	return found
}

func (s *Session) redact(text string) string {
	for _, secret := range s.secretTexts() {
		text = strings.ReplaceAll(text, secret, redacted)
	}
	return text
}

// redactTools takes the secrets out of each text of the tools. It works on the encoded form, which has them all.
func (s *Session) redactTools(tools []*mcp.Tool) ([]*mcp.Tool, error) {
	data, err := json.Marshal(tools)
	if err != nil {
		return nil, fmt.Errorf("encode the tools: %w", err)
	}
	clean := data
	for _, secret := range s.secretTexts() {
		quoted, err := json.Marshal(secret)
		if err != nil {
			return nil, fmt.Errorf("encode a value: %w", err)
		}
		clean = bytes.ReplaceAll(clean, quoted[1:len(quoted)-1], []byte(redacted))
	}
	if bytes.Equal(clean, data) {
		return tools, nil
	}
	var result []*mcp.Tool
	if err := json.Unmarshal(clean, &result); err != nil {
		return nil, fmt.Errorf("read the tools again: %w", err)
	}
	return result, nil
}

// lastPart is the end of standard error, from the start of a line where one is near.
func lastPart(text string) string {
	if len(text) <= stderrShown {
		return text
	}
	text = text[len(text)-stderrShown:]
	if _, after, found := strings.Cut(text, "\n"); found && after != "" {
		return after
	}
	return strings.ToValidUTF8(text, "")
}
