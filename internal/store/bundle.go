package store

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/pkgformat"
)

// bundleKey names one bundle of a package.
type bundleKey struct{ pkg, name string }

// openBundles puts the files of each MCP bundle into the copy of its package, so that the approval and the scan have
// them. The snapshot gets one commit for each bundle from an address.
func (r *remotes) openBundles(ctx context.Context, root *os.Root, snapshot *Snapshot, copies *limits) error {
	r.failedBundles = map[bundleKey]error{}
	changed := map[string]bool{}
	market := snapshot.Marketplace
	for i := range market.Packages {
		pkg := &market.Packages[i]
		if pkg.Unavailable != "" {
			continue
		}
		folder := path.Join("cache", market.Name, pkg.Name, pkg.Version)
		// The parser takes these files for those of a bundle that Beech has opened.
		if _, err := root.Lstat(path.Join(folder, pkgformat.BundlesFolder)); !errors.Is(err, fs.ErrNotExist) {
			return errors.Join(fmt.Errorf("the package %q has a folder %q, which only Beech may make", pkg.Name,
				pkgformat.BundlesFolder), err)
		}
		opened, commits, err := r.openBundlesOf(ctx, root, folder, pkg, copies)
		if err != nil {
			return err
		}
		snapshot.Commits = append(snapshot.Commits, commits...)
		if opened {
			changed[pkg.Name] = true
		}
	}
	if len(changed) == 0 {
		return nil
	}
	return snapshot.readAgain(changed)
}

// openBundlesOf opens those of one package. A bundle that cannot be opened keeps the reason.
func (r *remotes) openBundlesOf(
	ctx context.Context, root *os.Root, folder string, pkg *pkgformat.Package, copies *limits,
) (opened bool, commits []Commit, err error) {
	done := map[string]bool{}
	for i := range pkg.Components {
		component := &pkg.Components[i]
		if !component.UntriedBundle() || r.untouched(component.Name) {
			continue
		}
		if done[component.Name] {
			component.Declaration = pkgformat.BundleProblem(errors.New("the package names the bundle twice"))
			continue
		}
		done[component.Name] = true
		sum, err := r.unpackBundle(ctx, root, folder, pkg.Name, component.Name, copies)
		switch {
		case ctx.Err() != nil:
			return false, nil, fmt.Errorf("read the MCP bundles: %w", ctx.Err())
		case err != nil:
			r.failedBundles[bundleKey{pkg.Name, component.Name}] = err
			component.Declaration = pkgformat.BundleProblem(err)
			// What was written before the failure must not count.
			if err := root.RemoveAll(path.Join(folder, pkgformat.BundleFolder(component.Name))); err != nil {
				return false, nil, fmt.Errorf("remove a part of an MCP bundle: %w", err)
			}
			continue
		case sum != "":
			commits = append(commits, Commit{Source: component.Name, Commit: sum, Package: pkg.Name, Bundle: true})
		}
		opened = true
	}
	return opened, commits, nil
}

// waitingComponents is what a new approval changes for the servers and options of a package, as Waits says it.
func waitingComponents(pkg pkgformat.Package) (result []string) {
	for _, component := range pkg.Components {
		switch {
		case component.UntriedBundle():
			result = append(result, "can open the MCP bundle "+component.Name+" of "+pkg.Name)
		case component.Waits && component.Kind == pkgformat.KindOption:
			result = append(result, "can use the option "+component.Name+" of "+pkg.Name+" with several values")
		case component.Waits && component.Kind == pkgformat.KindLanguage:
			result = append(result, "can run the language server "+component.Name+" of "+pkg.Name)
		case component.Waits:
			result = append(result, "can run the MCP server "+component.Name+" of "+pkg.Name+", which is from a bundle")
		}
	}
	return result
}

// untouched is true for an address that a check does not know: a person approves it first.
func (r *remotes) untouched(name string) bool {
	return r.known != nil && strings.Contains(name, "://") && !r.known[name]
}

// unpackBundle returns the SHA-256 of a bundle from an address. One from the package itself needs none, because the
// commit covers it.
func (r *remotes) unpackBundle(
	ctx context.Context, root *os.Root, folder, pkg, name string, copies *limits,
) (sum string, err error) {
	file, sum, err := r.bundleFile(ctx, root, folder, bundleKey{pkg, name})
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return "", fmt.Errorf("open the bundle: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("the bundle is not a file")
	}
	target := path.Join(folder, pkgformat.BundleFolder(name))
	// A bundle that is refused must not use up what the others can have.
	used := *copies
	if err := unpackZip(root, target, file, info.Size(), &used, false); err != nil {
		return "", err
	}
	*copies = used
	manifest, err := root.ReadFile(path.Join(target, pkgformat.BundleManifest))
	if err != nil {
		return "", fmt.Errorf("the bundle has no %s", pkgformat.BundleManifest)
	}
	if program := pkgformat.BundleProgram(manifest); program != "" {
		return sum, makeExecutable(root, path.Join(target, program))
	}
	return sum, nil
}

// bundleFile opens the archive, and gives its SHA-256 if it is from an address.
func (r *remotes) bundleFile(
	ctx context.Context, root *os.Root, folder string, bundle bundleKey,
) (file *os.File, sum string, err error) {
	name := bundle.name
	if strings.Contains(name, "://") {
		pinned := r.pinnedBundles[bundle]
		if r.pins != nil && pinned == "" {
			return nil, "", errors.New("the export has no content of this bundle, because it could not be read there: " +
				"run \"beech source update\"")
		}
		var saved string
		if saved, sum, err = r.get(ctx, name); err != nil {
			return nil, "", err
		}
		if r.pins != nil && sum != pinned {
			return nil, "", errors.New("the address gives other content now than the export says")
		}
		file, err = os.Open(saved)
	} else {
		if !strings.HasPrefix(name, "./") || strings.Contains(name, `\`) || slices.Contains(strings.Split(name, "/"), "..") {
			return nil, "", errors.New("the path must start with \"./\" and stay in the package")
		}
		file, err = root.Open(path.Join(folder, name))
	}
	if err != nil {
		return nil, "", fmt.Errorf("open the bundle: %w", err)
	}
	return file, sum, nil
}

// readAgain reads the packages that got files after they were read. The others stay as they are.
func (s Snapshot) readAgain(changed map[string]bool) error {
	data, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("encode the snapshot: %w", err)
	}
	var old header
	if err := json.Unmarshal(data, &old); err != nil {
		return fmt.Errorf("read the snapshot again: %w", err)
	}
	again, err := reparse(s.Dir, s.Marketplace.Name, old)
	if err != nil {
		return fmt.Errorf("read the packages with MCP bundles again: %w", err)
	}
	if len(again.Marketplace.Packages) != len(s.Marketplace.Packages) {
		return errors.New("the packages with MCP bundles cannot be read again")
	}
	for i, pkg := range again.Marketplace.Packages {
		if changed[pkg.Name] {
			s.Marketplace.Packages[i] = pkg
		}
	}
	return nil
}

// keepProblems gives each bundle that could not be opened the reason again, which only the build knew.
func keepProblems(pkg *pkgformat.Package, old []pkgformat.Component) {
	for i := range pkg.Components {
		component := &pkg.Components[i]
		if !component.UntriedBundle() {
			continue
		}
		for _, was := range old {
			if was.Kind == component.Kind && was.Name == component.Name && was.Declaration != nil {
				component.Declaration = was.Declaration
				break
			}
		}
	}
}
