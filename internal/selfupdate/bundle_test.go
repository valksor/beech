package selfupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type member struct {
	name string
	data string
	kind byte
}

func releaseMembers(version, program string) []member {
	files := []member{
		{name: "beech", data: program},
		{name: "LICENSE", data: "Beech license"},
		{name: "THIRD_PARTY_NOTICES.md", data: "Beech notices"},
		{name: "libexec/ripwire/", kind: tar.TypeDir},
		{name: "libexec/ripwire/ripwire", data: "Ripwire"},
		{name: "libexec/ripwire/LICENSE", data: "Ripwire license"},
		{name: "libexec/ripwire/notices/THIRD_PARTY.md", data: "Ripwire notices"},
		{name: "libexec/ripwire/notices/third_party/deps/tree_sitter/LICENSE", data: "Tree-sitter license"},
		{name: noticesIndex, data: "THIRD_PARTY.md\nthird_party/deps/tree_sitter/LICENSE\n"},
	}
	if version != "" {
		files = append(files, member{name: "VERSION", data: version + "\n"})
	}
	return files
}

func releaseArchive(t *testing.T, files []member) []byte {
	t.Helper()
	var out bytes.Buffer
	compressed := gzip.NewWriter(&out)
	archive := tar.NewWriter(compressed)
	for _, file := range files {
		if err := file.addTo(archive); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(archive.Close(), compressed.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func (file member) addTo(archive *tar.Writer) error {
	kind := file.kind
	if kind == 0 {
		kind = tar.TypeReg
	}
	header := tar.Header{Name: file.name, Size: int64(len(file.data)), Mode: 0o7777, Typeflag: kind}
	if kind == tar.TypeSymlink || kind == tar.TypeLink {
		header.Linkname = "../outside"
	}
	if err := archive.WriteHeader(&header); err != nil {
		return err
	}
	_, err := io.WriteString(archive, file.data)
	return err
}

func TestLegacyNoticeInventory(t *testing.T) {
	t.Parallel()
	var files []member
	for _, file := range releaseMembers("", "Beech") {
		if !strings.HasPrefix(file.name, noticesDir+"/") && file.name != noticesIndex {
			files = append(files, file)
		}
	}
	src := os.DirFS("../../scripts/ripwire-notices")
	if err := fs.WalkDir(src, ".", func(name string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			files = append(files, member{name: noticesDir + "/" + name, data: "notice"})
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := unpackBundle(bytes.NewReader(releaseArchive(t, files)), dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, noticesDir, "third_party/deps/tree_sitter/LICENSE")); err != nil {
		t.Fatal(err)
	}
	if err := checkBundle(dir); err == nil {
		t.Fatal("accepted a legacy bundle with a missing license")
	}
}

func TestBundleLayouts(t *testing.T) {
	t.Parallel()
	for version, name := range map[string]string{"": "without VERSION", "1.2.3": "with VERSION"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			archive := releaseArchive(t, releaseMembers(version, "Beech"))
			if err := unpackBundle(bytes.NewReader(archive), dir); err != nil {
				t.Fatal(err)
			}
			for path, mode := range map[string]fs.FileMode{"beech": 0o755, "LICENSE": 0o644, "libexec/ripwire": 0o755, "libexec/ripwire/ripwire": 0o755} {
				info, err := os.Stat(filepath.Join(dir, path))
				if err != nil {
					t.Fatal(err)
				}
				if info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 || info.Mode().Perm() != mode {
					t.Errorf("%s: wrong file mode %s", path, info.Mode())
				}
			}
			if err := os.WriteFile(filepath.Join(dir, "unrelated"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := checkBundle(dir); err == nil {
				t.Fatal("accepted a directory with unrelated files")
			}
		})
	}
}

func TestBundleRejectsChangedNoticeInventory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := unpackBundle(bytes.NewReader(releaseArchive(t, releaseMembers("", "Beech"))), dir); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(dir, noticesDir, "my-notes.txt")
	if err := os.WriteFile(extra, []byte("my notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkBundle(dir); err == nil {
		t.Fatal("accepted user data as part of the Ripwire notice inventory")
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, noticesDir, "third_party/deps/tree_sitter/LICENSE")); err != nil {
		t.Fatal(err)
	}
	if err := checkBundle(dir); err == nil {
		t.Fatal("accepted a bundle with a missing license")
	}
}

func TestBundleRejectsUnsafeMembers(t *testing.T) {
	t.Parallel()
	for _, file := range []member{
		{name: "../outside", data: "traversal"},
		{name: "libexec/ripwire/notices/alias", kind: tar.TypeSymlink},
		{name: "libexec/ripwire/notices/alias", kind: tar.TypeLink},
		{name: "libexec/ripwire/notices/device", kind: tar.TypeFifo},
		{name: "libexec/ripwire/notices/line\nbreak", data: "ambiguous inventory name"},
		{name: "LICENSE", data: "duplicate"},
		{name: "libexec/ripwire/notices/third_party.md", data: "case alias"},
	} {
		t.Run(fmt.Sprintf("%s-%d", file.name, file.kind), func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "bundle")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			files := append(releaseMembers("", "Beech"), file)
			archive := releaseArchive(t, files)
			if err := unpackBundle(bytes.NewReader(archive), dir); err == nil {
				t.Fatal("accepted an unsafe tar entry")
			}
			if _, err := os.Stat(filepath.Join(root, "outside")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("outside path: %v", err)
			}
		})
	}
	dir := t.TempDir()
	archive := releaseArchive(t, []member{{name: "beech", data: "Beech"}})
	if err := unpackBundle(bytes.NewReader(archive), dir); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("accepted an incomplete bundle: %v", err)
	}
}

func TestBundleMemberCopiesOnlyItsDeclaredSize(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	header := &tar.Header{Name: "beech", Typeflag: tar.TypeReg, Size: 3}
	if err := unpackMember(root, strings.NewReader("abcdef"), header, map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "beech")); err != nil || string(data) != "abc" {
		t.Fatalf("wrote past the declared size: %q, %v", data, err)
	}
	header = &tar.Header{Name: "LICENSE", Typeflag: tar.TypeReg, Size: 3}
	if err := unpackMember(root, strings.NewReader("ab"), header, map[string]bool{}); !errors.Is(err, io.EOF) {
		t.Fatalf("accepted a truncated member: %v", err)
	}
}
