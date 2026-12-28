package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/pkgformat"
)

const (
	snapshotFile = "snapshot.json"
	// snapshotFormat changes with each change of what the parser stores.
	snapshotFormat = 10
)

// Snapshot is the content of snapshot.json.
type Snapshot struct {
	Format int `json:"format"`
	// Dir is where the snapshot is on disk.
	Dir     string   `json:"-"`
	ID      string   `json:"id"`
	Source  string   `json:"source"`
	Ref     string   `json:"ref,omitempty"`
	Commits []Commit `json:"commits"`
	Digest  string   `json:"digest"`
	// Support is pkgformat.Support of the Beech with which a person approved it. A check keeps that of the snapshot
	// before, and a new parse does not change it.
	Support      int                   `json:"support,omitzero"`
	Marketplace  pkgformat.Marketplace `json:"marketplace"`
	ScanWarnings []string              `json:"scan_warnings,omitempty"`
}

// Waits is what a new approval of the same commit changes, because this Beech reads or runs a package differently than
// the one that a person approved it with. Each text follows "this Beech".
func (s Snapshot) Waits() []string {
	var result []string
	for _, pkg := range s.Marketplace.Packages {
		if pkg.NoCopy {
			result = append(result, "can use the package "+pkg.Name)
		}
		result = append(result, waitingComponents(pkg)...)
		for _, handler := range pkgformat.Handlers(pkg) {
			switch what := handler.Name + " of " + pkg.Name; {
			case handler.Waits && handler.Unsupported == "":
				result = append(result, "does not run the hook "+what+", which the marketplace entry replaces")
			case handler.Waits:
				result = append(result, "can run the hook "+what)
			}
		}
	}
	return result
}

func noCopy(market string) string {
	return fmt.Sprintf("the snapshot has no copy of this package: run \"beech source update %s\"", market)
}

// Commit is one commit that the snapshot holds, or the SHA-256 of one download.
type Commit struct {
	Source string `json:"source"`
	Commit string `json:"commit"`
	// Package is set for the commit of another repository, which holds this package.
	Package string `json:"package,omitempty"`
	// Bundle means the download of an MCP bundle that the package names.
	Bundle bool `json:"bundle,omitzero"`
}

// Revision is the commit that the package is from: that of its own repository, or else that of the marketplace.
func (s Snapshot) Revision(pkg string) string {
	if i := slices.IndexFunc(s.Commits, func(c Commit) bool { return c.Package == pkg && !c.Bundle }); i >= 0 {
		return s.Commits[i].Commit
	}
	if i := slices.IndexFunc(s.Commits, func(c Commit) bool { return c.Package == "" }); i >= 0 {
		return s.Commits[i].Commit
	}
	return ""
}

// skipped are the packages that were not chosen: without them, two choices can give the same commits.
func snapshotID(commits []Commit, skipped ...string) string {
	lines := make([]string, 0, len(commits)+len(skipped))
	for _, name := range skipped {
		lines = append(lines, "not chosen "+name+"\n")
	}
	for _, commit := range commits {
		line := commit.Source + " " + commit.Commit
		if commit.Package != "" {
			line += " " + commit.Package
		}
		lines = append(lines, line+"\n")
	}
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "")))
	return hex.EncodeToString(sum[:16])
}

// build makes a snapshot of one fetched commit in the empty folder dest.
func build(
	ctx context.Context, dest, repo string, commit Commit, ref string, others *remotes, name func() (string, error),
) (result Snapshot, err error) {
	content, err := openBlobs(ctx, repo)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, content.close()) }()
	entries, files, err := readCommit(ctx, repo, commit.Commit, content)
	if err != nil {
		return result, err
	}

	root, err := os.OpenRoot(dest)
	if err != nil {
		return result, fmt.Errorf("open the snapshot folder: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()

	const unnamed = "tree" // the marketplace name is known only after the tree is on disk
	if err := writeTree(ctx, root, unnamed, ".", entries, content.read); err != nil {
		return result, err
	}
	var copies limits
	copied := map[string]bool{}
	local := strings.HasPrefix(commit.Source, "/")
	listed, renamed, err := entryOrigins(filepath.Join(dest, unnamed))
	if err != nil {
		return result, err
	}
	if err := others.prefetch(ctx, listed, renamed, local); err != nil {
		return result, err
	}
	market, err := parse(filepath.Join(dest, unnamed), others.reader(ctx, root, dest, &copies),
		expanded(ctx, root, dest, entries, files, content.read, &copies, copied), name)
	if err != nil {
		return result, err
	}
	if err := copyPackages(ctx, root, &market, commit.Commit, entries, files, content.read, &copies, copied); err != nil {
		return result, err
	}
	others.markSkipped(&market)
	if err := others.name(root, &market); err != nil {
		return result, err
	}
	if err := root.Mkdir("marketplaces", 0o700); err != nil {
		return result, fmt.Errorf("make the marketplaces folder: %w", err)
	}
	if err := root.Rename(unnamed, path.Join("marketplaces", market.Name)); err != nil {
		return result, fmt.Errorf("name the marketplace folder: %w", err)
	}

	result = Snapshot{Format: snapshotFormat, Dir: dest, Source: commit.Source, Ref: ref, Commits: []Commit{commit},
		Support: others.level(), Marketplace: market}
	for _, pkg := range market.Packages {
		if pkg.Origin != nil && pkg.Origin.Commit != "" {
			result.Commits = append(result.Commits, Commit{Source: pkg.Origin.Address, Commit: pkg.Origin.Commit, Package: pkg.Name})
		}
	}
	if err := others.openBundles(ctx, root, &result, &copies); err != nil {
		return result, err
	}
	market.Approve(result.Support)
	result.ID = snapshotID(result.Commits, result.NotChosen()...)
	if result.Digest, err = digest(dest); err != nil {
		return result, err
	}
	return result, nil
}

// save records the snapshot metadata and makes its content read-only.
func (s Snapshot) save() error {
	if err := WriteJSON(filepath.Join(s.Dir, snapshotFile), s); err != nil {
		return err
	}
	return seal(s.Dir)
}

// shortCommit is the version of a package that declares none.
func shortCommit(commit string) string { return commit[:min(12, len(commit))] }

// header is what each format of snapshot.json has, as far as a new parse needs it.
type header struct {
	Format       int      `json:"format"`
	ID           string   `json:"id"`
	Source       string   `json:"source"`
	Ref          string   `json:"ref"`
	Commits      []Commit `json:"commits"`
	Digest       string   `json:"digest"`
	Support      int      `json:"support"`
	ScanWarnings []string `json:"scan_warnings"`
	Marketplace  struct {
		Unsupported []pkgformat.Component `json:"unsupported"`
		Packages    []jsontext.Value      `json:"packages"`
	} `json:"marketplace"`
}

// storedPackage is what a new parse cannot know of a package of another repository.
type storedPackage struct {
	Name      string            `json:"name"`
	Origin    *pkgformat.Origin `json:"origin"`
	NotChosen bool              `json:"not_chosen"`
	// Unavailable is why the repository gave nothing.
	Unavailable string                `json:"unavailable"`
	Components  []pkgformat.Component `json:"components"`
}

// reparse reads the stored tree with the parser of this Beech. It adds what only the commit knew.
func reparse(dir, name string, old header) (Snapshot, error) {
	kept, listed := map[string]storedPackage{}, map[string][]pkgformat.Component{}
	for _, raw := range old.Marketplace.Packages {
		var pkg storedPackage
		if json.Unmarshal(raw, &pkg) != nil {
			continue // reason: a package of another form has nothing that this Beech can use
		}
		listed[pkg.Name] = pkg.Components
		if pkg.Origin != nil && (pkg.Origin.Commit != "" || pkg.NotChosen || pkg.Unavailable != "") {
			kept[pkg.Name] = pkg
		}
	}
	market, err := parse(filepath.Join(dir, "marketplaces", name), storedEntries(dir, name, kept),
		storedCopies(dir, name), func() (string, error) { return name, nil })
	if err != nil {
		return Snapshot{}, err
	}
	if market.Name != name || len(old.Commits) == 0 {
		return Snapshot{}, errors.New("the snapshot does not match state.json: add the source again")
	}
	for i := range market.Packages {
		pkg := &market.Packages[i]
		keepProblems(pkg, listed[pkg.Name])
		switch was, known := kept[pkg.Name]; {
		case was.NotChosen:
			skip(name, pkg)
		case pkg.Unavailable == "":
			restore(dir, name, pkg, old.Commits[0].Commit, was)
		case !known && pkg.Origin != nil:
			pkg.NoCopy = true
		}
	}
	market.Unsupported = append(market.Unsupported, submodules(old.Marketplace.Unsupported)...)
	return Snapshot{Format: snapshotFormat, ID: old.ID, Source: old.Source, Ref: old.Ref, Commits: old.Commits,
		Digest: old.Digest, Support: old.Support, Marketplace: market, ScanWarnings: old.ScanWarnings}, nil
}

// restore gives a parsed package its version again, and turns it off when the snapshot has no copy of it.
func restore(dir, market string, pkg *pkgformat.Package, commit string, kept storedPackage) {
	if pkg.Origin != nil {
		commit = pkg.Origin.Commit
		pkg.Components = append(pkg.Components, submodules(kept.Components)...)
	}
	if pkg.Version == "" {
		pkg.Version, pkg.VersionFromCommit = shortCommit(commit), true
	}
	if _, err := os.Stat(PackageDir(dir, market, pkg.Name, pkg.Version)); err != nil {
		*pkg = pkgformat.Package{Name: pkg.Name, Version: pkg.Version, Description: pkg.Description,
			Origin: pkg.Origin, Unavailable: noCopy(market), NoCopy: true}
	}
}

// submodules are known from the commit only, so a new parse takes them from the old snapshot.
func submodules(components []pkgformat.Component) []pkgformat.Component {
	return slices.DeleteFunc(slices.Clone(components), func(component pkgformat.Component) bool {
		return component.Kind != "submodule"
	})
}

// storedEntries gives the copies that the snapshot has, in place of the other repositories.
func storedEntries(dir, market string, kept map[string]storedPackage) pkgformat.Fetch {
	return func(name string, origin *pkgformat.Origin) (string, error) {
		found, ok := kept[name]
		if found.Unavailable != "" {
			return "", errors.New(found.Unavailable)
		}
		versions, err := os.ReadDir(filepath.Join(dir, "cache", market, name))
		if !ok || err != nil || len(versions) != 1 {
			return "", errors.New(noCopy(market))
		}
		origin.Commit, origin.Fetched = found.Origin.Commit, found.Origin.Fetched
		return PackageDir(dir, market, name, versions[0].Name()), nil
	}
}

// skip marks a package that was not read, with the command that reads it.
func skip(market string, pkg *pkgformat.Package) {
	pkg.NotChosen = true
	pkg.Unavailable = fmt.Sprintf("not chosen: run \"beech source choose %s --add %s\"", market, pkg.Name)
}

// markSkipped replaces the answer of the parser for the entries that were not read.
func (r *remotes) markSkipped(market *pkgformat.Marketplace) {
	for i := range market.Packages {
		if pkg := &market.Packages[i]; pkg.Origin != nil && !r.read[pkg.Name] {
			skip(market.Name, pkg)
		}
	}
}

// storedCopies gives the copy of a package that the snapshot has: its links out of the folder are files there.
func storedCopies(dir, market string) pkgformat.Local {
	return func(name, _ string) (string, error) {
		versions, err := os.ReadDir(filepath.Join(dir, "cache", market, name))
		if err != nil || len(versions) != 1 {
			return "", nil // reason: then the parser reads the marketplace folder
		}
		return PackageDir(dir, market, name, versions[0].Name()), nil
	}
}

// name moves the packages of other repositories to their versions.
func (r *remotes) name(root *os.Root, market *pkgformat.Marketplace) error {
	for i := range market.Packages {
		pkg := &market.Packages[i]
		if pkg.Origin == nil || pkg.Unavailable != "" {
			continue
		}
		if pkg.Version == "" {
			pkg.Version, pkg.VersionFromCommit = shortCommit(pkg.Origin.Commit), true
		}
		target := path.Join("cache", market.Name, pkg.Name, pkg.Version)
		if err := root.MkdirAll(path.Dir(target), 0o700); err != nil {
			return fmt.Errorf("make the folder of package %q: %w", pkg.Name, err)
		}
		if err := root.Rename(path.Join(staged, pkg.Name), target); err != nil {
			return fmt.Errorf("copy package %q: %w", pkg.Name, err)
		}
		for _, module := range r.submodules[pkg.Name] {
			pkg.Components = append(pkg.Components, pkgformat.Component{Kind: "submodule", Name: module})
		}
	}
	if err := root.RemoveAll(staged); err != nil {
		return fmt.Errorf("remove the staged packages: %w", err)
	}
	return nil
}

// readCommit lists a commit and refuses each path and link that is not safe, before anything is written.
func readCommit(ctx context.Context, repo, commit string, content *blobs) ([]entry, tree, error) {
	entries, files, err := loadCommit(ctx, repo, commit, content)
	if err != nil {
		return nil, tree{}, err
	}
	return entries, files, files.checkLinks(".")
}

// expanded stages the copy of a package folder of the marketplace that has links out of it, for the parser to read.
// The other folders are read where they are.
func expanded(
	ctx context.Context, root *os.Root, dest string, entries []entry, files tree, read func(entry) ([]byte, error),
	copies *limits, done map[string]bool,
) pkgformat.Local {
	return func(name, dir string) (string, error) {
		if dir == "." || !files.folders[dir] || !files.leaves(dir) {
			return "", nil
		}
		own, err := files.expand(entries, dir, copies)
		if err != nil {
			return "", fmt.Errorf("package %q: %w", name, err)
		}
		target := path.Join(staged, name)
		if err := writeTree(ctx, root, target, dir, own, read); err != nil {
			return "", fmt.Errorf("copy package %q: %w", name, err)
		}
		done[name] = true
		return filepath.Join(dest, filepath.FromSlash(target)), nil
	}
}

// copyPackages makes the real copy of each package folder, and completes what the parser cannot know.
func copyPackages(
	ctx context.Context, root *os.Root, market *pkgformat.Marketplace, commit string,
	entries []entry, files tree, read func(entry) ([]byte, error), copies *limits, copied map[string]bool,
) error {
	for i := range market.Packages {
		pkg := &market.Packages[i]
		if pkg.Unavailable != "" || pkg.Origin != nil {
			continue
		}
		// A file system that ignores letter case can find a folder that the commit names differently.
		if !files.folders[pkg.Dir] {
			*pkg = pkgformat.Package{Name: pkg.Name, Version: pkg.Version, Description: pkg.Description,
				Unavailable: fmt.Sprintf("the commit has no folder %q", pkg.Dir)}
			continue
		}
		if pkg.Version == "" {
			pkg.Version, pkg.VersionFromCommit = shortCommit(commit), true
		}
		target := path.Join("cache", market.Name, pkg.Name, pkg.Version)
		if copied[pkg.Name] {
			if err := root.MkdirAll(path.Dir(target), 0o700); err != nil {
				return fmt.Errorf("make the folder of package %q: %w", pkg.Name, err)
			}
			if err := root.Rename(path.Join(staged, pkg.Name), target); err != nil {
				return fmt.Errorf("copy package %q: %w", pkg.Name, err)
			}
			continue
		}
		var own []entry
		for _, file := range entries {
			if pkg.Dir == "." || strings.HasPrefix(file.path, pkg.Dir+"/") {
				// Packages can share files, so the copies have their own limit.
				if err := copies.add(file.path, file.size); err != nil {
					return fmt.Errorf("the package copies: %w", err)
				}
				own = append(own, file)
			}
		}
		if err := writeTree(ctx, root, target, pkg.Dir, own, read); err != nil {
			return fmt.Errorf("copy package %q: %w", pkg.Name, err)
		}
	}
	for _, file := range entries {
		if file.mode == modeSubmodule {
			market.Unsupported = append(market.Unsupported, pkgformat.Component{Kind: "submodule", Name: file.path})
		}
	}
	return nil
}

// writeTree makes links last and each name once: a file system can treat two names as one, as with Unicode forms.
func writeTree(
	ctx context.Context, root *os.Root, dir, prefix string, entries []entry, read func(entry) ([]byte, error),
) error {
	if err := root.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("make folder %q: %w", dir, err)
	}
	made := map[string]bool{dir: true}
	var mkdir func(string) error
	mkdir = func(name string) error {
		if made[name] {
			return nil
		}
		if err := mkdir(path.Dir(name)); err != nil {
			return err
		}
		made[name] = true
		return root.Mkdir(name, 0o700)
	}
	target := func(file entry) string {
		if prefix == "." {
			return path.Join(dir, file.path)
		}
		return path.Join(dir, strings.TrimPrefix(file.path, prefix+"/"))
	}
	for _, file := range entries {
		if file.mode == modeSubmodule {
			continue
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("write the snapshot: %w", err)
		}
		name := target(file)
		if err := mkdir(path.Dir(name)); err != nil {
			return fmt.Errorf("make the folder of %q: %w", file.path, err)
		}
		if file.mode == modeLink {
			continue
		}
		data, err := read(file)
		if err != nil {
			return err
		}
		if err := writeFile(root, name, file.mode == modeExec, data); err != nil {
			return fmt.Errorf("write %q: %w", file.path, err)
		}
	}
	for _, file := range entries {
		if file.mode != modeLink {
			continue
		}
		if err := root.Symlink(file.target, target(file)); err != nil {
			return fmt.Errorf("write the link %q: %w", file.path, err)
		}
	}
	return nil
}

func writeFile(root *os.Root, name string, executable bool, data []byte) (err error) {
	mode := os.FileMode(0o600)
	if executable {
		mode = 0o700
	}
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	_, err = file.Write(data)
	return err
}

// File is what a snapshot records of one file: its mode, and the SHA-256 of its content or link target.
type File struct {
	Mode, Sum string
	// Target is set for a link.
	Target string
}

// Executable reports whether the file can run.
func (f File) Executable() bool { return f.Mode == modeExec }

// fileList reads the files below dir by their path.
func fileList(dir string) (map[string]File, error) {
	files := map[string]File{}
	err := filepath.WalkDir(dir, func(name string, found fs.DirEntry, err error) error {
		if err != nil || found.IsDir() {
			return err
		}
		relative, err := filepath.Rel(dir, name)
		if err != nil {
			return err
		}
		sum := sha256.New()
		file := File{Mode: modeFile}
		switch {
		case found.Type()&fs.ModeSymlink != 0:
			file.Mode = modeLink
			if file.Target, err = os.Readlink(name); err != nil {
				return err
			}
			sum.Write([]byte(file.Target))
		case !found.Type().IsRegular():
			// Opening a pipe would wait for a writer.
			return fmt.Errorf("%s is not a file or a link", name)
		default:
			info, err := found.Info()
			if err != nil {
				return err
			}
			if info.Mode()&0o100 != 0 {
				file.Mode = modeExec
			}
			if err := hashFile(sum, name); err != nil {
				return err
			}
		}
		file.Sum = hex.EncodeToString(sum.Sum(nil))
		files[filepath.ToSlash(relative)] = file
		return nil
	})
	return files, err
}

// digest is the SHA-256 of the sorted lines "<mode> <sha256 of content or link target> <path>", without snapshot.json.
func digest(dir string) (string, error) {
	files, err := fileList(dir)
	if err != nil {
		return "", fmt.Errorf("compute the content digest: %w", err)
	}
	delete(files, snapshotFile)
	lines := make([]string, 0, len(files))
	for name, file := range files {
		lines = append(lines, fmt.Sprintf("%s %s %s\n", file.Mode, file.Sum, name))
	}
	slices.Sort(lines)
	total := sha256.Sum256([]byte(strings.Join(lines, "")))
	return hex.EncodeToString(total[:]), nil
}

func hashFile(into io.Writer, name string) (err error) {
	file, err := os.Open(name)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	_, err = io.Copy(into, file)
	return err
}

// seal makes the content read-only. The root folder is sealed after it has its final name.
func seal(dir string) error {
	err := filepath.WalkDir(dir, func(name string, found fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case name == dir || found.Type()&fs.ModeSymlink != 0:
			return nil
		case found.IsDir():
			return os.Chmod(name, 0o555)
		}
		info, err := found.Info()
		if err != nil {
			return err
		}
		if info.Mode()&0o100 != 0 {
			return os.Chmod(name, 0o555)
		}
		return os.Chmod(name, 0o444)
	})
	if err != nil {
		return fmt.Errorf("make the snapshot read-only: %w", err)
	}
	return nil
}

// removeAll removes a folder that can hold read-only folders.
func removeAll(dir string) error {
	err := filepath.WalkDir(dir, func(name string, found fs.DirEntry, err error) error {
		if err != nil || !found.IsDir() {
			return err
		}
		return os.Chmod(name, 0o700)
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("open %s for removal: %w", dir, err)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove %s: %w", dir, err)
	}
	return nil
}
