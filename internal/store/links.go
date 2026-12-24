package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// leaves reports whether a link below the folder base points out of it, or through such a point.
func (t tree) leaves(base string) bool {
	for link := range t.links {
		if strings.HasPrefix(link, base+"/") {
			if _, err := t.resolve(link, base, 0); errors.Is(err, errLeaves) {
				return true
			}
		}
	}
	return false
}

var errRound = errors.New("goes round in")

// expand gives the files of the folder base with each link that leaves it replaced by a copy of what it points to,
// which has to be in the repository. Every file that the copy gets counts against the limits.
func (t tree) expand(entries []entry, base string, copies *limits) ([]entry, error) {
	byPath := map[string]entry{}
	for _, file := range entries {
		byPath[file.path] = file
	}
	var result []entry
	add := func(file entry, at string) error {
		file.path = at
		result = append(result, file)
		return copies.add(at, file.size)
	}
	// visit puts the entry of the commit at the path at of the copy. stack are the folders that are being copied.
	var visit func(file entry, at string, stack []string) error
	visit = func(file entry, at string, stack []string) error {
		if file.mode != modeLink {
			return add(file, at)
		}
		// A link that stays in the folder stays a link. In a copied folder it would point to another place.
		if at == file.path {
			if _, err := t.resolve(file.path, base, 0); err == nil {
				return add(file, at)
			}
		}
		refuse := func(why error) error {
			return fmt.Errorf("the link %q to %q %w the repository", file.path, file.target, why)
		}
		target, err := t.resolve(file.path, ".", 0)
		if err != nil {
			return refuse(err)
		}
		if t.files[target] {
			copied := byPath[target]
			return add(copied, at)
		}
		if target == "." || strings.HasPrefix(file.path, target+"/") || slices.Contains(stack, target) {
			return refuse(errRound)
		}
		// A folder of links only gives no file, so the folder counts too.
		if err := copies.add(at, 0); err != nil {
			return err
		}
		for _, child := range entries {
			if rest, ok := strings.CutPrefix(child.path, target+"/"); ok {
				if err := visit(child, at+"/"+rest, append(stack, target)); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, file := range entries {
		if strings.HasPrefix(file.path, base+"/") {
			if err := visit(file, file.path, nil); err != nil {
				return nil, err
			}
		}
	}
	// What a link pointed to can be elsewhere now, so no link of the copy may leave it or point to nothing.
	inside := slices.Clone(result)
	for i := range inside {
		inside[i].path = strings.TrimPrefix(inside[i].path, base+"/")
	}
	if err := newTree(inside).checkLinks("."); err != nil {
		return nil, fmt.Errorf("the copy of the folder %q: %w", base, err)
	}
	return result, nil
}

// loadCommit lists a commit or a folder of one, refuses each path that is not safe, and reads where the links point.
func loadCommit(ctx context.Context, repo, commit string, content *blobs) ([]entry, tree, error) {
	entries, err := readTree(ctx, repo, commit, limits{})
	if err != nil {
		return nil, tree{}, err
	}
	if err := checkPaths(entries); err != nil {
		return nil, tree{}, err
	}
	for i, file := range entries {
		if file.mode != modeLink {
			continue
		}
		if file.size > maxLinkBytes {
			return nil, tree{}, fmt.Errorf("the link %q is too long", file.path)
		}
		target, err := content.read(file)
		if err != nil {
			return nil, tree{}, err
		}
		entries[i].target = string(target)
	}
	return entries, newTree(entries), nil
}
