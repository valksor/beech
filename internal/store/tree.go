package store

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	modeFile      = "100644"
	modeGroupFile = "100664" // written by old Git versions
	modeExec      = "100755"
	modeLink      = "120000"
	modeSubmodule = "160000"

	maxFiles      = 20_000
	maxTotalBytes = 200 << 20
	maxFileBytes  = 50 << 20
	maxLinkBytes  = 4096
	maxLinkDepth  = 40
	// maxPath and maxParts are more than a file system of macOS takes and than a package has. The check of a path costs
	// the square of its length.
	maxPath  = 1024
	maxParts = 64
)

// entry is one line of a commit's file list. target is set for a link.
type entry struct {
	path, mode, object, target string
	size                       int64
}

type limits struct {
	files int
	bytes int64
}

func (l *limits) add(name string, size int64) error {
	l.files++
	l.bytes += size
	switch {
	case l.files > maxFiles:
		return fmt.Errorf("more than %d files", maxFiles)
	case size > maxFileBytes:
		return fmt.Errorf("%q is larger than %d MB", name, maxFileBytes>>20)
	case l.bytes > maxTotalBytes:
		return fmt.Errorf("the files are larger than %d MB in total", maxTotalBytes>>20)
	}
	return nil
}

// fold is the form in which two paths collide on a file system that ignores letter case.
func fold(name string) string { return strings.ToLower(strings.ToUpper(name)) }

// checkPaths refuses each path that could leave the snapshot or collide with another one.
func checkPaths(entries []entry) error {
	seen := map[string]string{} // folded path to path
	folders := map[string]bool{}
	for _, file := range entries {
		switch file.mode {
		case modeFile, modeGroupFile, modeExec, modeLink, modeSubmodule:
		default:
			return fmt.Errorf("%q has the unknown file mode %s", file.path, file.mode)
		}
		if !utf8.ValidString(file.path) || strings.ContainsFunc(file.path, unicode.IsControl) {
			return fmt.Errorf("the path %q has control characters or is not UTF-8", file.path)
		}
		if len(file.path) > maxPath || strings.Count(file.path, "/") >= maxParts {
			return fmt.Errorf("the path %.100q... is longer than %d bytes or %d folders", file.path, maxPath, maxParts)
		}
		parts := strings.Split(file.path, "/")
		for i, part := range parts {
			switch {
			case part == "" && i == 0:
				return fmt.Errorf("the path %q is absolute", file.path)
			case part == "" || part == "." || part == "..":
				return fmt.Errorf("the path %q has the part %q", file.path, part)
			case strings.EqualFold(part, ".git"):
				return fmt.Errorf("the path %q has a .git part", file.path)
			}
			name, isFolder := strings.Join(parts[:i+1], "/"), i < len(parts)-1
			other, ok := seen[fold(name)]
			switch {
			case !ok:
				seen[fold(name)], folders[name] = name, isFolder
			case other != name:
				return fmt.Errorf("the paths %q and %q differ only in letter case", other, name)
			case !isFolder || !folders[name]:
				return fmt.Errorf("the path %q is in the commit twice", name)
			}
		}
	}
	return nil
}

// tree is the commit in memory, to follow links before anything is on disk.
type tree struct {
	links   map[string]string // path to target
	files   map[string]bool
	folders map[string]bool
}

func newTree(entries []entry) tree {
	t := tree{links: map[string]string{}, files: map[string]bool{}, folders: map[string]bool{".": true}}
	for _, file := range entries {
		switch file.mode {
		case modeLink:
			t.links[file.path] = file.target
		case modeSubmodule:
			continue // it is not fetched, so nothing is there
		default:
			t.files[file.path] = true
		}
		for dir := path.Dir(file.path); !t.folders[dir]; dir = path.Dir(dir) {
			t.folders[dir] = true
		}
	}
	return t
}

// checkLinks lets no step leave base, because the copy of a package folder holds nothing else.
func (t tree) checkLinks(base string) error {
	for link := range t.links {
		if base != "." && !strings.HasPrefix(link, base+"/") {
			continue
		}
		if _, err := t.resolve(link, base, 0); err != nil {
			where := "the marketplace"
			if base != "." {
				where = fmt.Sprintf("the package folder %q", base)
			}
			return fmt.Errorf("the link %q to %q %w %s", link, t.links[link], err, where)
		}
	}
	return nil
}

var (
	errLeaves   = errors.New("leaves")
	errNothing  = errors.New("points to nothing in")
	errAbsolute = errors.New("is absolute and leaves")
	errBadLink  = errors.New("is a loop or has control characters in")
)

func (t tree) resolve(link, base string, depth int) (string, error) {
	target := t.links[link]
	switch {
	case depth > maxLinkDepth || strings.ContainsFunc(target, unicode.IsControl):
		return "", errBadLink
	case path.IsAbs(target):
		return "", errAbsolute
	case target == "":
		return "", errNothing
	}
	current := path.Dir(link)
	for part := range strings.SplitSeq(target, "/") {
		switch {
		case part == "" || part == ".":
			continue
		case !t.folders[current]:
			return "", errNothing
		case part == "..":
			if current == base {
				return "", errLeaves
			}
			current = path.Dir(current)
			continue
		}
		next := path.Join(current, part)
		if _, ok := t.links[next]; ok {
			resolved, err := t.resolve(next, base, depth+1)
			if err != nil {
				return "", err
			}
			next = resolved
		} else if !t.files[next] && !t.folders[next] {
			return "", errNothing
		}
		current = next
	}
	return current, nil
}
