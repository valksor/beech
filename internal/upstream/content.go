package upstream

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yosida95/uritemplate/v3"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/store"
)

const (
	// ContentMark stands among the approved read-only tools of a server for its resources and prompts, so that a role
	// that may not write gets them. A name of a tool has no parentheses.
	ContentMark = "(resources and prompts)"
	// maxContent is how many resources, templates and prompts of a server count, each.
	maxContent = 1000
)

// Content is what a server has besides its tools.
type Content struct {
	Server string    `json:"server"`
	Source string    `json:"source"`
	Time   time.Time `json:"time"`
	// Declaration is the digest of the declaration that the content came from.
	Declaration string `json:"declaration"`
	// Listed is false for a server that has some, and that nobody asked for the list yet.
	Listed    bool                    `json:"listed"`
	Resources []*mcp.Resource         `json:"resources,omitzero"`
	Templates []*mcp.ResourceTemplate `json:"templates,omitzero"`
	Prompts   []*mcp.Prompt           `json:"prompts,omitzero"`
}

// HasResource reports whether the server listed the address, or a template that it fits.
func (c Content) HasResource(address string) bool {
	return slices.ContainsFunc(c.Resources, func(r *mcp.Resource) bool { return r.URI == address }) ||
		slices.ContainsFunc(c.Templates, func(t *mcp.ResourceTemplate) bool {
			template, err := uritemplate.New(t.URITemplate)
			return err == nil && template.Match(address) != nil
		})
}

// Prompt is the listed prompt with the name, or nil.
func (c Content) Prompt(name string) *mcp.Prompt {
	if i := slices.IndexFunc(c.Prompts, func(p *mcp.Prompt) bool { return p.Name == name }); i >= 0 {
		return c.Prompts[i]
	}
	return nil
}

// contentFile is beside the tool list of the server, so that both go together. An older Beech does not read it.
func contentFile(home string, server catalog.Server) string {
	return strings.TrimSuffix(listFile(home, server), ".json") + "-content.json"
}

// SavedContent returns the saved content of a server, if there is one of its declaration.
func SavedContent(home string, server catalog.Server) (Content, bool, error) {
	file := contentFile(home, server)
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return Content{}, false, nil
	}
	if err != nil {
		return Content{}, false, fmt.Errorf("read the saved content of a server: %w", err)
	}
	var content Content
	if err := store.DecodeJSON(file, data, &content); err != nil {
		return Content{}, false, err
	}
	return content, content.Declaration == server.Digest, nil
}

// HasContent reports whether the server says that it has resources or prompts.
func (s *Session) HasContent() bool {
	capabilities := s.client.InitializeResult().Capabilities
	return capabilities != nil && (capabilities.Resources != nil || capabilities.Prompts != nil)
}

func (s *Session) newContent() Content {
	return Content{
		Server: s.server.Ref(), Source: s.server.Source, Time: time.Now().UTC().Truncate(time.Second), Declaration: s.server.Digest,
	}
}

// noteContent keeps that the server has content, without a request, and forgets that of an earlier declaration.
func (s *Session) noteContent() error {
	saved, found, err := SavedContent(s.home, s.server)
	switch {
	case !s.HasContent():
		if err := os.Remove(contentFile(s.home, s.server)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove the old content of a server: %w", err)
		}
		return nil
	case err == nil && found && saved.Declaration == s.server.Digest:
		return nil
	}
	return s.saveContent(s.newContent())
}

func (s *Session) saveContent(content Content) error {
	file := contentFile(s.home, s.server)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return fmt.Errorf("make the folder of the tool lists: %w", err)
	}
	return store.WriteJSON(file, content)
}

// Content reads the lists of the server and saves them. Without fresh, a list that this connection read is enough.
func (s *Session) Content(ctx context.Context, fresh bool) (Content, error) {
	s.lock.Lock()
	kept := s.content
	s.lock.Unlock()
	if kept != nil && !fresh {
		return *kept, nil
	}
	content := s.newContent()
	content.Listed = true
	err := s.ask(ctx, func(ctx context.Context) (err error) {
		capabilities := s.client.InitializeResult().Capabilities
		if capabilities == nil {
			return nil
		}
		if capabilities.Resources != nil {
			if content.Resources, err = first(s.client.Resources(ctx, nil)); err != nil {
				return err
			}
			if content.Templates, err = first(s.client.ResourceTemplates(ctx, nil)); err != nil && !unknownMethod(err) {
				return err
			}
		}
		if capabilities.Prompts != nil {
			content.Prompts, err = first(s.client.Prompts(ctx, nil))
			return err
		}
		return nil
	})
	if err != nil {
		return Content{}, err
	}
	if content, err = redactIn(s, content); err != nil {
		return Content{}, err
	}
	s.lock.Lock()
	s.content = &content
	s.lock.Unlock()
	// reason: a list that cannot be saved is no error for the one who reads it
	_ = s.saveContent(content)
	return content, nil
}

// first are the first entries of a list.
func first[T any](list iter.Seq2[*T, error]) ([]*T, error) {
	var result []*T
	for entry, err := range list {
		if err != nil {
			return nil, err
		}
		if result = append(result, entry); len(result) == maxContent {
			break
		}
	}
	return result, nil
}

// ReadResource gives the content of the address. The caller has checked that the server listed it.
func (s *Session) ReadResource(ctx context.Context, address string) (*mcp.ReadResourceResult, error) {
	var result *mcp.ReadResourceResult
	err := s.ask(ctx, func(ctx context.Context) (err error) {
		result, err = s.client.ReadResource(ctx, &mcp.ReadResourceParams{URI: address})
		return err
	})
	switch {
	case err != nil:
		return nil, err
	case result.InputRequests != nil || result.RequestState != "":
		return nil, s.fail(Failed, "asked a question before it gives the resource, which Beech does not pass on")
	}
	clean := &mcp.ReadResourceResult{}
	for _, part := range result.Contents {
		part, err := s.CleanResource(part)
		if err != nil {
			return nil, err
		}
		clean.Contents = append(clean.Contents, part)
	}
	return clean, nil
}

// GetPrompt gives the messages of the prompt.
func (s *Session) GetPrompt(ctx context.Context, name string, arguments map[string]string) (*mcp.GetPromptResult, error) {
	var result *mcp.GetPromptResult
	err := s.ask(ctx, func(ctx context.Context) (err error) {
		result, err = s.client.GetPrompt(ctx, &mcp.GetPromptParams{Name: name, Arguments: arguments})
		return err
	})
	switch {
	case err != nil:
		return nil, err
	case result.InputRequests != nil || result.RequestState != "":
		return nil, s.fail(Failed, "asked a question before it gives the prompt, which Beech does not pass on")
	}
	clean := &mcp.GetPromptResult{Description: s.redact(result.Description)}
	for _, message := range result.Messages {
		if message == nil {
			return nil, s.fail(Failed, "gave an invalid prompt message")
		}
		if message.Role != "user" && message.Role != "assistant" || s.redact(string(message.Role)) != string(message.Role) {
			return nil, s.fail(Failed, "gave an invalid prompt role")
		}
		content, err := s.CleanContent(message.Content)
		if err != nil {
			return nil, err
		}
		clean.Messages = append(clean.Messages, &mcp.PromptMessage{Role: message.Role, Content: content})
	}
	return clean, nil
}

// CleanResource retains only protocol fields and checks decoded bytes for known secrets.
func (s *Session) CleanResource(part *mcp.ResourceContents) (*mcp.ResourceContents, error) {
	if part == nil {
		return nil, s.fail(Failed, "gave invalid resource content")
	}
	if err := s.checkBlob(part.Blob); err != nil {
		return nil, err
	}
	return &mcp.ResourceContents{URI: s.redact(part.URI), MIMEType: s.redact(part.MIMEType), Text: s.redact(part.Text), Blob: part.Blob}, nil
}

func (s *Session) checkBlob(data []byte) error {
	for _, secret := range s.secretTexts() {
		if bytes.Contains(data, []byte(secret)) {
			return s.fail(Failed, "gave binary content containing a credential")
		}
	}
	return nil
}

// CleanContent retains supported protocol fields and refuses uninspectable variants.
func (s *Session) CleanContent(content mcp.Content) (mcp.Content, error) {
	annotations := func(a *mcp.Annotations) *mcp.Annotations {
		if a == nil {
			return nil
		}
		copy := *a
		copy.LastModified = s.redact(copy.LastModified)
		copy.Audience = append([]mcp.Role(nil), copy.Audience...)
		for i, role := range copy.Audience {
			copy.Audience[i] = mcp.Role(s.redact(string(role)))
		}
		return &copy
	}
	switch c := content.(type) {
	case *mcp.TextContent:
		if c != nil {
			return &mcp.TextContent{Text: s.redact(c.Text), Annotations: annotations(c.Annotations)}, nil
		}
	case *mcp.ImageContent:
		if c != nil {
			if err := s.checkBlob(c.Data); err != nil {
				return nil, err
			}
			return &mcp.ImageContent{Data: c.Data, MIMEType: s.redact(c.MIMEType), Annotations: annotations(c.Annotations)}, nil
		}
	case *mcp.AudioContent:
		if c != nil {
			if err := s.checkBlob(c.Data); err != nil {
				return nil, err
			}
			return &mcp.AudioContent{Data: c.Data, MIMEType: s.redact(c.MIMEType), Annotations: annotations(c.Annotations)}, nil
		}
	case *mcp.EmbeddedResource:
		if c != nil {
			part, err := s.CleanResource(c.Resource)
			if err != nil {
				return nil, err
			}
			return &mcp.EmbeddedResource{Resource: part, Annotations: annotations(c.Annotations)}, nil
		}
	case *mcp.ResourceLink:
		if c != nil {
			return &mcp.ResourceLink{URI: s.redact(c.URI), Name: s.redact(c.Name), Title: s.redact(c.Title), Description: s.redact(c.Description), MIMEType: s.redact(c.MIMEType), Size: c.Size, Annotations: annotations(c.Annotations)}, nil
		}
	}
	return nil, s.fail(Failed, "gave unsupported content")
}

// ask makes a request that changes nothing, within the time of a call and until the connection ends.
func (s *Session) ask(ctx context.Context, request func(context.Context) error) error {
	limit := s.server.Definition.ToolTimeout
	if limit <= 0 {
		limit = s.startupLimit()
	}
	limited, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	defer context.AfterFunc(s.life, cancel)()
	seen := &probe{}
	if err := request(context.WithValue(limited, probeKey{}, seen)); err != nil {
		return s.lost(ctx, limited, limit, seen, err, true)
	}
	return nil
}

// redactIn takes the secrets out of each text of the value. It works on the encoded form, which has them all.
func redactIn[T any](s *Session, value T) (T, error) {
	var none, result T
	data, err := json.Marshal(value)
	if err != nil {
		return none, fmt.Errorf("encode what a server gave: %w", err)
	}
	clean := data
	for _, secret := range s.secretTexts() {
		quoted, err := json.Marshal(secret)
		if err != nil {
			return none, fmt.Errorf("encode a value: %w", err)
		}
		clean = bytes.ReplaceAll(clean, quoted[1:len(quoted)-1], []byte(redacted))
	}
	if bytes.Equal(clean, data) {
		return value, nil
	}
	if err := json.Unmarshal(clean, &result); err != nil {
		return none, fmt.Errorf("read what a server gave again: %w", err)
	}
	return result, nil
}

// unknownMethod is the answer of a server that has resources and no templates.
func unknownMethod(err error) bool {
	var wire *jsonrpc.Error
	return errors.As(err, &wire) && wire.Code == jsonrpc.CodeMethodNotFound
}
