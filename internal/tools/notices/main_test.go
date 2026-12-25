package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileIsUpToDate(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	want, err := generate(root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, file))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("%s is not up to date: run go run ./internal/tools/notices", file)
	}
}

func TestModuleNeedsALicense(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	write := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	modules := []module{{name: "example.org/beds", version: "v1.0.0", dir: dir, packages: []string{sub}}}
	write(filepath.Join(sub, "license.go"), "package sub")
	write(filepath.Join(dir, "NOTICE"), "a notice is no license")
	if _, err := render(modules); err == nil || !strings.Contains(err.Error(), "example.org/beds v1.0.0") {
		t.Errorf("without a license: %v", err)
	}
	write(filepath.Join(dir, "LICENSE.md"), "the top text\r\n")
	write(filepath.Join(sub, "COPYING"), "the text below\n")
	text, err := render(modules)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"## example.org/beds v1.0.0", "### LICENSE.md\n\n~~~~text\nthe top text\n~~~~", "### NOTICE",
		"### sub/COPYING\n\n~~~~text\nthe text below\n~~~~",
	} {
		if !strings.Contains(string(text), want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(string(text), "license.go") {
		t.Errorf("a source file is no license:\n%s", text)
	}
}
