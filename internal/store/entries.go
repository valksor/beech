package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/pkgformat"
)

// staged holds the packages of other repositories until their versions are known.
const staged = "remote"

// remotes are the other repositories that the entries of one candidate name. Each is read once, so that the second
// build at the approval uses what a person saw, and contacts nothing.
type remotes struct {
	dir string
	// known are the addresses that a check can contact. It is nil when a person runs the command.
	known map[string]bool
	// support is the level of the approval that a check keeps.
	support int
	// added means a new source.
	added     bool
	selection selection
	// read are the entries that are read, and chosen is the choice that state.json gets, both of the last build.
	read   map[string]bool
	chosen []string
	clones map[repository]clone
	// pins are the commits of an export by package name, and that of the source itself has the empty one. With them,
	// only these commits are read. It is nil else.
	pins map[string]string
	// failed and submodules are of the last build, by package name.
	failed     map[string]error
	submodules map[string][]string
	// downloads are kept for the second build as clones are. The other two are pins and failed for the MCP bundles.
	downloads     map[string]download
	pinnedBundles map[bundleKey]string
	failedBundles map[bundleKey]error
}

// level is that of the approval of what is read: a person approves all that this Beech can run.
func (r *remotes) level() int {
	if r.known != nil {
		return r.support
	}
	return pkgformat.Support()
}

type repository struct{ kind, address, ref, sha string }

// clone is a repository that was read. For a download, dir is its file, and commit its SHA-256.
type clone struct {
	dir, address, commit string
	err                  error
}

// reader writes the files of an entry below dest, where the parser reads them.
func (r *remotes) reader(ctx context.Context, root *os.Root, dest string, copies *limits) pkgformat.Fetch {
	r.failed, r.submodules = map[string]error{}, map[string][]string{}
	return func(name string, origin *pkgformat.Origin) (_ string, err error) {
		if !r.read[name] {
			return "", errors.New("not chosen")
		}
		if r.pins != nil && r.pins[name] == "" {
			return "", errors.New("the export has no commit of this package, because it could not be read there: " +
				"run \"beech source update\"")
		}
		if r.known != nil && !r.known[origin.Address] {
			return "", errors.New("the repository has a new address, so a check did not read it: run \"beech source update\"")
		}
		defer func() {
			if err != nil {
				r.failed[name] = err
			}
		}()
		found, ok := r.clones[repository{origin.Kind, origin.Address, origin.Ref, origin.SHA}]
		if !ok {
			return "", errors.New("the repository was not read")
		}
		if found.err != nil {
			return "", found.err
		}
		target := path.Join(staged, name)
		if origin.Kind != "" {
			err = writeDownload(root, target, found, origin.Kind, copies)
		} else {
			r.submodules[name], err = writeEntry(ctx, root, target, found, origin.Path, copies)
		}
		if err != nil {
			return "", err
		}
		origin.Commit = found.commit
		if found.address != origin.Address {
			origin.Fetched = found.address
		}
		return filepath.Join(dest, filepath.FromSlash(target)), nil
	}
}

// addresses are the ones to try, in order.
func addresses(origin *pkgformat.Origin) []string {
	if origin.GitHub == "" {
		return []string{origin.Address}
	}
	return []string{origin.Address, "git@github.com:" + origin.GitHub + ".git"}
}

// noAccess reports an answer to a request that has no login. GitHub says "not found" for a private repository.
func noAccess(err error) bool {
	return slices.ContainsFunc([]string{
		"could not read Username", "could not read Password", "terminal prompts disabled",
		"Authentication failed", "Repository not found", "returned error: 403",
	}, func(sign string) bool { return strings.Contains(err.Error(), sign) })
}

// fetchEntry gets the commit of an entry. The marketplace gives the values, so they pass the checks of a source.
func fetchEntry(
	ctx context.Context, dir string, origin *pkgformat.Origin, local bool,
) (address, commit string, err error) {
	if origin.Kind != "" {
		return fetchDownload(ctx, dir, origin)
	}
	// A marketplace from a server must not make Beech read a folder of this computer.
	if !local && strings.HasPrefix(origin.Address, "/") {
		return "", "", fmt.Errorf("%q is a folder, which only a marketplace in a folder can name", origin.Address)
	}
	if err := errors.Join(checkAddress(origin.Address), checkRef(origin.Ref)); err != nil {
		return "", "", err
	}
	var failed []error
	addresses := addresses(origin)
	if _, restricted := restrictedFetch(ctx); restricted {
		addresses = addresses[:1]
	}
	for _, address := range addresses {
		commit, err := limitedFetch(ctx, dir, address, origin.Ref, origin.SHA)
		if err == nil {
			return address, commit, nil
		}
		failed = append(failed, err)
		if !noAccess(err) {
			break
		}
	}
	return "", "", errors.Join(failed...)
}

// fetchCommit gets exactly the commit sha, or without one the tip of ref.
func fetchCommit(ctx context.Context, dir, address, ref, sha string) (string, error) {
	if sha == "" {
		return fetch(ctx, dir, address, ref, true)
	}
	// The ref can be gone while the commit stays.
	if commit, err := fetch(ctx, dir, address, sha, true); err == nil && commit == sha {
		return commit, nil
	}
	if _, restricted := restrictedFetch(ctx); restricted && strings.HasPrefix(address, "https://") {
		// Git refuses the dumb HTTP transport when depth is set. Keep remote
		// project fetches shallow so they cannot follow alternate object stores.
		return "", errors.New("the approved HTTPS Git source did not serve the pinned commit over smart HTTP")
	}
	// A server can refuse to give a commit by its name, and then it is in the history of the ref.
	if _, err := fetch(ctx, dir, address, ref, false); err != nil {
		return "", err
	}
	if found, err := runGit(ctx, "--git-dir="+dir, "rev-parse", "--verify", sha+"^{commit}"); err != nil || found != sha {
		return "", fmt.Errorf("%q has no commit %s that can be fetched", address, sha)
	}
	return sha, nil
}

// writeEntry writes one folder of the fetched commit to target, and returns the submodules that it does not have.
func writeEntry(
	ctx context.Context, root *os.Root, target string, found clone, folder string, copies *limits,
) (submodules []string, err error) {
	treeish := found.commit
	if folder != "" {
		treeish += ":" + folder
		if kind, err := runGit(ctx, "--git-dir="+found.dir, "cat-file", "-t", treeish); err != nil || kind != "tree" {
			return nil, fmt.Errorf("the repository has no folder %q", folder)
		}
	}
	content, err := openBlobs(ctx, found.dir)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, content.close()) }()
	entries, prefix, err := entryFiles(ctx, found, folder, treeish, content, copies)
	if err != nil {
		return nil, fmt.Errorf("the repository of the entry: %w", err)
	}
	for _, file := range entries {
		if file.mode == modeSubmodule {
			submodules = append(submodules, strings.TrimPrefix(file.path, prefix))
		}
	}
	name := cmp.Or(strings.TrimSuffix(prefix, "/"), ".")
	return submodules, writeTree(ctx, root, target, name, entries, content.read)
}

// entryFiles are the files of the folder of an entry, and counted against the limits. prefix is what their paths
// start with. Only a folder with links out of it needs the list of the whole repository.
func entryFiles(
	ctx context.Context, found clone, folder, treeish string, content *blobs, copies *limits,
) (_ []entry, prefix string, err error) {
	entries, files, err := loadCommit(ctx, found.dir, treeish, content)
	if err != nil {
		return nil, "", err
	}
	// The links are checked against this folder, because the copy holds nothing else.
	leaving := files.checkLinks(".")
	if leaving == nil {
		for _, file := range entries {
			if err := copies.add(file.path, file.size); err != nil {
				return nil, "", fmt.Errorf("the package copies: %w", err)
			}
		}
		return entries, "", nil
	}
	if folder == "" || !errors.Is(leaving, errLeaves) {
		return nil, "", leaving
	}
	all, whole, err := loadCommit(ctx, found.dir, found.commit, content)
	if err != nil {
		return nil, "", err
	}
	entries, err = whole.expand(all, folder, copies)
	return entries, folder + "/", err
}
