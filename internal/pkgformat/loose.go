package pkgformat

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
)

// ErrLoose means that the folder has no marketplace file and no package manifest.
var ErrLoose = errors.New("there is no marketplace file and no package manifest")

// looseFolders hold skills of a source without a manifest.
var looseFolders = []string{"skills", ".claude/skills", ".agents/skills"}

// loose reports whether a folder without a marketplace file also is no package.
func loose(fsys fs.FS) (bool, error) {
	r := &reader{fsys: fsys, pkg: &Package{}}
	manifest, _, err := r.manifest()
	return err == nil && manifest.file == "", err
}

// ParseLoose reads the skills of a folder without a manifest as one package. name is that of the package and of its
// marketplace.
func ParseLoose(dir, name string) (Marketplace, error) {
	market := Marketplace{Name: name, Loose: true}
	if !ValidName(name) {
		return market, unsafeError{"name", name}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return market, fmt.Errorf("open marketplace folder: %w", err)
	}
	defer func() { _ = root.Close() }() // reason: the folder was only read

	pkg := Package{Name: name, Dir: "."}
	r := &reader{fsys: root.FS(), pkg: &pkg}
	if err := r.looseSkills(); err != nil {
		return market, err
	}
	if len(pkg.Items) == 0 {
		return market, errors.New("there is no marketplace file, no package manifest and no " + skillFile)
	}
	market.Packages = []Package{pkg}
	return market, nil
}

// looseSkills takes a skill at the root, or else in each folder of the root, and those of the usual folders.
func (r *reader) looseSkills() error {
	var taken []fs.FileInfo
	// take adds the skill of dir, unless a link gave it already.
	take := func(dir, name string) error {
		info, err := fs.Stat(r.fsys, path.Join(dir, skillFile))
		if err != nil || !info.Mode().IsRegular() ||
			slices.ContainsFunc(taken, func(other fs.FileInfo) bool { return os.SameFile(info, other) }) {
			return nil // reason: there is no skill
		}
		taken = append(taken, info)
		return r.skill(dir, name)
	}
	folders := looseFolders
	if r.isFile(skillFile) {
		if err := take(".", r.pkg.Name); err != nil {
			return err
		}
	} else {
		folders = slices.Concat([]string{"."}, looseFolders)
	}
	for _, folder := range folders {
		if !r.isDir(folder) {
			continue
		}
		entries, err := fs.ReadDir(r.fsys, folder)
		if err != nil {
			return fmt.Errorf("read skills folder %q: %w", folder, err)
		}
		for _, entry := range entries {
			if folder == "." && strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			if err := take(path.Join(folder, entry.Name()), entry.Name()); err != nil {
				return err
			}
		}
	}
	return nil
}
