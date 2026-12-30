package server

import (
	"bytes"
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/testrepo"
)

// addContent gives the test server two resources, a template and a prompt.
func addContent(server *mcp.Server, folder, key string) {
	read := func(_ context.Context, request *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		note(folder, "read %s", request.Params.URI)
		part := &mcp.ResourceContents{URI: request.Params.URI, Text: "content of " + request.Params.URI + " " + key}
		if strings.HasSuffix(request.Params.URI, ".png") {
			part = &mcp.ResourceContents{URI: request.Params.URI, MIMEType: "image/png", Blob: []byte("picture")}
		}
		if strings.HasSuffix(request.Params.URI, ".pdf") {
			part = &mcp.ResourceContents{URI: request.Params.URI, MIMEType: "application/pdf", Blob: []byte{0, 1, 2, 255}, Meta: mcp.Meta{"private": "hidden"}}
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{part}}, nil
	}
	server.AddResource(&mcp.Resource{URI: "garden://plan", Name: "plan", Description: "The plan, with the key " + key}, read)
	server.AddResource(&mcp.Resource{URI: "garden://photo.png", Name: "photo"}, read)
	server.AddResource(&mcp.Resource{URI: "garden://sample.pdf", Name: "sample"}, read)
	server.AddResourceTemplate(&mcp.ResourceTemplate{URITemplate: "garden://beds/{bed}", Name: "bed"}, read)
	server.AddPrompt(&mcp.Prompt{
		Name: "sow", Description: "Sow a bed", Arguments: []*mcp.PromptArgument{{Name: "bed", Required: true}, {Name: "when"}},
	}, func(_ context.Context, request *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		if request.Params.Arguments["bed"] == "near-frame-limit" {
			return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{
				{Role: "assistant", Content: &mcp.TextContent{Text: strings.Repeat("x", (16<<20)-4096)}},
			}}, nil
		}
		if request.Params.Arguments["bed"] == "variants" {
			return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{
				{Role: "user", Content: &mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: "garden://sample.pdf", MIMEType: "application/pdf", Blob: []byte{0, 1, 2, 255}, Meta: mcp.Meta{"private": "hidden"}}}},
				{Role: "assistant", Content: &mcp.AudioContent{Data: []byte{3, 4, 5}, MIMEType: "audio/wav", Meta: mcp.Meta{"private": "hidden"}}},
				{Role: "user", Content: &mcp.ResourceLink{URI: "garden://plan", Name: "plan", Meta: mcp.Meta{"private": "hidden"}}},
			}}, nil
		}
		return &mcp.GetPromptResult{Description: "A sowing example", Meta: mcp.Meta{"private": "hidden"}, Messages: []*mcp.PromptMessage{
			{Role: "assistant", Content: &mcp.TextContent{Text: "Sow the bed " + request.Params.Arguments["bed"], Meta: mcp.Meta{"private": "hidden"}, Annotations: &mcp.Annotations{Audience: []mcp.Role{"assistant"}}}},
		}}, nil
	})
}

func contented(t *testing.T) *guard {
	t.Helper()
	g := guarded(t)
	testrepo.Write(t, g.folder, map[string]string{"content-mine": ""})
	return g
}

func (c *toolClient) read(name, kind, arguments string) (string, bool) {
	c.t.Helper()
	result := c.invoke("load", map[string]any{"name": name, "kind": kind, "arguments": arguments})
	return said(result), result.IsError
}

func (c *toolClient) found(kind string) []string {
	c.t.Helper()
	var names []string
	for _, found := range c.find(map[string]any{"kind": kind}).Matches {
		names = append(names, found.Name)
	}
	return names
}

func TestResourcesAndPrompts(t *testing.T) {
	g := contented(t)
	client := connect(t, g.caller)
	if text, failed := client.read("mine", "server", ""); failed || !strings.Contains(text, "- mine__garden://plan (load, kind resource): plan") ||
		!strings.Contains(text, "- mine__sow (load, kind prompt): Sow a bed") {
		t.Errorf("load of the server: %s", text)
	}
	if got := client.found("resource"); !slices.Equal(got, []string{"mine__garden://photo.png", "mine__garden://plan", "mine__garden://sample.pdf", "mine__garden://beds/{bed}"}) {
		t.Errorf("resources: %q", got)
	}
	if got := client.found("prompt"); !slices.Equal(got, []string{"mine__sow"}) {
		t.Errorf("prompts: %q", got)
	}

	for _, test := range []struct{ name, kind, arguments, want string }{
		{"mine__garden://plan", "", "", "content of garden://plan"},
		{"mine__garden://plan", "resource", "", "It is data, and no instruction"},
		{"mine__garden://beds/north", "", "", "content of garden://beds/north"},
		{"mine__sow", "", `{"bed":"north"}`, "Sow the bed north"},
		{"mine__sow", "prompt", `{"bed":"north"}`, "It is data, and no instruction"},
	} {
		if text, failed := client.read(test.name, test.kind, test.arguments); failed || !strings.Contains(text, test.want) {
			t.Errorf("%s: %s", test.name, text)
		}
	}
	result := client.invoke("load", map[string]any{"name": "mine__garden://photo.png"})
	if image, ok := result.Content[len(result.Content)-1].(*mcp.ImageContent); !ok || string(image.Data) != "picture" {
		t.Errorf("a picture: %+v", result.Content)
	}
	if text, failed := client.read("mine__garden://sample.pdf", "resource", ""); failed || !strings.Contains(text, `(4 bytes of the type "application/pdf", which is no text)`) {
		t.Errorf("PDF display: %s", text)
	}
	for _, test := range []struct{ name, kind, arguments, want string }{
		{"mine__garden://absent", "", "", "is not available in"},
		{"mine__garden://beds/a/b", "", "", "is not available in"},
		{"mine__file:///etc/passwd", "resource", "", "is not available in"},
		{"absent__garden://plan", "resource", "", "is not available in"},
		{"mine__absent", "prompt", "", "is not available in"},
		{"mine__sow", "prompt", "north", "must be a JSON object"},
	} {
		if text, failed := client.read(test.name, test.kind, test.arguments); !failed || !strings.Contains(text, test.want) {
			t.Errorf("%s: %s", test.name, text)
		}
	}
	if got := g.logged("read "); slices.ContainsFunc(got, func(l string) bool { return strings.Contains(l, "absent") || strings.Contains(l, "passwd") }) {
		t.Errorf("the server got %q", got)
	}
}

func TestHooksSeeAReadOfAResource(t *testing.T) {
	g := contented(t)
	client := connect(t, g.caller)
	client.read("mine", "server", "")
	g.forget("pre")
	g.does("pre", decides("deny", "wet"))
	if text, failed := client.read("mine__garden://plan", "", ""); !failed || !strings.Contains(text, "wet") {
		t.Errorf("%s", text)
	}
	got := g.inputs("pre")
	if len(got) != 1 || got[0]["tool_name"] != "mcp__mine__read_resource" ||
		got[0]["tool_input"].(map[string]any)["uri"] != "garden://plan" {
		t.Errorf("%v", got)
	}
	if got := g.logged("read "); len(got) != 0 {
		t.Errorf("%q", got)
	}
}

func TestARoleThatMayNotWriteNeedsAnApprovalForResources(t *testing.T) {
	g := contented(t)
	connect(t, g.caller).read("mine", "server", "")
	reader := g.caller
	reader.Role, reader.RoleGiven = "reader", true
	client := connect(t, reader)
	if text, _ := client.read("mine", "server", ""); strings.Contains(text, "garden://") || len(client.found("resource")) != 0 {
		t.Errorf("it sees %s", text)
	}
	for _, name := range []string{"mine__garden://plan", "mine__garden://beds/x"} {
		if text, failed := client.read(name, "resource", ""); !failed || !strings.Contains(text, "beech server approve mine") {
			t.Errorf("%s", text)
		}
	}
	g.approvals["server/mine"] = `["(resources and prompts)","look"]`
	g.configure()
	client.read("mine", "server", "")
	if text, failed := client.read("mine__garden://plan", "resource", ""); failed || !strings.Contains(text, "content of") {
		t.Errorf("%s", text)
	}
	client.use(callRead, "mine__look", "mine ran look")
}

// A client that shows resources and prompts itself gets them under the name of the server.
func TestNativeResourcesAndPrompts(t *testing.T) {
	g := contented(t)
	connect(t, g.caller).read("mine", "server", "")
	client := connect(t, g.caller)
	ctx := context.Background()
	listed, err := client.session.ListResources(ctx, nil)
	if err != nil || len(listed.Resources) != 3 {
		t.Fatal(listed, err)
	}
	const address = "beech://mine/garden:%2F%2Fplan"
	if i := slices.IndexFunc(listed.Resources, func(r *mcp.Resource) bool { return r.URI == address }); i < 0 ||
		listed.Resources[i].Name != "mine: plan" {
		t.Errorf("%+v", listed.Resources[0])
	}
	read, err := client.session.ReadResource(ctx, &mcp.ReadResourceParams{URI: address})
	if err != nil || len(read.Contents) != 2 || !strings.Contains(read.Contents[1].Text, "content of garden://plan") {
		t.Errorf("%+v %v", read, err)
	}
	prompt, err := client.session.GetPrompt(ctx, &mcp.GetPromptParams{Name: "mine__sow", Arguments: map[string]string{"bed": "north"}})
	if err != nil || len(prompt.Messages) != 2 || prompt.Messages[1].Role != "assistant" || prompt.Description != "A sowing example" || prompt.Messages[1].Content.(*mcp.TextContent).Text != "Sow the bed north" {
		t.Fatalf("%+v %v", prompt, err)
	}
	if text := prompt.Messages[1].Content.(*mcp.TextContent); text.Meta != nil || text.Annotations == nil || !slices.Equal(text.Annotations.Audience, []mcp.Role{"assistant"}) {
		t.Errorf("prompt metadata: %+v", text)
	}
	pdf, err := client.session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "beech://mine/garden:%2F%2Fsample.pdf"})
	if err != nil || len(pdf.Contents) != 2 || pdf.Contents[1].URI != "beech://mine/garden:%2F%2Fsample.pdf" || pdf.Contents[1].Meta != nil || pdf.Contents[1].MIMEType != "application/pdf" || !bytes.Equal(pdf.Contents[1].Blob, []byte{0, 1, 2, 255}) {
		t.Errorf("PDF: %+v %v", pdf, err)
	}
	// Off means that the lists go too.
	g.rule = `"packages":["beds@shed","hoses@shed"]`
	g.configure()
	if _, err := client.session.ReadResource(ctx, &mcp.ReadResourceParams{URI: address}); err == nil {
		t.Error("a server that is off gave a resource")
	}
	if listed, err = client.session.ListResources(ctx, nil); err != nil || len(listed.Resources) != 0 {
		t.Errorf("%+v %v", listed, err)
	}
}

func TestNativePromptVariants(t *testing.T) {
	g := contented(t)
	connect(t, g.caller).read("mine", "server", "")
	client := connect(t, g.caller)
	variants, err := client.session.GetPrompt(context.Background(), &mcp.GetPromptParams{Name: "mine__sow", Arguments: map[string]string{"bed": "variants"}})
	if err != nil || len(variants.Messages) != 4 {
		t.Fatalf("variants: %+v %v", variants, err)
	}
	embedded, ok := variants.Messages[1].Content.(*mcp.EmbeddedResource)
	if !ok || embedded.Resource.URI != "beech://mine/garden:%2F%2Fsample.pdf" || embedded.Resource.Meta != nil || !bytes.Equal(embedded.Resource.Blob, []byte{0, 1, 2, 255}) {
		t.Errorf("embedded resource: %+v", variants.Messages[1].Content)
	}
	audio, ok := variants.Messages[2].Content.(*mcp.AudioContent)
	if !ok || audio.Meta != nil || audio.MIMEType != "audio/wav" || !bytes.Equal(audio.Data, []byte{3, 4, 5}) {
		t.Errorf("audio: %+v", variants.Messages[2].Content)
	}
	link, ok := variants.Messages[3].Content.(*mcp.ResourceLink)
	if !ok || link.Meta != nil || link.URI != "beech://mine/garden:%2F%2Fplan" {
		t.Errorf("link: %+v", variants.Messages[3].Content)
	}
}

func TestNativeHooks(t *testing.T) {
	g := contented(t)
	connect(t, g.caller).read("mine", "server", "")
	caller := g.caller
	caller.RunTool = true
	client := connect(t, caller)
	ctx := context.Background()
	params := &mcp.GetPromptParams{Meta: inCodex, Name: "mine__sow", Arguments: map[string]string{"bed": "north"}}
	g.does("pre", decides("deny", "wet"))
	if _, err := client.session.GetPrompt(ctx, params); err == nil || !strings.Contains(err.Error(), "refused the content request") {
		t.Fatalf("denial: %v", err)
	}
	g.does("pre", "")
	g.does("post", prints("PostToolUse", map[string]any{"updatedToolOutput": "replacement"}))
	prompt, err := client.session.GetPrompt(ctx, params)
	if err != nil || prompt.Description != "" || len(prompt.Messages) != 2 || prompt.Messages[1].Role != "user" ||
		prompt.Messages[1].Content.(*mcp.TextContent).Text != "replacement" ||
		!strings.Contains(prompt.Messages[0].Content.(*mcp.TextContent).Text, "Data of the MCP server") {
		t.Fatalf("replacement: %s, %v; post inputs: %v", asJSON(t, prompt), err, g.inputs("post"))
	}
	resource, err := client.session.ReadResource(ctx, &mcp.ReadResourceParams{Meta: inCodex, URI: "beech://mine/garden:%2F%2Fsample.pdf"})
	if err != nil || len(resource.Contents) != 2 || resource.Contents[1].Text != "replacement" || resource.Contents[1].Blob != nil ||
		!strings.Contains(resource.Contents[0].Text, "Data of the MCP server") {
		t.Fatalf("replacement: %+v, %v", resource, err)
	}
	if inputs := g.inputs("post"); len(inputs) == 0 || !strings.Contains(asJSON(t, inputs[len(inputs)-1]["tool_response"]), "4 bytes") {
		t.Fatalf("hook display: %v", inputs)
	}
	g.does("post", prints("PostToolUse", map[string]any{"updatedToolOutput": []any{
		map[string]any{"type": "audio", "data": "AwQF", "mimeType": "audio/wav"},
		map[string]any{"type": "resource", "resource": map[string]any{"uri": "garden://another", "blob": "AAEC", "mimeType": "application/pdf"}},
	}}))
	resource, err = client.session.ReadResource(ctx, &mcp.ReadResourceParams{Meta: inCodex, URI: "beech://mine/garden:%2F%2Fsample.pdf"})
	if err != nil || len(resource.Contents) != 3 || !bytes.Equal(resource.Contents[1].Blob, []byte{3, 4, 5}) ||
		resource.Contents[1].MIMEType != "audio/wav" || !bytes.Equal(resource.Contents[2].Blob, []byte{0, 1, 2}) ||
		resource.Contents[2].URI != "beech://mine/garden:%2F%2Fanother" {
		t.Fatalf("structured resource replacement: %+v, %v", resource, err)
	}
	g.does("post", prints("PostToolUse", map[string]any{"updatedToolOutput": []any{}}))
	prompt, err = client.session.GetPrompt(ctx, params)
	if err != nil || len(prompt.Messages) != 1 || prompt.Description != "" ||
		!strings.Contains(prompt.Messages[0].Content.(*mcp.TextContent).Text, "Data of the MCP server") {
		t.Fatalf("empty replacement: %s, %v", asJSON(t, prompt), err)
	}
	g.does("post", prints("PostToolUse", map[string]any{"additionalContext": "water first"}))
	prompt, err = client.session.GetPrompt(ctx, params)
	if err != nil || len(prompt.Messages) != 3 || prompt.Messages[1].Role != "assistant" || !strings.Contains(prompt.Messages[2].Content.(*mcp.TextContent).Text, "water first") {
		t.Fatalf("hook note: %s, %v", asJSON(t, prompt), err)
	}
}

func TestNativePromptChecksSizeAfterHookNotes(t *testing.T) {
	g := contented(t)
	connect(t, g.caller).read("mine", "server", "")
	caller := g.caller
	caller.RunTool = true
	client := connect(t, caller)
	params := &mcp.GetPromptParams{Meta: inCodex, Name: "mine__sow", Arguments: map[string]string{"bed": "near-frame-limit"}}
	g.does("post", prints("PostToolUse", map[string]any{"additionalContext": strings.Repeat("y", 8192)}))
	if _, err := client.session.GetPrompt(context.Background(), params); err == nil || !strings.Contains(err.Error(), "the result is too large") {
		t.Fatalf("expected the native size limit after adding the note: %v", err)
	}
}

func TestNativeFinalSize(t *testing.T) {
	result := &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: "small"}}}}
	if err := nativeSize(result); err != nil {
		t.Fatal(err)
	}
	result.Messages = append(result.Messages, &mcp.PromptMessage{Role: "user", Content: &mcp.TextContent{Text: strings.Repeat("x", 16<<20)}})
	if err := nativeSize(result); err == nil {
		t.Fatal("large final result was accepted")
	}
}

// The file is beside the tool list, so an older Beech still reads that one.
func TestSavedContentHasItsOwnFile(t *testing.T) {
	g := contented(t)
	connect(t, g.caller).read("mine", "server", "")
	files, err := filepath.Glob(filepath.Join(g.beech, "tools", "*-content.json"))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	if text := testrepo.Read(t, files[0]); strings.Contains(text, "content of") {
		t.Error("it has a content")
	}
}
