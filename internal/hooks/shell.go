package hooks

import (
	"regexp"
	"slices"
	"strings"
)

var (
	substitution = regexp.MustCompile("`|\\$[({A-Za-z_]")
	assignment   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\+?=`)
)

// keywords start a command that Beech does not split.
var keywords = []string{
	"if", "then", "else", "elif", "fi", "for", "while", "until", "do", "done", "case", "esac", "select", "function",
	"{", "}", "!", "time", "coproc",
}

// shellFits reports whether a part of a shell command fits the pattern of "Bash(...)". In doubt it fits.
func shellFits(pattern, command string) bool {
	if prefix, found := strings.CutSuffix(pattern, ":*"); found {
		pattern = prefix + " *"
	}
	var split splitter
	if !split.read(command) {
		return true
	}
	bare, optional := strings.CutSuffix(pattern, " *")
	// A substitution can become any argument, which matters when the pattern names one.
	if strings.Contains(bare, " ") && substitution.MatchString(command) {
		return true
	}
	return slices.ContainsFunc(split.parts, func(part string) bool {
		return glob(pattern, part) || optional && glob(bare, part)
	})
}

// glob matches a text with a pattern in which "*" is any text.
func glob(pattern, text string) bool {
	pieces := strings.Split(pattern, "*")
	for i, piece := range pieces {
		pieces[i] = regexp.QuoteMeta(piece)
	}
	// reason: each piece is quoted, so the expression always compiles
	return regexp.MustCompile("(?s)^" + strings.Join(pieces, ".*") + "$").MatchString(text)
}

// splitter collects the simple commands of a shell command, also those inside "$(...)" and backticks.
type splitter struct{ parts []string }

// read is false when Beech cannot be sure about a command.
func (s *splitter) read(text string) bool {
	var words []string
	var word strings.Builder
	sure := true
	endWord := func() {
		if word.Len() > 0 {
			words = append(words, word.String())
			word.Reset()
		}
	}
	endCommand := func() {
		endWord()
		for len(words) > 0 && assignment.MatchString(words[0]) {
			words = words[1:]
		}
		if len(words) > 0 {
			sure = sure && !slices.Contains(keywords, words[0]) && !strings.ContainsAny(words[0], "\"'\\$<>`")
			s.parts = append(s.parts, strings.Join(words, " "))
		}
		words = nil
	}
	quoted := false
	for i := 0; i < len(text) && sure; i++ {
		c := text[i]
		switch {
		case c == '\\':
			end := min(i+2, len(text))
			// A backslash at the end of a line joins the two lines.
			if text[i:end] != "\\\n" {
				word.WriteString(text[i:end])
			}
			i = end - 1
		case c == '`' || strings.HasPrefix(text[i:], "$("):
			end := closing(text, i)
			if end < 0 {
				return false
			}
			start := i + 1
			if c == '$' {
				start++
			}
			sure = s.read(text[start:end])
			word.WriteString(text[i : end+1])
			i = end
		case c == '"':
			quoted = !quoted
			word.WriteByte(c)
		case quoted:
			word.WriteByte(c)
		case c == '\'':
			end := strings.IndexByte(text[i+1:], '\'')
			if end < 0 {
				return false
			}
			word.WriteString(text[i : i+end+2])
			i += end + 1
		case c == '#' && word.Len() == 0:
			for i+1 < len(text) && text[i+1] != '\n' {
				i++
			}
		case c == '(' || strings.HasPrefix(text[i:], "<<"):
			return false
		case c == ' ' || c == '\t':
			endWord()
		case c == '&' && (i > 0 && (text[i-1] == '>' || text[i-1] == '<') || strings.HasPrefix(text[i:], "&>")):
			word.WriteByte(c)
		case c == ';' || c == '|' || c == '&' || c == '\n' || c == ')':
			endCommand()
		default:
			word.WriteByte(c)
		}
	}
	endCommand()
	return sure && !quoted
}

// closing is the end of the substitution that starts at i, or -1.
func closing(text string, i int) int {
	backtick := text[i] == '`'
	depth, quote := 0, byte(0)
	for j := i + 1; j < len(text); j++ {
		switch c := text[j]; {
		case c == '\\' && quote != '\'':
			j++
		case backtick:
			if c == '`' {
				return j
			}
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			if depth--; depth == 0 {
				return j
			}
		}
	}
	return -1
}
