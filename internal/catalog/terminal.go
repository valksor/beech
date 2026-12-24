package catalog

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf16"
)

// EscapeLines writes each character that is not printable, such as a terminal control code, as \u001b. It keeps line
// breaks. Text of a package or a hook goes through it before a person sees it.
func EscapeLines(text string) string {
	var result strings.Builder
	for _, c := range text {
		if c == '\n' || unicode.IsPrint(c) {
			result.WriteRune(c)
			continue
		}
		for _, unit := range utf16.Encode([]rune{c}) {
			fmt.Fprintf(&result, `\u%04x`, unit)
		}
	}
	return result.String()
}
