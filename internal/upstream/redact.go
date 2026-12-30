package upstream

import (
	"cmp"
	"slices"
	"strings"
)

const (
	redacted = "[redacted]"
	// minSecret keeps a short value, such as a zone number, from being taken out of each text.
	minSecret = 4
	// stderrShown is how much of standard error a person sees.
	stderrShown = 4 << 10
)

func (s *Session) knownSecrets() []string {
	var found []string
	for _, value := range s.stored {
		found = append(found, value)
	}
	found = append(found, s.secretOptions...)
	if s.web != nil {
		found = append(found, s.web.printedTexts()...)
		if s.web.login != nil {
			found = append(found, s.web.login.secrets()...)
		}
	}
	return found
}

// secretTexts are what a server got and must not come back in a text of Beech, the longest first.
func (s *Session) secretTexts() []string {
	found := slices.DeleteFunc(s.knownSecrets(), func(text string) bool { return len(text) < minSecret })
	slices.SortFunc(found, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	return found
}

func (s *Session) redact(text string) string {
	for _, secret := range s.secretTexts() {
		text = strings.ReplaceAll(text, secret, redacted)
	}
	return text
}

// lastPart is the end of standard error, from the start of a line where one is near.
func lastPart(text string) string {
	if len(text) <= stderrShown {
		return text
	}
	text = text[len(text)-stderrShown:]
	if _, after, found := strings.Cut(text, "\n"); found && after != "" {
		return after
	}
	return strings.ToValidUTF8(text, "")
}
