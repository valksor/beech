package store

import (
	"cmp"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/Masterminds/semver/v3"

	"github.com/valksor/beech/internal/pkgformat"
)

// fetchDownload gets the archive of an entry to the file name. address is what gave it, and sum its SHA-256.
func fetchDownload(ctx context.Context, name string, origin *pkgformat.Origin) (address, sum string, err error) {
	address = origin.Address
	integrity := ""
	if origin.Kind == pkgformat.KindNPM && origin.Ref != "" {
		if policy, restricted := restrictedFetch(ctx); restricted {
			address = policy.archives[[2]string{origin.Address, origin.Ref}]
			if address == "" {
				return "", "", errFetchDestination
			}
		} else if address, integrity, err = npmTarball(ctx, name+".json", origin); err != nil {
			return "", "", err
		}
	}
	if sum, err = save(ctx, address, name); err != nil {
		return "", "", err
	}
	if integrity != "" {
		if err := checkIntegrity(name, integrity); err != nil {
			return "", "", fmt.Errorf("%q: %w", address, err)
		}
	}
	if origin.SHA != "" && sum != origin.SHA {
		return "", "", fmt.Errorf("%q gives other content than it has to: its SHA-256 is %s and not %s", address, sum, origin.SHA)
	}
	return address, sum, nil
}

// npmVersions is what a registry says about a package.
type npmVersions struct {
	Tags     map[string]string     `json:"dist-tags"`
	Versions map[string]npmRelease `json:"versions"`
}

type npmRelease struct {
	Deprecated any `json:"deprecated"`
	Dist       struct {
		Tarball   string `json:"tarball"`
		Integrity string `json:"integrity"`
	} `json:"dist"`
}

// npmTarball asks the registry for the version that an entry wants. No setting and no login of npm is used.
func npmTarball(ctx context.Context, name string, origin *pkgformat.Origin) (address, integrity string, err error) {
	page := origin.Address
	// The name of a package with a scope is one part of the path.
	if at := strings.LastIndex(page, "/@"); at >= 0 {
		page = page[:at+1] + strings.Replace(page[at+1:], "/", "%2f", 1)
	}
	if _, err := save(ctx, page, name); err != nil {
		return "", "", err
	}
	data, err := os.ReadFile(name)
	if err != nil {
		return "", "", fmt.Errorf("read the answer of the registry: %w", err)
	}
	var found npmVersions
	if err := json.Unmarshal(data, &found); err != nil {
		return "", "", fmt.Errorf("the answer of %q is not that of a registry: %w", page, err)
	}
	version, err := found.pick(origin.Ref)
	if err != nil {
		return "", "", fmt.Errorf("%q: %w", origin.Address, err)
	}
	dist := found.Versions[version].Dist
	if dist.Tarball == "" || dist.Integrity == "" {
		return "", "", fmt.Errorf("%q gives no tarball with an integrity value for the version %s", origin.Address, version)
	}
	return dist.Tarball, dist.Integrity, nil
}

// pick chooses as npm does: a version or a tag, else the latest one if it is in the range, else the highest one.
func (n npmVersions) pick(wanted string) (string, error) {
	if _, ok := n.Versions[wanted]; ok {
		return wanted, nil
	}
	latest := n.Tags["latest"]
	if version, ok := n.Tags[wanted]; ok {
		if _, ok := n.Versions[version]; ok {
			return version, nil
		}
	}
	allowed, err := semver.NewConstraint(wanted)
	if err != nil {
		return "", fmt.Errorf("the package has no version or tag %q", wanted)
	}
	type candidate struct {
		name       string
		version    *semver.Version
		deprecated bool
	}
	var fits []candidate
	for name, about := range n.Versions {
		version, err := semver.StrictNewVersion(name)
		if err != nil || !allowed.Check(version) {
			continue
		}
		if name == latest {
			return name, nil
		}
		old := about.Deprecated != nil && about.Deprecated != false && about.Deprecated != ""
		fits = append(fits, candidate{name, version, old})
	}
	if len(fits) == 0 {
		return "", fmt.Errorf("the package has no version in the range %q", wanted)
	}
	best := slices.MaxFunc(fits, func(a, b candidate) int {
		if a.deprecated != b.deprecated {
			if a.deprecated {
				return -1
			}
			return 1
		}
		return cmp.Or(a.version.Compare(b.version), strings.Compare(a.name, b.name))
	})
	return best.name, nil
}

// checkIntegrity compares a file with the SHA-512 that the registry gives for it.
func checkIntegrity(name, integrity string) (err error) {
	file, err := os.Open(name)
	if err != nil {
		return fmt.Errorf("read the download: %w", err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	hash := sha512.New()
	if _, err := io.Copy(hash, file); err != nil {
		return fmt.Errorf("read the download: %w", err)
	}
	sum := base64.StdEncoding.EncodeToString(hash.Sum(nil))
	strong := false
	for value := range strings.FieldsSeq(integrity) {
		// Options can follow a "?".
		value, _, _ = strings.Cut(value, "?")
		if given, ok := strings.CutPrefix(value, "sha512-"); ok {
			if given == sum {
				return nil
			}
			strong = true
		}
	}
	if !strong {
		return errors.New("the registry gives no SHA-512 for the package")
	}
	return errors.New("the download does not have the SHA-512 that the registry gives")
}

// writeDownload unpacks the archive of an entry to the folder target.
func writeDownload(root *os.Root, target string, found clone, kind string, copies *limits) (err error) {
	// What is refused must not use up what the others can have, and leaves nothing behind.
	before := *copies
	defer func() {
		if err != nil {
			*copies = before
			err = errors.Join(err, root.RemoveAll(target))
		}
	}()
	file, err := os.Open(found.dir)
	if err != nil {
		return fmt.Errorf("open the download: %w", err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	if kind == pkgformat.KindNPM {
		if err := unpackTarball(root, target, file, copies); err != nil {
			return err
		}
		return checkDependencies(root, target)
	}
	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("open the download: %w", err)
	}
	return unpackZip(root, target, file, info.Size(), copies, true)
}

// checkDependencies refuses a package that npm would have to complete. Beech runs no npm.
func checkDependencies(root *os.Root, target string) error {
	data, err := root.ReadFile(path.Join(target, "package.json"))
	if err != nil {
		return errors.New("the tarball has no package.json, so it is not a package of npm")
	}
	var about struct {
		Dependencies map[string]any `json:"dependencies"`
	}
	if err := json.Unmarshal(data, &about); err != nil {
		return fmt.Errorf("package.json: %w", err)
	}
	var missing []string
	for name := range about.Dependencies {
		if info, err := root.Stat(path.Join(target, "node_modules", name)); err != nil || !info.IsDir() {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return fmt.Errorf("it needs packages that Beech does not install: %s", strings.Join(missing, ", "))
	}
	return nil
}
