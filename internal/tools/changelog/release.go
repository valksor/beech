package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const noEntries = "This release has no entry in the changelog."

var (
	heading    = regexp.MustCompile(`^## (\d+)\.(\d+)\.(\d+) - \d{4}-\d{2}-\d{2}$`)
	releaseTag = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)

	// groups are the types of entries in the order of the notes.
	groups = [][2]string{
		{"security", "Security"},
		{"feature", "Features"},
		{"improvement", "Improvements"},
		{"fix", "Fixes"},
		{"chore", "Chores"},
	}
)

const install = `
## Install

Take the archive of your system and unpack it. Keep ` + "`beech`" + ` and ` + "`libexec/ripwire/`" + ` together, and put a symbolic link to ` + "`beech`" + ` on your ` + "`PATH`" + `. On Linux, the sandbox needs ` + "`bwrap`" + `. The bundled scanner needs glibc 2.28 or newer, and Linux amd64 needs an x86-64-v3 CPU.

On Apple Silicon with macOS 14 or later, install a stable release with ` + "`brew install --cask valksor/tap/beech`" + `. This release stays in pre-release until Apple notarizes Beech and Ripwire. Gatekeeper can need internet access on the first run. If it blocks a download from a pre-release, wait for the stable release and retry online. ` + "`SHA256SUMS`" + ` detects damaged downloads.

Built from commit %s.
`

type version struct{ major, minor, patch int }

func (v version) String() string { return fmt.Sprintf("%d.%d.%d", v.major, v.minor, v.patch) }

func (v version) compare(other version) int {
	return cmp.Or(cmp.Compare(v.major, other.major), cmp.Compare(v.minor, other.minor), cmp.Compare(v.patch, other.patch))
}

// next takes the step that the first line of the commit message names. The rest can quote other messages.
func (v version) next(message string) version {
	subject, _, _ := strings.Cut(message, "\n")
	switch {
	case strings.Contains(subject, "[major]"):
		return version{v.major + 1, 0, 0}
	case strings.Contains(subject, "[minor]"):
		return version{v.major, v.minor + 1, 0}
	}
	return version{v.major, v.minor, v.patch + 1}
}

// versionIn reads the three numbers that a pattern found.
func versionIn(found []string) (v version, err error) {
	for i, part := range []*int{&v.major, &v.minor, &v.patch} {
		if *part, err = strconv.Atoi(found[i+1]); err != nil {
			return version{}, fmt.Errorf("read a version: %w", err)
		}
	}
	return v, nil
}

// lastRelease is the newest version with a tag before HEAD, or 0.0.0.
func lastRelease(repo string) (last version, err error) {
	tags, err := git(repo, "tag", "--list", "--merged", "HEAD")
	if err != nil {
		return last, err
	}
	for _, tag := range lines(tags) {
		found := releaseTag.FindStringSubmatch(tag)
		if found == nil {
			continue
		}
		v, err := versionIn(found)
		if err != nil {
			return last, err
		}
		if v.compare(last) > 0 {
			last = v
		}
	}
	return last, nil
}

// released splits CHANGELOG.md into its introduction and its releases, and returns the newest version in it.
func released(text string) (intro, releases string, newest version, err error) {
	if !strings.HasPrefix(text, "# Changelog\n\n") || !strings.HasSuffix(text, "\n") {
		return "", "", newest, errors.New(file + " does not start with its title, or its last line is not complete")
	}
	var last version
	at := 0
	for line := range strings.Lines(text) {
		start := at
		at += len(line)
		if !strings.HasPrefix(line, "## ") {
			continue
		}
		found := heading.FindStringSubmatch(strings.TrimSuffix(line, "\n"))
		if found == nil {
			return "", "", newest, fmt.Errorf("%s has a heading that is no release: %q", file, line)
		}
		v, err := versionIn(found)
		if err != nil {
			return "", "", newest, err
		}
		if intro == "" {
			intro, releases, newest = text[:start], text[start:], v
		} else if v.compare(last) >= 0 {
			return "", "", newest, fmt.Errorf("%s has %s below %s", file, v, last)
		}
		last = v
	}
	if intro == "" {
		intro = text + "\n"
	}
	return intro, releases, newest, nil
}

// release writes what the next release needs. The newest version in CHANGELOG.md is the last one: it can be newer than
// the last tag, when a release stopped after its commit.
func release(repo, target, message string, now time.Time) error {
	commits, err := unreleased(repo)
	if err != nil {
		return err
	}
	last, err := lastRelease(repo)
	if err != nil {
		return err
	}
	text, err := os.ReadFile(filepath.Join(repo, file))
	if err != nil {
		return fmt.Errorf("read the changelog: %w", err)
	}
	intro, releases, newest, err := released(string(text))
	if err != nil {
		return err
	}
	if newest.compare(last) < 0 {
		return fmt.Errorf("the newest version in %s is %s, but %s is released", file, newest, last)
	}
	commit, err := git(repo, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	entries, err := render(repo, commits)
	if err != nil {
		return err
	}

	if releases != "" {
		releases = "\n" + releases
	}
	next := newest.next(message)
	for name, content := range map[string]string{
		"version":  next.String() + "\n",
		file:       fmt.Sprintf("%s## %s - %s\n\n%s%s", intro, next, now.Format(time.DateOnly), entries, releases),
		"notes.md": "## Changelog\n\n" + entries + fmt.Sprintf(install, commit),
	} {
		if err := os.WriteFile(filepath.Join(target, name), []byte(content), 0o644); err != nil {
			return fmt.Errorf("write the release: %w", err)
		}
	}
	return nil
}

// render writes the entries that the commits add, by type.
func render(repo, commits string) (string, error) {
	entries, err := added(repo, commits)
	if err != nil {
		return "", err
	}
	if entries == nil {
		return noEntries + "\n", nil
	}
	// The author of the first commit keeps this repository, and does not thank themselves.
	keeper, err := git(repo, "log", "--max-parents=0", "--format=%ae")
	if err != nil {
		return "", err
	}
	byType := map[string]string{}
	for _, entry := range entries {
		text, err := os.ReadFile(filepath.Join(repo, entry.name))
		if err != nil {
			return "", fmt.Errorf("read an entry: %w", err)
		}
		if found := checkText(entry.name, string(text)); found != nil {
			return "", errors.New(strings.Join(found, "\n"))
		}
		parts := entryText.FindStringSubmatch(string(text))
		thanks := ""
		if entry.email != keeper {
			thanks = thanksTo(entry.author, entry.email)
		}
		byType[parts[1]] += prefix(entry.commit, thanks) + oneLine(parts[2]) + "\n"
	}
	var parts []string
	for _, group := range groups {
		if text := byType[group[0]]; text != "" {
			parts = append(parts, "### "+group[1]+"\n\n"+text)
		}
	}
	return strings.Join(parts, "\n"), nil
}
