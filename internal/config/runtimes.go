package config

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/pkgformat"
)

// Runtime is a program that packages need, such as an interpreter.
type Runtime struct {
	Path    string `json:"path"`
	Version string `json:"version"`
	Minimum string `json:"minimum,omitzero"`
}

var versionForm = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*$`)

// Below reports whether a version is lower than the minimum. Both are numbers with dots.
func (r Runtime) Below(version string) bool {
	if r.Minimum == "" {
		return false
	}
	have := strings.Split(version, ".")
	for i, part := range strings.Split(r.Minimum, ".") {
		own := ""
		if i < len(have) {
			own = strings.TrimLeft(have[i], "0")
		}
		part = strings.TrimLeft(part, "0")
		// Without leading zeros, the longer number is the larger one, so no number can overflow.
		if order := cmp.Or(cmp.Compare(len(own), len(part)), strings.Compare(own, part)); order != 0 {
			return order < 0
		}
	}
	return false
}

// RuntimeDir is the folder with one link for each runtime. It is first on the PATH of package programs.
func RuntimeDir(home string) string { return filepath.Join(home, "runtimes") }

func checkRuntimes(runtimes map[string]Runtime) error {
	// The names become file names, and some file systems ignore letter case.
	seen := map[string]bool{}
	for name, runtime := range runtimes {
		key := "runtimes." + name
		switch {
		case !pkgformat.ValidName(name) || seen[strings.ToLower(name)]:
			return fmt.Errorf("%q: not a valid or unique runtime name", key)
		case !filepath.IsAbs(runtime.Path):
			return fmt.Errorf("%q: %q is not an absolute path", key+".path", runtime.Path)
		case !versionForm.MatchString(runtime.Version):
			return fmt.Errorf("%q: %q is not a version", key+".version", runtime.Version)
		case runtime.Minimum != "" && !versionForm.MatchString(runtime.Minimum):
			return fmt.Errorf("%q: %q is not a version", key+".minimum", runtime.Minimum)
		}
		seen[strings.ToLower(name)] = true
	}
	return nil
}

// writeLinks makes the runtime folder hold exactly one correct link for each runtime.
func writeLinks(home string, runtimes map[string]Runtime) error {
	dir := RuntimeDir(home)
	entries, err := os.ReadDir(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist) && len(runtimes) == 0:
		return nil
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("read %s: %w", dir, err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", dir, err)
	}
	for _, entry := range entries {
		if _, ok := runtimes[entry.Name()]; !ok {
			if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
				return fmt.Errorf("remove an old runtime link: %w", err)
			}
		}
	}
	for name, runtime := range runtimes {
		link := filepath.Join(dir, name)
		if target, err := os.Readlink(link); err == nil && target == runtime.Path {
			continue
		}
		// "~" is in no runtime name, and the rename replaces the old link in one step.
		temp := link + "~"
		if err := os.Symlink(runtime.Path, temp); err != nil {
			return fmt.Errorf("link the runtime %q: %w", name, err)
		}
		if err := os.Rename(temp, link); err != nil {
			return errors.Join(fmt.Errorf("link the runtime %q: %w", name, err), os.Remove(temp))
		}
	}
	return nil
}

// LinkProblem says why the link of a runtime cannot be used, or nothing.
func LinkProblem(home, name string, runtime Runtime) string {
	link := filepath.Join(RuntimeDir(home), name)
	again := fmt.Sprintf("set it again with: beech runtime set %s <path>", name)
	target, err := os.Readlink(link)
	switch {
	case err != nil:
		return fmt.Sprintf("the runtime %q has no link %s: %s", name, link, again)
	case target != runtime.Path:
		return fmt.Sprintf("the link %s points to %q and not to %q: %s", link, target, runtime.Path, again)
	}
	if _, err := os.Stat(link); err != nil {
		return fmt.Sprintf("the program %q of the runtime %q cannot be used: %s", runtime.Path, name, again)
	}
	return ""
}

// RuntimeProblems reports wrong links, and recorded versions below their minimum.
func (c Config) RuntimeProblems(home string) []string {
	var problems []string
	for _, name := range slices.Sorted(maps.Keys(c.Runtimes)) {
		runtime := c.Runtimes[name]
		if problem := LinkProblem(home, name, runtime); problem != "" {
			problems = append(problems, problem)
		}
		if runtime.Below(runtime.Version) {
			problems = append(problems, fmt.Sprintf("the runtime %q has the version %s, below the minimum %s",
				name, runtime.Version, runtime.Minimum))
		}
	}
	dir := RuntimeDir(home)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return append(problems, fmt.Sprintf("read the runtime folder: %v", err))
	}
	for _, entry := range entries {
		if _, ok := c.Runtimes[entry.Name()]; !ok {
			problems = append(problems, fmt.Sprintf("%s is not a runtime of config.json, but it is first on PATH: remove it",
				filepath.Join(dir, entry.Name())))
		}
	}
	return problems
}
