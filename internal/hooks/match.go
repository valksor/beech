package hooks

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dlclark/regexp2"
)

var (
	// A matcher of only these characters is a list of exact names.
	exactNames      = regexp.MustCompile(`^[A-Za-z0-9_\- ,|]*$`)
	exactErrorNames = regexp.MustCompile(`^[A-Za-z0-9_|]*$`)
)

// matchLimit ends an expression that takes too long, and such a matcher counts as a match.
const matchLimit = time.Second

// matches reports whether a matcher takes one of the names, as Claude Code reads it. Without names the event has
// nothing to match.
func matches(matcher, event string, names []string) bool {
	if matcher == "" || matcher == "*" || names == nil {
		return true
	}
	exact := exactNames
	if event == "StopFailure" {
		exact = exactErrorNames
	}
	if exact.MatchString(matcher) {
		list := strings.FieldsFunc(matcher, func(c rune) bool { return c == '|' || c == ',' && event != "StopFailure" })
		return slices.ContainsFunc(list, func(one string) bool { return slices.Contains(names, strings.TrimSpace(one)) })
	}
	expression, err := regexp2.Compile(matcher, regexp2.ECMAScript)
	// reason: a hook that may block must not be left out because Beech cannot read its matcher
	if err != nil {
		return true
	}
	expression.MatchTimeout = matchLimit
	return slices.ContainsFunc(names, func(name string) bool {
		found, err := expression.MatchString(name)
		return found || err != nil
	})
}

// Unreadable reports whether Beech cannot read the matcher, so that it takes each call.
func Unreadable(matcher, event string) bool {
	exact := exactNames
	if event == "StopFailure" {
		exact = exactErrorNames
	}
	if matcher == "*" || exact.MatchString(matcher) {
		return false
	}
	_, err := regexp2.Compile(matcher, regexp2.ECMAScript)
	return err != nil
}

var canonicalModel = regexp.MustCompile(`^claude-[a-z]+(-\d{1,2}){1,2}$`)

var modelSuffix = regexp.MustCompile(`(\[1m\]|-\d{8}|-v\d|@).*$`)

// modelNames are those that a matcher of a model sees: the canonical name, or nil when Beech cannot tell it.
func modelNames(model string) []string {
	if start := strings.Index(model, "claude-"); start >= 0 {
		if name := modelSuffix.ReplaceAllString(model[start:], ""); canonicalModel.MatchString(name) {
			return []string{name}
		}
	}
	return nil
}

// toolNames are those that a matcher can give a tool.
func toolNames(client, tool string) []string {
	switch {
	case tool == "Task" || tool == "Agent":
		return []string{"Task", "Agent"}
	case client == Codex && tool == "apply_patch":
		return []string{"apply_patch", "Edit", "Write", "MultiEdit"}
	}
	return []string{tool}
}
