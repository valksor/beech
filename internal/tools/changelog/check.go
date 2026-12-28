package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// dependabot brings no entries. Its whole identity counts, because anybody can take the name.
const dependabot = "dependabot[bot] <49699333+dependabot[bot]@users.noreply.github.com>"

// check finds wrong texts, and changes without an entry: in the commits after since, and in all that no release has.
// The second finds a change that was pushed before, when its own check failed or did not run.
func check(repo, since string) error {
	files, err := tracked(repo)
	if err != nil {
		return err
	}
	var found []string
	for _, name := range files {
		text, err := os.ReadFile(filepath.Join(repo, name))
		if err != nil {
			return fmt.Errorf("read the changelog: %w", err)
		}
		found = append(found, checkText(name, string(text))...)
	}

	start, err := before(repo, since)
	if err != nil {
		return err
	}
	last, err := unreleased(repo)
	if err != nil {
		return err
	}
	for _, commits := range []string{start + "..HEAD", last} {
		missing, err := withoutEntry(repo, commits)
		if err != nil {
			return err
		}
		if missing != nil {
			found = append(found, fmt.Sprintf("no entry in the commits of \"git log %s\": add %sYYYY-MM-DD-<words>.md, see %sREADME.md\n  %s",
				commits, folder, folder, strings.Join(missing, "\n  ")))
		}
	}
	if found != nil {
		return errors.New(strings.Join(found, "\n"))
	}
	return nil
}

// tracked are the files of the changelog that Git knows.
func tracked(repo string) ([]string, error) {
	names, err := git(repo, "ls-files", "--", folder, file)
	return slices.DeleteFunc(lines(names), func(name string) bool { return name == folder+"README.md" }), err
}

// before is the commit that since names. It must be an earlier one, or the commits after it would be the wrong ones.
func before(repo, since string) (string, error) {
	commit, err := git(repo, "rev-parse", "--verify", "--end-of-options", since+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("%q is no commit here: %w", since, err)
	}
	if since == "origin/master" {
		return git(repo, "merge-base", commit, "HEAD")
	}
	if _, err := git(repo, "merge-base", "--is-ancestor", commit, "HEAD"); err != nil {
		return "", fmt.Errorf("%q is not before HEAD: %w", since, err)
	}
	return commit, nil
}

// unreleased names the commits after the last release, or all when there is none.
func unreleased(repo string) (string, error) {
	shallow, err := git(repo, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return "", err
	}
	if shallow != "false" {
		return "", errors.New("this clone has only a part of the history")
	}
	last, err := lastRelease(repo)
	if err != nil || last == (version{}) {
		return "HEAD", err
	}
	return "v" + last.String() + "..HEAD", nil
}

// withoutEntry lists the commits that need an entry, if there is no entry among them.
func withoutEntry(repo, commits string) ([]string, error) {
	entries, err := added(repo, commits)
	if err != nil || entries != nil {
		return nil, err
	}
	// A repair of the changelog needs none, and the commit of a release changes only CHANGELOG.md.
	list, err := git(repo, "log", "--no-merges", "--full-history", "--format=%an <%ae>%x09%h %s", commits,
		"--", ".", ":(exclude)"+folder, ":(exclude)"+file)
	if err != nil {
		return nil, err
	}
	var missing []string
	for _, line := range lines(list) {
		if author, commit, _ := strings.Cut(line, "\t"); author != dependabot {
			missing = append(missing, commit)
		}
	}
	return missing, nil
}

// entry is one file of the changelog, with the commit that added it.
type entry struct{ name, commit, email, author string }

// added lists the entries that HEAD has and the start of the commits does not, by name. It compares the two, because a
// branch can bring an entry again that is released already.
func added(repo, commits string) ([]entry, error) {
	args := []string{"ls-tree", "-r", "--name-only", "HEAD", "--", folder}
	if start, found := strings.CutSuffix(commits, "..HEAD"); found {
		args = []string{"diff", "--no-renames", "--diff-filter=A", "--name-only", start, "HEAD", "--", folder}
	}
	names, err := git(repo, args...)
	if err != nil {
		return nil, err
	}
	var entries []entry
	for _, name := range lines(names) {
		if name == folder+"README.md" {
			continue
		}
		from, err := git(repo, "log", "-1", "--full-history", "--no-renames", "--diff-filter=A", "--format=%H%x00%ae%x00%an",
			commits, "--", name)
		if err != nil {
			return nil, err
		}
		found := strings.SplitN(from, "\x00", 3)
		if len(found) != 3 {
			return nil, fmt.Errorf("%s is in no commit of its own, only in a merge: rename it in a new commit", name)
		}
		entries = append(entries, entry{name, found[0], found[1], found[2]})
	}
	return entries, nil
}
