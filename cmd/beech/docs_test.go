package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Other threads write these documents, so a link to them can lead nowhere for now.
var laterDocuments = []string{"docs/code-mode.md", "docs/dashboard.md"}

var (
	usageCommand = regexp.MustCompile(`(?m)^  beech ([a-z]+(?: [a-z]+)?)`)
	documentLink = regexp.MustCompile(`\]\(([^)#\s]*)(?:#[^)\s]*)?\)`)
)

// unnamed are the commands of the usage text that the documents do not name.
func unnamed(usageText, documents string) []string {
	var result []string
	for _, match := range usageCommand.FindAllStringSubmatch(usageText, -1) {
		command := "beech " + match[1]
		if !regexp.MustCompile(regexp.QuoteMeta(command)+`\b`).MatchString(documents) &&
			!slices.Contains(result, command) {
			result = append(result, command)
		}
	}
	return result
}

// deadLinks are the relative links of one document that lead to no file below root.
func deadLinks(root, document, text string) []string {
	var result []string
	for _, match := range documentLink.FindAllStringSubmatch(text, -1) {
		if match[1] == "" || strings.Contains(match[1], ":") {
			continue
		}
		target := filepath.Join(filepath.Dir(document), match[1])
		if _, err := os.Stat(filepath.Join(root, target)); err != nil && !slices.Contains(laterDocuments, target) {
			result = append(result, document+": "+match[1])
		}
	}
	return result
}

func TestDocuments(t *testing.T) {
	root := filepath.Join("..", "..")
	files, err := filepath.Glob(filepath.Join(root, "docs", "*.md"))
	if err != nil || len(files) == 0 {
		t.Fatalf("list the documents: %v, %d found", err, len(files))
	}
	var all strings.Builder
	for _, file := range append(files, filepath.Join(root, "README.md")) {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		document, err := filepath.Rel(root, file)
		if err != nil {
			t.Fatal(err)
		}
		for _, link := range deadLinks(root, document, string(data)) {
			t.Errorf("a link leads to no file: %s", link)
		}
		all.Write(data)
	}
	for _, command := range unnamed(usage, all.String()) {
		t.Errorf("no document names %q", command)
	}
}

func TestDocumentChecks(t *testing.T) {
	commands := "usage:\n  beech run <package>\n  beech role set <name>\n  beech role list\n"
	if got := unnamed(commands, "`beech run`, `beech role set` and `beech role list`"); len(got) != 0 {
		t.Errorf("named commands are reported: %q", got)
	}
	got := unnamed(commands, "`beech runtime list` and `beech role settings`")
	if want := []string{"beech run", "beech role set", "beech role list"}; !slices.Equal(got, want) {
		t.Errorf("unnamed = %q, want %q", got, want)
	}

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "there.md"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	text := "[a](there.md#part) [b](#part) [c](https://example.com) [d](docs/dashboard.md) [e](gone.md#part)"
	if got, want := deadLinks(root, "README.md", text), []string{"README.md: gone.md"}; !slices.Equal(got, want) {
		t.Errorf("deadLinks = %q, want %q", got, want)
	}
}
