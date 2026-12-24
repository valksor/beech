package sandbox

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/valksor/beech/internal/catalog"
)

// linkLimit ends a chain of links that goes round.
const linkLimit = 255

// brewFolders are what a program of Homebrew uses of its prefix.
var brewFolders = []string{"Cellar", "opt", "lib", "etc", "bin"}

// guard knows the folders that no grant and no runtime can open.
type guard struct {
	beech string
	// homes are HOME and the home of the account, which a host can set apart.
	homes []string
}

func newGuard(beech string) (guard, error) {
	result := guard{beech: beech}
	home, err := os.UserHomeDir()
	if err != nil {
		return guard{}, fmt.Errorf("find the home folder: %w", err)
	}
	result.homes = []string{home}
	// reason: without an account entry there is only HOME to protect
	if account, err := user.Current(); err == nil {
		result.homes = append(result.homes, account.HomeDir)
	}
	return result, nil
}

// holdsHome reports whether the folder is a home folder or is above one.
func (g guard) holdsHome(path string) bool {
	return slices.ContainsFunc(g.homes, func(home string) bool { return catalog.Contains(path, home) })
}

// refuse says why a resolved path cannot be opened.
func (g guard) refuse(path string) error {
	switch {
	case g.holdsHome(path):
		return fmt.Errorf("%q is your home folder or holds it", path)
	case catalog.Contains(path, g.beech):
		return fmt.Errorf("%q holds the Beech home", path)
	case catalog.Contains(g.beech, path):
		return fmt.Errorf("%q is in the Beech home", path)
	}
	return nil
}

// open reports whether the project is open without a grant.
func (g guard) openProject(project string) bool {
	return project != "" && g.refuse(project) == nil
}

// CheckPath refuses a granted path that opens too much. A relative one is checked when a program starts.
func CheckPath(path, beech string) error {
	if strings.HasPrefix(path, "./") {
		return nil
	}
	if resolved, err := filepath.EvalSymlinks(beech); err == nil {
		beech = resolved
	}
	g, err := newGuard(beech)
	if err != nil {
		return err
	}
	full, err := expand(path, "")
	if err != nil {
		return err
	}
	found, err := follow(full)
	if missing(err) {
		found.path = filepath.Clean(full)
	} else if err != nil {
		return err
	}
	return g.refuse(found.path)
}

// expand makes a granted path absolute. It does not clean it, because ".." after a link leads elsewhere.
func expand(path, project string) (string, error) {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("find the home folder: %w", err)
		}
		return home + "/" + rest, nil
	}
	if rest, ok := strings.CutPrefix(path, "./"); ok {
		return project + "/" + rest, nil
	}
	return path, nil
}

// followed is a path with its links resolved, the folders that hold the links that it passed, and those links. With
// an error, path is what was resolved and left is the rest.
type followed struct {
	path    string
	links   []string
	crossed []crossing
	left    []string
}

// crossing is one link: where it is, and what it points to.
type crossing struct{ at, to string }

// follow resolves an absolute path one part at a time.
func follow(path string) (followed, error) {
	result := followed{path: "/"}
	rest := strings.Split(path, "/")
	for hops := 0; len(rest) > 0; {
		name := rest[0]
		rest = rest[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			result.path = filepath.Dir(result.path)
			continue
		}
		next := filepath.Join(result.path, name)
		info, err := os.Lstat(next)
		if err != nil {
			result.left = append([]string{name}, rest...)
			return result, fmt.Errorf("resolve %q: %w", path, err)
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			result.path = next
			continue
		}
		if hops++; hops > linkLimit {
			return followed{}, fmt.Errorf("resolve %q: too many links", path)
		}
		target, err := os.Readlink(next)
		if err != nil {
			return followed{}, fmt.Errorf("resolve %q: %w", path, err)
		}
		result.links = append(result.links, result.path)
		result.crossed = append(result.crossed, crossing{at: next, to: target})
		if filepath.IsAbs(target) {
			result.path = "/"
		}
		rest = append(strings.Split(target, "/"), rest...)
	}
	return result, nil
}

func missing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// granted resolves the paths of a grant. A path that is not there is left out. A link that the package or the agent
// can change must not choose what opens.
func (g guard) granted(limits Limits, private private) (read, write []string, err error) {
	type path struct {
		followed
		written string
		writes  bool
	}
	var found []path
	writable := []string{private.data, private.home, private.temporary.path}
	for i, written := range slices.Concat(limits.Grant.Write, limits.Grant.Read) {
		full, err := expand(written, limits.Project)
		if err != nil {
			return nil, nil, err
		}
		next := path{written: written, writes: i < len(limits.Grant.Write)}
		if next.followed, err = follow(full); missing(err) {
			continue
		} else if err != nil {
			return nil, nil, fmt.Errorf("the grant %q: %w", written, err)
		}
		if err := g.refuse(next.path); err != nil {
			return nil, nil, fmt.Errorf("the grant %q cannot open it: %w", written, err)
		}
		if next.writes {
			writable = append(writable, next.path)
		}
		found = append(found, next)
	}
	within := func(folders []string, path string) bool {
		return slices.ContainsFunc(folders, func(folder string) bool { return catalog.Contains(folder, path) })
	}
	for _, next := range found {
		inProject := limits.Project != "" && catalog.Contains(limits.Project, next.path)
		leaves := strings.HasPrefix(next.written, "./") && !inProject
		for _, link := range next.links {
			switch {
			case within(writable, link):
				return nil, nil, fmt.Errorf("the grant %q goes through a link that the package can change", next.written)
			case limits.Project != "" && catalog.Contains(limits.Project, link) && !inProject:
				leaves = true
			}
		}
		if leaves {
			return nil, nil, fmt.Errorf("the grant %q leads out of the project: name it by its full path, or with \"~/\"",
				next.written)
		}
		if next.writes {
			write = append(write, next.path)
		} else {
			read = append(read, next.path)
		}
	}
	return read, write, nil
}

// Missing says which paths of the grant are not there, so that they open nothing.
func (l Limits) Missing() []string {
	var result []string
	for _, written := range slices.Concat(l.Grant.Read, l.Grant.Write) {
		// reason: a home folder that cannot be found stops the start itself
		if full, err := expand(written, l.Project); err == nil {
			if _, err := os.Stat(full); missing(err) {
				result = append(result, fmt.Sprintf("the granted path %q is not there, so it opens nothing", written))
			}
		}
	}
	return result
}

// runtimeOf is what the runtime of a program needs: the folders of its install, or else only its file. It never opens
// a folder that a person keeps other things in.
func (g guard) runtimeOf(program string) (folders, files []string) {
	real, err := filepath.EvalSymlinks(program)
	if err != nil {
		return nil, nil // reason: a program that is not there needs no folder
	}
	bin := filepath.Dir(real)
	if prefix := brewPrefix(real); prefix != "" {
		for _, name := range brewFolders {
			folder := filepath.Join(prefix, name)
			if info, err := os.Stat(folder); err == nil && info.IsDir() && g.refuse(folder) == nil {
				folders = append(folders, folder)
			}
		}
	} else if version := filepath.Dir(bin); filepath.Base(bin) == "bin" && g.refuse(version) == nil &&
		// A folder such as ~/.cargo or ~/.local holds logins next to its programs.
		!slices.ContainsFunc(g.homes, func(home string) bool { return sameFolder(filepath.Dir(version), home) }) {
		return []string{version}, nil
	}
	if g.refuse(real) == nil {
		files = []string{real}
	}
	return folders, files
}

func brewPrefix(program string) string {
	if prefix, _, found := strings.Cut(program, "/Cellar/"); found && prefix != "" {
		return prefix
	}
	bin := filepath.Dir(program)
	if info, err := os.Stat(filepath.Join(filepath.Dir(bin), "Cellar")); err == nil && info.IsDir() &&
		filepath.Base(bin) == "bin" {
		return filepath.Dir(bin)
	}
	return ""
}

func sameFolder(a, b string) bool { return catalog.Contains(a, b) && catalog.Contains(b, a) }
