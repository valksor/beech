package lsp

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

func comparePlaces(a, b position) int {
	return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Character, b.Character))
}

// placeText is "file:line:column", both from 1.
func placeText(name string, at position) string {
	return fmt.Sprintf("%s:%d:%d", name, at.Line+1, at.Character+1)
}

// list shows the first lines, and says how many are left out.
func (s *session) list(lines []string) string {
	more := len(lines) - shown
	if more > 0 {
		lines = append(slices.Clone(lines[:shown]), fmt.Sprintf("... and %d more", more))
	}
	return s.cut(strings.Join(lines, "\n"))
}

// cut takes the values of a person out first, because it can split one.
func (s *session) cut(text string) string {
	text = s.redact(text)
	if len(text) <= maxText {
		return text
	}
	return strings.ToValidUTF8(text[:maxText], "") + "\n... the rest is left out"
}

// codeText is the code of a diagnostic, which is a text or a number.
func codeText(code jsontext.Value) string {
	var text string
	if json.Unmarshal(code, &text) == nil {
		return text
	}
	if code.Kind() == '0' {
		return string(code)
	}
	return ""
}

// marked is the text of the contents of a hover: a text, an object with a value, or a list of them.
func marked(contents jsontext.Value) string {
	var text string
	var object struct {
		Language string `json:"language"`
		Value    string `json:"value"`
	}
	var parts []jsontext.Value
	switch contents.Kind() {
	case '"':
		_ = json.Unmarshal(contents, &text, lenient) // reason: it is a text
	case '{':
		// reason: another object has no text
		_ = json.Unmarshal(contents, &object, lenient)
		if text = object.Value; object.Language != "" {
			text = "```" + object.Language + "\n" + object.Value + "\n```"
		}
	case '[':
		_ = json.Unmarshal(contents, &parts, lenient) // reason: it is a list
		var texts []string
		for _, part := range parts {
			if found := marked(part); found != "" {
				texts = append(texts, found)
			}
		}
		text = strings.Join(texts, "\n\n")
	}
	return text
}

// nameOf is the path in the project, or the whole path of a file outside of it, for example of a library.
func (s *session) nameOf(path string) string {
	if inside, err := filepath.Rel(s.project, path); err == nil && filepath.IsLocal(inside) {
		return inside
	}
	return path
}

// places are the locations, each one in the project with the text of its line.
func (s *session) places(found []location) string {
	type place struct {
		path string
		at   position
	}
	var places []place
	for _, l := range found {
		uri, at := l.URI, l.Range.Start
		if uri == "" {
			uri, at = l.TargetURI, l.Target.Start
		}
		path, ok := pathOf(uri)
		if !ok {
			path = uri
		}
		places = append(places, place{path, at})
	}
	if len(places) == 0 {
		return "The server found nothing."
	}
	slices.SortStableFunc(places, func(a, b place) int {
		return cmp.Or(cmp.Compare(a.path, b.path), comparePlaces(a.at, b.at))
	})
	places = slices.Compact(places)
	files := map[string]File{}
	var lines []string
	for i, p := range places {
		text := placeText(s.nameOf(p.path), p.at)
		if i < shown {
			file, read := files[p.path]
			if !read {
				// reason: a file outside of the project, or one that is gone, gives no text
				file, _ = Open(s.project, p.path)
				files[p.path] = file
			}
			if line, ok := file.line(p.at.Line + 1); ok && strings.TrimSpace(line) != "" {
				text += ": " + short(s.redact(strings.TrimSpace(line)))
			}
		}
		lines = append(lines, text)
	}
	return s.list(lines)
}

// short keeps a line of a generated file from filling the answer.
func short(line string) string {
	letters := []rune(line)
	if len(letters) <= 200 {
		return line
	}
	return string(letters[:200]) + "..."
}

func (s *session) symbols(file File, found []symbol) string {
	var lines []string
	var add func(found []symbol, indent string)
	add = func(found []symbol, indent string) {
		for _, next := range found {
			name, at := file.Name, next.Selection.Start
			if next.Location.URI != "" {
				at = next.Location.Range.Start
				if path, ok := pathOf(next.Location.URI); ok {
					name = s.nameOf(path)
				}
			}
			text := fmt.Sprintf("%s%s %s", indent, named(symbolKinds, next.Kind, "symbol"), next.Name)
			if next.Detail != "" {
				text += " " + short(s.redact(strings.ReplaceAll(next.Detail, "\n", " ")))
			}
			if next.Container != "" {
				text += " in " + next.Container
			}
			lines = append(lines, text+" ("+placeText(name, at)+")")
			add(next.Children, indent+"  ")
		}
	}
	// A server also finds what the libraries have, which hides the project.
	inside := slices.DeleteFunc(slices.Clone(found), func(next symbol) bool {
		path, ok := pathOf(next.Location.URI)
		return next.Location.URI != "" && (!ok || filepath.IsAbs(s.nameOf(path)))
	})
	if len(inside) == 0 {
		inside = found
	}
	add(inside, "")
	if outside := len(found) - len(inside); outside > 0 {
		lines = append(lines, fmt.Sprintf("%d more are outside of the project", outside))
	}
	if len(lines) == 0 {
		return "The server found nothing."
	}
	return s.list(lines)
}
