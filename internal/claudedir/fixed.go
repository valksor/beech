package claudedir

import (
	"path/filepath"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/pkgformat"
)

// pluginsPath follows the home folder in a path that a hook has of the plugins of Claude Code.
const pluginsPath = "/.claude/plugins/"

// homes are the ways to write the home folder. A tilde and a quoted variable count only outside quotes.
var homes = []string{"~", "$HOME", "${HOME}", `"$HOME"`, `"${HOME}"`}

// Fixed gives the fixed paths into the plugins of Claude Code the folders of the packages that are on.
type Fixed struct {
	// roots are by "<market>/<plugin>", and markets by name.
	roots, markets map[string]string
}

// FixedPaths is that of the listed packages.
func FixedPaths(listed []catalog.Listed) Fixed {
	result := Fixed{roots: map[string]string{}, markets: map[string]string{}}
	for _, pkg := range listed {
		result.roots[pkg.Marketplace+"/"+pkg.Name] = pkg.Root
		result.markets[pkg.Marketplace] = pkg.Market
	}
	return result
}

// Arg is one word of a command that starts without a shell.
func (f Fixed) Arg(word string) string {
	for _, home := range homes[:3] {
		for _, lead := range []string{"", "="} {
			before, after, found := strings.Cut(word, lead+home+pluginsPath)
			// Only at the start, or behind the "=" of an option.
			if !found || (lead == "" && before != "") || (lead == "=" && strings.ContainsAny(before, "/ ")) {
				continue
			}
			if folder, rest, ok := f.folder(after, "/"); ok {
				return before + lead + folder + rest
			}
		}
	}
	return word
}

// folder is the folder that the start of a path below "plugins" names, and what follows it. ends are the characters
// after which the rest begins.
func (f Fixed) folder(path, ends string) (folder, rest string, ok bool) {
	next := func() (string, bool) {
		end := strings.IndexAny(path, ends)
		if end < 0 {
			end = len(path)
		}
		part := path[:end]
		path = path[end:]
		return part, pkgformat.ValidName(part)
	}
	slash := func() bool {
		after, found := strings.CutPrefix(path, "/")
		path = after
		return found
	}
	kind, _ := next()
	if !slash() {
		return "", "", false
	}
	market, valid := next()
	if !valid {
		return "", "", false
	}
	switch kind {
	case "marketplaces":
		folder, ok = f.markets[market]
	case "cache":
		if !slash() {
			return "", "", false
		}
		plugin, valid := next()
		if !valid || !slash() {
			return "", "", false
		}
		if _, valid := next(); !valid {
			return "", "", false
		}
		folder, ok = f.roots[market+"/"+plugin]
	}
	// A name that goes on, such as "1.?", is another path.
	whole := path == "" || strings.IndexByte("/\"'"+metacharacters, path[0]) >= 0
	return folder, path, ok && whole && filepath.IsAbs(folder)
}

// The places of a shell command in which a path can be changed, and those that end them.
const (
	plain  = byte(0)
	double = byte('"')
	nested = byte('(')
)

// Shell changes the fixed paths of a shell command. Each new path stays one literal word. What it cannot be sure
// about stays as it is.
func (f Fixed) Shell(command string) string {
	var out strings.Builder
	// copied is how much of the command is in out.
	copied := 0
	// open are the quotes, substitutions and parentheses around the position.
	var open []byte
	inside := func() byte {
		if len(open) == 0 {
			return plain
		}
		return open[len(open)-1]
	}
	for i := 0; i < len(command); i++ {
		c, rest := command[i], command[i:]
		if start, end, text, ok := f.replace(command, i, inside() == double); ok {
			out.WriteString(command[copied:start])
			out.WriteString(text)
			copied, i = end, end-1
			continue
		}
		switch {
		case c == '\\' || strings.HasPrefix(rest, "$$"):
			i++
		case strings.HasPrefix(rest, "$("):
			open = append(open, nested)
			i++
		case strings.HasPrefix(rest, "${"):
			end := strings.IndexByte(rest, '}')
			// A quote inside can hide the end of the expansion.
			if end < 0 || strings.ContainsAny(rest[:end], "\"'`\\") {
				return out.String() + command[copied:]
			}
			i += end
		case inside() == double:
			switch c {
			case '"':
				open = open[:len(open)-1]
			case '`':
				return out.String() + command[copied:]
			}
		case c == '"':
			open = append(open, double)
		case strings.HasPrefix(rest, "$'"):
			end := 2
			for end < len(rest) && rest[end] != '\'' {
				if rest[end] == '\\' {
					end++
				}
				end++
			}
			i += end
		case c == '\'':
			end := strings.IndexByte(rest[1:], '\'')
			if end < 0 {
				return out.String() + command[copied:]
			}
			i += end + 1
		case c == '#' && startsWord(command, i):
			end := strings.IndexByte(rest, '\n')
			if end < 0 {
				end = len(rest)
			}
			i += end - 1
		case strings.HasPrefix(rest, "<<<"):
			i += 2
		// The text of a here-document and of backticks has other rules, and a "case" has parentheses of its own.
		case strings.HasPrefix(rest, "<<") || c == '`' ||
			len(open) > 0 && startsWord(command, i) && strings.HasPrefix(rest, "case "):
			return out.String() + command[copied:]
		case c == '(':
			open = append(open, nested)
		case c == ')' && inside() == nested:
			open = open[:len(open)-1]
		}
	}
	return out.String() + command[copied:]
}

// metacharacters end a word outside quotes.
const metacharacters = " \t\n;|&<>()"

func startsWord(command string, i int) bool {
	return i == 0 || strings.IndexByte(metacharacters, command[i-1]) >= 0
}

// replace gives the new text for command[start:end], if a fixed path starts at start.
func (f Fixed) replace(command string, start int, quoted bool) (_, end int, text string, ok bool) {
	for _, home := range homes {
		after, found := strings.CutPrefix(command[start:], home+pluginsPath)
		if !found {
			continue
		}
		switch {
		// A tilde in quotes is no home folder, and a quote there ends the string.
		case quoted && !strings.HasPrefix(home, "$"):
			return 0, 0, "", false
		case home == "~" && !startsWord(command, start) && !assigns(command[:start]):
			return 0, 0, "", false
		}
		ends := "/" + metacharacters + "\"'\\$`*?[{"
		if quoted {
			ends = "/\"\\$`*"
		}
		folder, left, ok := f.folder(after, ends)
		if !ok || varies(left, quoted) {
			return 0, 0, "", false
		}
		if quoted {
			text = strings.NewReplacer(`\`, `\\`, "$", `\$`, "`", "\\`", `"`, `\"`).Replace(folder)
		} else {
			text = catalog.ShellWord(folder)
		}
		return start, len(command) - len(left), text, true
	}
	return 0, 0, "", false
}

// assigns reports whether the text ends with "NAME=", after which a shell reads a tilde.
func assigns(before string) bool {
	name, found := strings.CutSuffix(before, "=")
	if !found {
		return false
	}
	name = name[strings.LastIndexAny(name, metacharacters)+1:]
	return name != "" && strings.IndexFunc(name, func(c rune) bool {
		return c != '_' && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9')
	}) < 0
}

// varies reports whether the rest of the word of a path has "*", a substitution or a variable.
func varies(rest string, quoted bool) bool {
	quote := byte(0)
	if quoted {
		quote = '"'
	}
	for i := 0; i < len(rest); i++ {
		switch c := rest[i]; {
		case c == '*' || c == '$' || c == '`':
			return true
		case c == '\\' && quote != '\'':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case strings.IndexByte(metacharacters, c) >= 0:
			return false
		}
	}
	return false
}
