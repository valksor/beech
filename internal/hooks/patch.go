package hooks

import (
	"errors"
	"path/filepath"
	"strings"
)

// operation is what a patch of Codex does with one file.
type operation struct {
	// kind is "add", "update" or "delete".
	kind, path string
	// to is the new path of a file that the patch moves.
	to       string
	content  string
	old, new string
	// hunks says that an update changes the content, and not only the name.
	hunks bool
}

// errPatch says that Beech cannot read a patch. It never quotes it.
var errPatch = errors.New("the patch cannot be read")

const (
	patchAdd    = "*** Add File: "
	patchUpdate = "*** Update File: "
	patchDelete = "*** Delete File: "
	patchMove   = "*** Move to: "
)

// readPatch reads the text of "apply_patch". It takes the spaces around a marker as Codex does, so that no file of a
// patch can hide from a hook. Paths are made absolute from directory.
func readPatch(text, directory string) ([]operation, error) {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) < 2 || strings.TrimSpace(lines[0]) != "*** Begin Patch" ||
		strings.TrimSpace(lines[len(lines)-1]) != "*** End Patch" {
		return nil, errPatch
	}
	var result []operation
	absolute := func(path string) string {
		if path = strings.TrimSpace(path); path == "" || filepath.IsAbs(path) {
			return path
		}
		return filepath.Join(directory, path)
	}
	var current *operation
	for _, line := range lines[1 : len(lines)-1] {
		if current != nil && current.read(line) {
			continue
		}
		header := strings.TrimSpace(line)
		if path, ok := strings.CutPrefix(header, patchMove); ok {
			if current == nil || current.kind != "update" || current.hunks || current.to != "" {
				return nil, errPatch
			}
			current.to = absolute(path)
			continue
		}
		next := operation{}
		for prefix, kind := range map[string]string{patchAdd: "add", patchUpdate: "update", patchDelete: "delete"} {
			if path, ok := strings.CutPrefix(header, prefix); ok {
				next = operation{kind: kind, path: absolute(path)}
			}
		}
		if next.path == "" {
			return nil, errPatch
		}
		result = append(result, next)
		current = &result[len(result)-1]
	}
	if len(result) == 0 {
		return nil, errPatch
	}
	return result, nil
}

// read takes a line of the content of the file, and is false for any other line.
func (o *operation) read(line string) bool {
	switch {
	case o.kind == "add":
		text, ok := strings.CutPrefix(line, "+")
		if ok {
			o.content += text + "\n"
		}
		return ok
	case o.kind != "update" || strings.HasPrefix(line, "***") && line != "*** End of File":
		return false
	case line == "*** End of File" || strings.HasPrefix(line, "@@"):
	case line == "" || line[0] == ' ':
		text := strings.TrimPrefix(line, " ") + "\n"
		o.old, o.new = o.old+text, o.new+text
	case line[0] == '-':
		o.old += line[1:] + "\n"
	case line[0] == '+':
		o.new += line[1:] + "\n"
	default:
		return false
	}
	o.hunks = true
	return true
}
