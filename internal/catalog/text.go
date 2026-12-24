package catalog

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/valksor/beech/internal/pkgformat"
)

const maxFileBytes = 1 << 20

// RunHeader starts the line of an item text that has the command for the programs of its package.
const RunHeader = "Run a program of this package in your shell: "

// runToolHint comes before RunHeader, so that the command stays the end of the line.
const runToolHint = "If your shell is in a sandbox and the program must write, use the Beech tool run. "

// serverNames says which names of tools the server tools take, or is empty without a server.
func (v View) serverNames() string {
	if !slices.ContainsFunc(v.Servers, Server.Offered) {
		return ""
	}
	names := "mcp__plugin_..."
	if slices.ContainsFunc(v.Servers, func(s Server) bool { return s.Own() && s.Offered() }) {
		names += " and mcp__<server>__..."
	}
	if v.Direct {
		return "The tools that this text names " + names + " are Beech tools named <server>__<tool>. " +
			"load takes such a name, and says the name to call.\n"
	}
	return "The Beech tools call_read and write_<server> take the names " + names + " of this text.\n"
}

// Text is what an agent reads for an item: header lines, and the body with arguments and variables filled in.
func (v View) Text(item Item, arguments string) (_ string, err error) {
	root, err := os.OpenRoot(item.Root)
	if err != nil {
		return "", fmt.Errorf("open the package folder: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	// An inline text has no folder of its own.
	data, folder := []byte(item.Info.Content), item.Root
	if item.Info.Content == "" {
		if data, err = root.ReadFile(filepath.FromSlash(item.Info.File)); err != nil {
			return "", fmt.Errorf("read %s: %w", item.Name, err)
		}
		folder = filepath.Join(item.Root, filepath.FromSlash(path.Dir(item.Info.File)))
	}
	body, err := pkgformat.Body(item.Info, string(data))
	if err != nil {
		return "", fmt.Errorf("read %s: %w", item.Name, err)
	}

	var text strings.Builder
	fmt.Fprintf(&text, "Folder of this %s: %s\n", item.Info.Kind, folder)
	text.WriteString("Use the Beech tools search and load to reach other skills, commands and agents.\n")
	text.WriteString(v.serverNames())
	run, err := v.runLine(item)
	if err != nil {
		return "", err
	}
	if run != "" {
		if v.runTool {
			text.WriteString(runToolHint)
		}
		fmt.Fprintf(&text, "%s%s\n", RunHeader, run)
	}
	if item.Info.InlineShell {
		text.WriteString("Before you follow this text, run each command that it marks as !`command` or in a ```! block " +
			"in your own shell, and use its output there. Beech did not run them.\n")
	}
	if item.Info.Kind == "agent" {
		for _, line := range []struct {
			label, value string
		}{
			{"Model", item.Info.Model},
			{"Tools", strings.Join(item.Info.AllowedTools, ", ")},
			{"Disallowed tools", strings.Join(item.Info.DisallowedTools, ", ")},
			{"MCP servers of this agent, which Beech does not start", strings.Join(item.Info.Servers, ", ")},
		} {
			if line.value != "" {
				fmt.Fprintf(&text, "%s: %s\n", line.label, line.value)
			}
		}
	}
	text.WriteString("\n")
	values := map[string]string{
		"CLAUDE_PLUGIN_ROOT": item.Root,
		"CLAUDE_PLUGIN_DATA": item.Data,
		"CLAUDE_PROJECT_DIR": v.Directory,
		"CLAUDE_SKILL_DIR":   folder,
	}
	textValues(v.packages[item.PackageName()].options, values)
	text.WriteString(fill(strings.TrimLeft(body, "\n"), arguments, item.Info.ArgumentNames, values))
	return text.String(), nil
}

// fill replaces the placeholders in one pass, so that an inserted value is never expanded again.
func fill(body, arguments string, names []string, variables map[string]string) string {
	pattern := `\$\{(CLAUDE_PLUGIN_ROOT|CLAUDE_PLUGIN_DATA|CLAUDE_PROJECT_DIR|CLAUDE_SKILL_DIR` +
		`|user_config\.[A-Za-z_][A-Za-z0-9_]*)\}` +
		`|\$ARGUMENTS(?:\[([0-9]+)\])?|\$([0-9]+)\b`
	var quoted []string
	for _, name := range names {
		if name != "" {
			quoted = append(quoted, regexp.QuoteMeta(name))
		}
	}
	// The longest name first, so that a name is not read as the start of another one.
	slices.SortFunc(quoted, func(a, b string) int { return len(b) - len(a) })
	if len(quoted) > 0 {
		pattern += `|\$(` + strings.Join(quoted, "|") + `)\b`
	}
	words := splitArguments(arguments)
	placeholders := false
	var result strings.Builder
	end := 0
	for _, match := range regexp.MustCompile(pattern).FindAllStringSubmatchIndex(body, -1) {
		group := func(i int) (string, bool) {
			if 2*i >= len(match) || match[2*i] < 0 {
				return "", false
			}
			return body[match[2*i]:match[2*i+1]], true
		}
		value := body[match[0]:match[1]] // a missing argument leaves the placeholder
		if name, ok := group(1); ok {
			// An option that is not declared stays as it is.
			if found, known := variables[name]; known {
				value = found
			}
		} else {
			placeholders = true
			index := -1
			number, isNumber := group(2)
			if !isNumber {
				number, isNumber = group(3)
			}
			if isNumber {
				if parsed, err := strconv.Atoi(number); err == nil {
					index = parsed
				}
			} else if name, ok := group(4); ok {
				index = slices.Index(names, name)
			} else if strings.TrimSpace(arguments) != "" {
				value = arguments
			}
			if index >= 0 && index < len(words) {
				value = words[index]
			}
		}
		result.WriteString(body[end:match[0]])
		result.WriteString(value)
		end = match[1]
	}
	result.WriteString(body[end:])
	if !placeholders && strings.TrimSpace(arguments) != "" {
		return strings.TrimRight(result.String(), "\n") + "\n\nARGUMENTS: " + arguments + "\n"
	}
	return result.String()
}

// splitArguments splits as a shell does for words and quotes. A quote without its partner is a plain character.
func splitArguments(text string) []string {
	var words []string
	var word strings.Builder
	started := false
	for i := 0; i < len(text); {
		c, size := utf8.DecodeRuneInString(text[i:])
		if c == '"' || c == '\'' {
			if end := strings.IndexRune(text[i+size:], c); end >= 0 {
				word.WriteString(text[i+size : i+size+end])
				started = true
				i += size + end + size
				continue
			}
		}
		if unicode.IsSpace(c) {
			if started {
				words = append(words, word.String())
				word.Reset()
				started = false
			}
		} else {
			word.WriteString(text[i : i+size])
			started = true
		}
		i += size
	}
	if started {
		words = append(words, word.String())
	}
	return words
}

// File returns one supporting file of an offered item. The name is relative to the folder of the item or package.
func (v View) File(item Item, name string) (_ string, err error) {
	unknown := fmt.Errorf("%q has no file %q. Its files: %s",
		item.Name, name, strings.Join(item.Info.SupportingFiles, ", "))
	candidates := []string{path.Join(path.Dir(item.Info.File), name), path.Clean(name)}
	found := slices.IndexFunc(candidates, func(c string) bool { return slices.Contains(item.Info.SupportingFiles, c) })
	if found < 0 {
		return "", unknown
	}
	file := filepath.FromSlash(candidates[found])
	hidden, err := v.hiddenFile(item, file)
	if err != nil {
		return "", err
	}
	if hidden {
		return "", unknown
	}

	// The root refuses a link that leaves the package folder.
	root, err := os.OpenRoot(item.Root)
	if err != nil {
		return "", fmt.Errorf("open the package folder: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	info, err := root.Stat(file)
	if err != nil {
		return "", fmt.Errorf("read %q: %w", name, err)
	}
	full := filepath.Join(item.Root, file)
	switch {
	case !info.Mode().IsRegular():
		return "", fmt.Errorf("%q is not a file: %s", name, full)
	case info.Size() > maxFileBytes:
		return "", fmt.Errorf("%q is larger than 1 MB. Read it at %s", name, full)
	}
	data, err := root.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("read %q: %w", name, err)
	}
	// The diff of an update shows a file with a NUL byte as binary.
	if !utf8.Valid(data) || bytes.ContainsRune(data, 0) {
		return "", fmt.Errorf("%q is not UTF-8 text. Read it at %s", name, full)
	}
	return string(data), nil
}

// hiddenFile reports whether the file belongs to an item that the caller does not get. A skill at the root of a
// package lists the files of each other item there, also through links.
func (v View) hiddenFile(item Item, file string) (bool, error) {
	base, err := filepath.EvalSymlinks(item.Root)
	if err != nil {
		return false, fmt.Errorf("resolve the package folder: %w", err)
	}
	real, err := filepath.EvalSymlinks(filepath.Join(item.Root, file))
	if err != nil {
		return false, fmt.Errorf("resolve the file: %w", err)
	}
	relative, err := filepath.Rel(base, real)
	if err != nil {
		return false, fmt.Errorf("find the file in the package: %w", err)
	}
	// Two paths of a snapshot cannot differ only in letter case.
	in := func(dir, name string) string { return strings.ToLower(path.Join(dir, filepath.ToSlash(name))) }
	wanted, own := in(item.Dir, relative), in(item.Dir, path.Dir(item.Info.File))
	within := func(folder, name string) bool {
		return folder == "." || name == folder || strings.HasPrefix(name, folder+"/")
	}
	return slices.ContainsFunc(v.Items, func(other Item) bool {
		// A package of another repository has no folder in the marketplace, and shares no file with another one.
		apart := other.Package != item.Package && (other.Dir == "" || item.Dir == "")
		if other.Offered() || other.Marketplace != item.Marketplace || apart {
			return false
		}
		if wanted == in(other.Dir, other.Info.File) {
			return true
		}
		folder := in(other.Dir, path.Dir(other.Info.File))
		return other.Info.Kind == "skill" && within(folder, wanted) && !within(folder, own)
	}), nil
}
