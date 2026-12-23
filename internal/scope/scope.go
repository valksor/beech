// Package scope decides which directory and which role a caller has.
package scope

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Location is a directory with all symlinks resolved.
type Location struct {
	Dir string `json:"dir"`
	// MainDir is the same directory in the main checkout, when Dir is in a linked Git worktree.
	MainDir string `json:"main_dir,omitempty"`
}

// Locate resolves dir and finds the main checkout of a linked worktree.
// It never runs Git and ignores core.worktree, GIT_DIR and GIT_WORK_TREE, because a checkout controls them.
func Locate(dir string) (Location, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return Location{}, fmt.Errorf("make %s absolute: %w", dir, err)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return Location{}, fmt.Errorf("resolve directory: %w", err)
	}
	loc := Location{Dir: real}
	for root := real; ; root = filepath.Dir(root) {
		if _, err := os.Lstat(filepath.Join(root, ".git")); err == nil {
			if main, ok := mainCheckout(root); ok {
				rel, err := filepath.Rel(root, real)
				if err != nil {
					return Location{}, fmt.Errorf("find path in worktree: %w", err)
				}
				loc.MainDir = filepath.Join(main, rel)
			}
			return loc, nil
		}
		if root == filepath.Dir(root) {
			return loc, nil
		}
	}
}

// mainCheckout returns the main checkout of the worktree at root. Both sides must name each other,
// otherwise any directory could claim the rules of another repository.
func mainCheckout(root string) (string, bool) {
	text, ok := readPointer(filepath.Join(root, ".git"))
	if !ok {
		return "", false
	}
	target, ok := strings.CutPrefix(text, "gitdir: ")
	if !ok {
		return "", false
	}
	entry, ok := resolve(root, target)
	if !ok {
		return "", false
	}
	worktrees := filepath.Dir(entry)
	gitDir := filepath.Dir(worktrees)
	if filepath.Base(worktrees) != "worktrees" || filepath.Base(gitDir) != ".git" {
		return "", false
	}
	back, ok := readPointer(filepath.Join(entry, "gitdir"))
	if !ok {
		return "", false
	}
	if back, ok = resolve(entry, back); !ok || filepath.Base(back) != ".git" || !SameDir(filepath.Dir(back), root) {
		return "", false
	}
	return filepath.Dir(gitDir), true
}

// SameDir compares directories and not path text, because macOS ignores letter case in paths.
func SameDir(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// readPointer reads a one-line file. It refuses links, pipes and large files.
func readPointer(path string) (string, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8192 {
		return "", false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return strings.TrimRight(string(data), "\r\n"), true
}

func resolve(base, path string) (string, bool) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(base, path)
	}
	real, err := filepath.EvalSymlinks(path)
	return real, err == nil
}

const (
	// DefaultRole applies when the caller gives no role.
	DefaultRole = "default"
	// RoleEnv is the environment value that a host can use instead of the flag.
	RoleEnv = "BEECH_ROLE"
)

var roleName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Role combines the role flag and the environment value. A nil value was not given.
// An error means that the caller gets nothing.
func Role(flag, env *string) (string, error) {
	if flag != nil && env != nil && *flag != *env {
		return "", fmt.Errorf("the --role flag is %q and %s is %q: use one value", *flag, RoleEnv, *env)
	}
	role := flag
	if role == nil {
		role = env
	}
	switch {
	case role == nil:
		return DefaultRole, nil
	case *role == "":
		return "", errors.New("the role is empty: give a role name, or remove the flag and " + RoleEnv)
	case !roleName.MatchString(*role):
		return "", fmt.Errorf("%q is not a valid role name", *role)
	}
	return *role, nil
}
