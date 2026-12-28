package main

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

const (
	folder     = "changelog/"
	file       = "CHANGELOG.md"
	repository = "https://github.com/valksor/beech"
	login      = `[A-Za-z0-9](?:[A-Za-z0-9-]{0,37}[A-Za-z0-9])?`
	plain      = `[A-Za-z0-9](?:[A-Za-z0-9 .'_-]*[A-Za-z0-9._-])?`
)

var (
	entryName = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}-[a-z0-9]+(?:-[a-z0-9]+)*\.md$`)
	entryText = regexp.MustCompile(
		`^---\ntype: (feature|improvement|fix|security|chore)\n---\n\n(\S[^\n]*\n(?:\n\S[^\n]*\n)*)$`)
	// unsafe is what GitHub turns into a message to a person, a link or HTML, and what a reader does not see: Markdown
	// also ends a line at a carriage return, and "&commat;" is an "@".
	unsafe = regexp.MustCompile(
		`@[\w-]+|(?:#|\b[gG][hH]-)[0-9]+|\]\(|\]\[|^\[[^\]]+\]:|://|www\.|<|&#?\w+;|[\p{Cc}\p{Cf}]`)

	noreply   = regexp.MustCompile(`^(?:\d+\+)?(` + login + `)@users\.noreply\.github\.com$`)
	plainName = regexp.MustCompile(`^` + plain + `$`)
	// written is the start of a line that prefix made.
	written = regexp.MustCompile("^- \\[`[0-9a-f]{7}`\\]\\(" + regexp.QuoteMeta(repository) +
		`/commit/([0-9a-f]{40})\)(?: Thanks (?:\[@(` + login + `)\]\(https://github\.com/` + login + `\)|(` + plain + `))!)? - `)

	secrets = []struct {
		kind  string
		found *regexp.Regexp
	}{
		{"a token or key", regexp.MustCompile(`(?:^|[^\w-])(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_\w{20,}|` +
			`(?:AKIA|ASIA)[0-9A-Z]{16}|xox[abprs]-[A-Za-z0-9-]{10,}|AIza[\w-]{30,}|sk-[\w-]{20,}|` +
			`[sr]k_live_[A-Za-z0-9]{10,}|glpat-[\w-]{16,}|npm_[A-Za-z0-9]{30,}|pypi-[\w-]{20,}|hf_[A-Za-z0-9]{20,})`)},
		{"a web token", regexp.MustCompile(`\b[\w-]{16,}\.[\w-]{16,}\.[\w-]{16,}`)},
		{"a private key", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)},
		{"a password in an address", regexp.MustCompile(`[^\s/:@]+:[^\s/@]+@`)},
		{"a value of a secret", regexp.MustCompile(
			`(?i)(?:^|\W)(?:[A-Z0-9]+_)*(?:KEY|TOKEN|SECRET|PASSWORD)["']?\s*[=:]\s*["']?\S{12,}`)},
		{"a home folder", regexp.MustCompile(`/(?:Users|home)/[\w.-]+|[A-Z]:\\Users\\[\w.-]+`)},
	}
)

// problems says what a text of the changelog must not have. It does not repeat a secret.
func problems(line string) (found []string) {
	for _, secret := range secrets {
		if secret.found.MatchString(line) {
			found = append(found, secret.kind)
		}
	}
	if found == nil {
		if text := unsafe.FindString(line); text != "" {
			found = append(found, fmt.Sprintf("a mention, a number of an issue, a link, HTML or a hidden character: %q", text))
		}
	}
	return found
}

// checkText checks one file of the changelog.
func checkText(name, text string) (found []string) {
	if name != file {
		if !entryName.MatchString(path.Base(name)) || path.Dir(name)+"/" != folder {
			found = append(found, name+": the name must be "+folder+"YYYY-MM-DD-<words>.md, in lower case")
		}
		if !entryText.MatchString(text) {
			found = append(found, name+": it must have the block with the type, an empty line, and then the text")
		}
	}
	for i, line := range strings.Split(text, "\n") {
		if name == file {
			line = line[len(ownPrefix(line)):]
		}
		for _, problem := range problems(line) {
			found = append(found, fmt.Sprintf("%s:%d: %s", name, i+1, problem))
		}
	}
	// The release publishes the paragraphs as one line, and that line must pass too.
	if entry := entryText.FindStringSubmatch(text); found == nil && name != file && entry != nil {
		for _, problem := range problems(oneLine(entry[2])) {
			found = append(found, fmt.Sprintf("%s: %s, when its paragraphs are one line", name, problem))
		}
	}
	return found
}

func oneLine(text string) string { return strings.Join(lines(text), " ") }

// prefix starts the line of an entry: the commit that added it, and thanks to a person.
func prefix(commit, thanks string) string {
	if thanks != "" {
		thanks = " Thanks " + thanks + "!"
	}
	return fmt.Sprintf("- [`%s`](%s/commit/%s)%s - ", commit[:7], repository, commit, thanks)
}

// thanksTo names the author of a commit, or nobody when the name is not safe to publish.
func thanksTo(name, email string) string {
	if found := noreply.FindStringSubmatch(email); found != nil && problems(found[1]) == nil {
		return linked(found[1])
	}
	if plainName.MatchString(name) && problems(name) == nil {
		return name
	}
	return ""
}

func linked(account string) string {
	return fmt.Sprintf("[@%s](https://github.com/%s)", account, account)
}

// ownPrefix is the prefix of the line, if it is exactly what prefix writes.
func ownPrefix(line string) string {
	found := written.FindStringSubmatch(line)
	if found == nil || problems(found[2]) != nil || problems(found[3]) != nil {
		return ""
	}
	thanks := found[3]
	if found[2] != "" {
		thanks = linked(found[2])
	}
	if found[0] != prefix(found[1], thanks) {
		return ""
	}
	return found[0]
}
