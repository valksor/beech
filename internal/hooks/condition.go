package hooks

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var (
	writers = []string{"Edit", "Write", "MultiEdit", "NotebookEdit"}
	readers = []string{"Read", "Grep", "Glob"}
)

// holds reports whether the "if" of a hook, one permission rule, lets it run for the call. In doubt it runs.
func holds(condition string, c call, directory, home string) bool {
	tool, specifier, found := strings.Cut(condition, "(")
	if found {
		specifier = strings.TrimSuffix(specifier, ")")
	}
	if !slices.ContainsFunc(c.names, func(name string) bool { return ruleTakes(tool, name) }) {
		return false
	}
	switch {
	case specifier == "" || specifier == "*":
		return true
	case tool == "Bash" || tool == "Monitor":
		return c.command == "" || shellFits(specifier, c.command)
	case slices.Contains(writers, tool) || slices.Contains(readers, tool):
		return pathFits(specifier, c.paths, directory, home)
	}
	return true
}

// ruleTakes reports whether the tool of a permission rule takes in a tool.
func ruleTakes(rule, name string) bool {
	switch {
	case rule == name:
		return true
	case rule == "Edit":
		return slices.Contains(writers, name)
	case rule == "Read":
		return slices.Contains(readers, name)
	case rule == "Bash":
		return name == "Monitor"
	case !strings.HasPrefix(rule, "mcp__"):
		return false
	}
	prefix, glob := strings.CutSuffix(rule, "*")
	return glob && strings.HasPrefix(name, prefix) || strings.HasPrefix(name, rule+"__")
}

// pathFits reads a pattern as a line of .gitignore, relative to the directory, "//" from the root and "~/" from home.
func pathFits(pattern string, paths []string, directory, home string) bool {
	base := directory
	switch {
	case strings.HasPrefix(pattern, "//"):
		base, pattern = "/", pattern[2:]
	case strings.HasPrefix(pattern, "~/"):
		base, pattern = home, pattern[2:]
	case strings.HasPrefix(pattern, "/"):
		return true // reason: it is relative to the folder of a settings file, which a package does not have
	default:
		pattern = strings.TrimPrefix(pattern, "./")
	}
	if len(paths) == 0 || pattern == "" || strings.ContainsAny(pattern, `[{\!`) {
		return true
	}
	expression := pathExpression(pattern)
	return slices.ContainsFunc(paths, func(path string) bool {
		if !filepath.IsAbs(path) {
			path = filepath.Join(directory, path)
		}
		relative, err := filepath.Rel(base, path)
		return err == nil && filepath.IsLocal(relative) && expression.MatchString(relative)
	})
}

func pathExpression(pattern string) *regexp.Regexp {
	pattern = strings.TrimSuffix(pattern, "/")
	var text strings.Builder
	text.WriteString("(?s)^")
	// A name alone fits at any depth.
	if !strings.Contains(pattern, "/") {
		text.WriteString("(?:.*/)?")
	}
	for i := 0; i < len(pattern); i++ {
		switch rest := pattern[i:]; {
		case strings.HasPrefix(rest, "**/"):
			text.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(rest, "**"):
			text.WriteString(".*")
			i++
		case rest[0] == '*':
			text.WriteString("[^/]*")
		case rest[0] == '?':
			text.WriteString("[^/]")
		default:
			text.WriteString(regexp.QuoteMeta(rest[:1]))
		}
	}
	// What fits a folder also fits what it holds.
	text.WriteString("(?:/.*)?$")
	// reason: each byte that is not a wildcard is quoted, so the expression always compiles
	return regexp.MustCompile(text.String())
}
