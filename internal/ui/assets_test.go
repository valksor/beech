package ui

import (
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// pageFiles are the embedded files of the page, by their names.
func pageFiles(t *testing.T) map[string]string {
	t.Helper()
	names, err := fs.ReadDir(assets, "assets")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, entry := range names {
		data, err := fs.ReadFile(assets, "assets/"+entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		files[entry.Name()] = string(data)
	}
	return files
}

func TestThePageIsEmbeddedAndServed(t *testing.T) {
	s := serve(t)
	p := &page{s: s, client: &http.Client{}}
	kinds := map[string]string{".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml"}
	served := 0
	for name, text := range pageFiles(t) {
		response, got := p.get("http://" + s.server.host + "/" + name)
		kind, asset := kinds[path.Ext(name)]
		if !asset {
			// The template is served only with its values, at "/".
			if response.StatusCode != http.StatusNotFound {
				t.Errorf("%s: %d", name, response.StatusCode)
			}
			continue
		}
		served++
		if response.StatusCode != http.StatusOK || got != text ||
			!strings.HasPrefix(response.Header.Get("Content-Type"), kind) ||
			response.Header.Get("Content-Security-Policy") != policy {
			t.Errorf("%s: %d %v", name, response.StatusCode, response.Header)
		}
	}
	if served < 2 {
		t.Errorf("%d files of the page", served)
	}
	for _, missing := range []string{"/nothing.js", "/..%2fui.go", "/%2e%2e%2fui.js", "/ui.go"} {
		if response, got := p.get("http://" + s.server.host + missing); response.StatusCode == http.StatusOK {
			t.Errorf("%s: %s", missing, got)
		}
	}
	_, index := p.get("http://" + s.server.host + "/")
	wanted := []string{
		`<script type="module" src="/app.js">`, `<link rel="stylesheet" href="/style.css">`,
		`<link rel="icon" href="/icon.svg"`,
	}
	for _, want := range wanted {
		if !strings.Contains(index, want) {
			t.Errorf("no %s in %s", want, index)
		}
	}
}

// The page never reads a text as markup or code, and loads nothing from outside.
func TestThePageHasNoForbiddenCall(t *testing.T) {
	forbidden := regexp.MustCompile(`innerHTML|outerHTML|insertAdjacentHTML|document\.write|\beval\(|\bFunction\(|` +
		`setAttribute\(['"](on|style)|\.style\b|srcdoc|createContextualFragment|DOMParser|parseFromString|javascript:|` +
		`http://|url\(|@import|\bimport\(|\b(alert|confirm|prompt)\(`)
	inline := regexp.MustCompile(`(?i)<style|\sstyle=|\son[a-z]+=|<script(>| [^>]*>[^<])`)
	imported := regexp.MustCompile(`(?m)^(?:import|export) [^;]*?from '([^']+)'`)
	files := pageFiles(t)
	for name, text := range files {
		// An SVG file has to name its language, which a browser does not load.
		if path.Ext(name) == ".svg" {
			text = strings.Replace(text, ` xmlns="http://www.w3.org/2000/svg"`, "", 1)
		}
		if found := forbidden.FindString(text); found != "" {
			t.Errorf("%s has %q", name, found)
		}
		if path.Ext(name) == ".html" || path.Ext(name) == ".svg" {
			if found := inline.FindString(text); found != "" {
				t.Errorf("%s has %q", name, found)
			}
		}
		for _, match := range imported.FindAllStringSubmatch(text, -1) {
			if _, ok := files[strings.TrimPrefix(match[1], "./")]; !ok || !strings.HasPrefix(match[1], "./") {
				t.Errorf("%s imports %q", name, match[1])
			}
		}
	}
	// The search finds what it looks for.
	for _, bad := range []string{`node.innerHTML = x`, `element.style.color`, `alert(1)`, `import('./x.js')`} {
		if !forbidden.MatchString(bad) {
			t.Errorf("the search misses %q", bad)
		}
	}
	if !inline.MatchString(`<div onclick="x">`) || !inline.MatchString(`<script>x</script>`) {
		t.Error("the search misses inline code")
	}
}

// Each change that the page asks for exists, and the page can ask for each one.
func TestThePageAsksForEachChange(t *testing.T) {
	action := regexp.MustCompile(`'((?:source|role|option|program|server|secret|rule|grant|project)-[a-z]+|login|logout)'`)
	asked := []string{}
	for name, text := range pageFiles(t) {
		if path.Ext(name) != ".js" {
			continue
		}
		for _, match := range action.FindAllStringSubmatch(text, -1) {
			if _, ok := looks[match[1]]; !ok {
				t.Errorf("%s asks for %q", name, match[1])
			}
			asked = append(asked, match[1])
		}
	}
	for name := range looks {
		if !slices.Contains(asked, name) {
			t.Errorf("the page never asks for %q", name)
		}
	}
}

// The page replaces words of messages, which have to be words of the program.
func TestThePageReplacesWordsThatExist(t *testing.T) {
	var code strings.Builder
	patterns := []string{
		"../manage/*.go", "../config/*.go", "../catalog/*.go", "../store/*.go", "../upstream/errors.go",
		"../../cmd/beech/show_projects.go",
	}
	for _, pattern := range patterns {
		files, err := filepath.Glob(pattern)
		if err != nil || len(files) == 0 {
			t.Fatal(err, pattern)
		}
		for _, file := range files {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			code.Write(data)
		}
	}
	// As a message reads: without the escapes and the breaks of the code.
	joined := regexp.MustCompile(`"\s*\+\s*"`).ReplaceAllString(code.String(), "")
	messages := strings.ReplaceAll(joined, `\"`, `"`)
	words := regexp.MustCompile(`(?m)^  \['([^']+)', '`).FindAllStringSubmatch(pageFiles(t)["api.js"], -1)
	if len(words) == 0 {
		t.Fatal("no words")
	}
	for _, word := range words {
		// Some messages put the name of a flag before the colon when they run.
		flag, colon := strings.CutSuffix(word[1], ":")
		if !strings.Contains(messages, word[1]) && (!colon || !strings.Contains(messages, `"`+flag+`"`)) {
			t.Errorf("no message has %q", word[1])
		}
	}
}
