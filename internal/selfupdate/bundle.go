package selfupdate

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	maxExpanded  = 512 << 20
	maxMembers   = 4096
	noticesDir   = "libexec/ripwire/notices"
	noticesIndex = "libexec/ripwire/NOTICE-INVENTORY"
	versionFile  = "VERSION"
)

// This is the sorted list of paths in scripts/ripwire-notices for Ripwire 0.7.3.
// The first Beech archives with that scanner did not include a notice inventory.
const legacyNotices = "e3e4587ab22b05ed1a66d108915d9443775bd99c74493cbeaf1ba670a5c66a2d"

var bundleFiles = map[string]fs.FileMode{
	"beech":                        0o755,
	"LICENSE":                      0o644,
	"THIRD_PARTY_NOTICES.md":       0o644,
	"libexec/ripwire/ripwire":      0o755,
	"libexec/ripwire/LICENSE":      0o644,
	noticesDir + "/THIRD_PARTY.md": 0o644,
}

func validBundlePath(name string) bool {
	return name != "." && len(name) <= 1024 && fs.ValidPath(name) && !strings.ContainsAny(name, "\\\x00\r\n")
}

func bundleMode(name string, directory bool) (fs.FileMode, bool) {
	if mode, required := bundleFiles[name]; required {
		return mode, !directory
	}
	switch name {
	case versionFile, noticesIndex:
		return 0o644, !directory
	case "libexec", "libexec/ripwire", noticesDir:
		return 0o755, directory
	}
	if strings.HasPrefix(name, noticesDir+"/") {
		if directory {
			return 0o755, true
		}
		return 0o644, true
	}
	return 0, false
}

func checkBundle(dir string) error {
	found := map[string]bool{}
	var noticeFiles, noticeFolders []string
	err := fs.WalkDir(os.DirFS(dir), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == "." && entry.IsDir() {
			return nil
		}
		mode, allowed := bundleMode(name, entry.IsDir())
		if !validBundlePath(name) || !allowed || (!entry.IsDir() && !entry.Type().IsRegular()) {
			return fmt.Errorf("unexpected path %q in the Beech bundle", name)
		}
		if len(found) == maxMembers {
			return errors.New("the Beech bundle contains too many entries")
		}
		if mode&0o111 != 0 && !entry.IsDir() {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if info.Mode()&0o111 == 0 {
				return fmt.Errorf("%q is not executable", name)
			}
		}
		found[name] = true
		if relative, within := strings.CutPrefix(name, noticesDir+"/"); within {
			if entry.IsDir() {
				noticeFolders = append(noticeFolders, relative)
			} else {
				noticeFiles = append(noticeFiles, relative)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for name := range bundleFiles {
		if !found[name] {
			return fmt.Errorf("the Beech bundle is missing %q", name)
		}
	}
	return checkNotices(dir, noticeFiles, noticeFolders)
}

func checkNotices(dir string, files, folders []string) error {
	slices.Sort(files)
	for _, folder := range folders {
		prefix := folder + "/"
		next, _ := slices.BinarySearch(files, prefix)
		if next == len(files) || !strings.HasPrefix(files[next], prefix) {
			return fmt.Errorf("unexpected empty directory %q in the Ripwire notices", folder)
		}
	}
	want := strings.Join(files, "\n") + "\n"
	index, err := os.Open(filepath.Join(dir, noticesIndex))
	if errors.Is(err, os.ErrNotExist) {
		if fmt.Sprintf("%x", sha256.Sum256([]byte(want))) == legacyNotices {
			return nil
		}
		return errors.New("the Ripwire notices do not match the legacy bundle inventory")
	}
	if err != nil {
		return err
	}
	defer func() { _ = index.Close() }() // reason: it is only read
	data, err := io.ReadAll(io.LimitReader(index, int64(len(want))+1))
	if err != nil {
		return err
	}
	if string(data) != want {
		return errors.New("files are missing from or extra to the Ripwire notice inventory")
	}
	return nil
}

func unpackBundle(reader io.Reader, dir string) error {
	zip, err := gzip.NewReader(reader)
	if err != nil {
		return err
	}
	defer func() { _ = zip.Close() }() // reason: reading through the footer checks the gzip stream
	limited := &io.LimitedReader{R: zip, N: maxExpanded + 1}
	archive := tar.NewReader(limited)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }() // reason: the root is only a directory handle

	seen := map[string]bool{}
	var expanded int64
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if len(seen) == maxMembers {
			return errors.New("the Beech archive contains too many entries")
		}
		// The tar reader reports the logical size of sparse entries.
		if header.Size < 0 || header.Size > maxExpanded-expanded {
			return errors.New("unpacked Beech files exceed the size limit")
		}
		expanded += header.Size
		if err := unpackMember(root, archive, header, seen); err != nil {
			return err
		}
	}
	if _, err := io.Copy(io.Discard, limited); err != nil {
		return err
	}
	if limited.N == 0 {
		return errors.New("unpacked Beech archive exceeds the size limit")
	}
	if err := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || name == "." || !entry.IsDir() {
			return err
		}
		return root.Chmod(filepath.FromSlash(name), 0o755)
	}); err != nil {
		return err
	}
	return checkBundle(dir)
}

func unpackMember(root *os.Root, data io.Reader, header *tar.Header, seen map[string]bool) error {
	directory := header.Typeflag == tar.TypeDir
	name := header.Name
	if directory {
		name = strings.TrimSuffix(name, "/")
	}
	if !validBundlePath(name) {
		return fmt.Errorf("invalid Beech archive path %q", header.Name)
	}
	key := strings.ToLower(name)
	if seen[key] {
		return fmt.Errorf("duplicate Beech archive path %q", name)
	}
	seen[key] = true
	mode, allowed := bundleMode(name, directory)
	if !allowed || (!directory && header.Typeflag != tar.TypeReg) {
		return fmt.Errorf("unexpected Beech archive member %q", name)
	}
	if directory {
		return root.MkdirAll(filepath.FromSlash(name), mode)
	}
	if err := root.MkdirAll(filepath.FromSlash(path.Dir(name)), 0o755); err != nil {
		return err
	}
	file, err := root.OpenFile(filepath.FromSlash(name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.CopyN(file, data, header.Size)
	if err == nil {
		err = file.Chmod(mode)
	}
	return errors.Join(err, file.Close())
}
