package catalog

import (
	"slices"
	"strings"
	"unicode"
)

// JoinArguments joins words that a person typed, so that splitArguments reads them again. A lone word stays as it is,
// because it can be the whole text.
func JoinArguments(words []string) string {
	if len(words) == 1 {
		return words[0]
	}
	words = slices.Clone(words)
	for i, word := range words {
		switch {
		case word != "" && !strings.ContainsFunc(word, unicode.IsSpace):
		case !strings.Contains(word, `"`):
			words[i] = `"` + word + `"`
		case !strings.Contains(word, "'"):
			words[i] = "'" + word + "'"
		}
	}
	return strings.Join(words, " ")
}
