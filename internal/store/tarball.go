package store

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

// unpackTarball writes the files of a tarball of npm to the folder target, which must not exist. As npm does, it leaves
// out the first folder of each path.
func unpackTarball(root *os.Root, target string, archive io.ReadSeeker, copies *limits) error {
	var entries []entry
	// All paths and sizes first, so that nothing of a bad tarball is written.
	if err := eachPacked(archive, func(file entry, _ io.Reader) error {
		if err := copies.add(file.path, file.size); err != nil {
			return err
		}
		entries = append(entries, file)
		return nil
	}); err != nil {
		return err
	}
	if len(entries) == 0 {
		return errors.New("the tarball has no files")
	}
	if err := checkPaths(entries); err != nil {
		return fmt.Errorf("the tarball: %w", err)
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("read the tarball again: %w", err)
	}
	return eachPacked(archive, func(file entry, content io.Reader) error {
		data, err := io.ReadAll(io.LimitReader(content, maxFileBytes+1))
		if err != nil {
			return fmt.Errorf("read %q: %w", file.path, err)
		}
		name := path.Join(target, file.path)
		if err := root.MkdirAll(path.Dir(name), 0o700); err != nil {
			return fmt.Errorf("make the folder of %q: %w", file.path, err)
		}
		return writeFile(root, name, file.mode == modeExec, data)
	})
}

func eachPacked(archive io.Reader, each func(file entry, content io.Reader) error) error {
	plain, err := gzip.NewReader(archive)
	if err != nil {
		return fmt.Errorf("open the tarball: %w", err)
	}
	// Also what is no file counts, so that a small tarball cannot keep Beech busy.
	content := tar.NewReader(io.LimitReader(plain, 2*maxTotalBytes))
	for {
		header, err := content.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read the tarball: %w", err)
		}
		if header.Typeflag == tar.TypeDir || header.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		file, err := packed(header)
		if err == nil {
			err = each(file, content)
		}
		if err != nil {
			return fmt.Errorf("the tarball: %w", err)
		}
	}
}

func packed(header *tar.Header) (entry, error) {
	_, name, inside := strings.Cut(strings.TrimPrefix(header.Name, "./"), "/")
	switch {
	case header.Typeflag != tar.TypeReg:
		return entry{}, fmt.Errorf("%q is a link or no file", header.Name)
	case strings.Contains(header.Name, `\`):
		return entry{}, fmt.Errorf("the path %q has a backslash", header.Name)
	case !inside || strings.HasPrefix(header.Name, "/"):
		return entry{}, fmt.Errorf("the file %q is not in the folder of the package", header.Name)
	}
	file := entry{path: name, mode: modeFile, size: header.Size}
	if header.Mode&0o111 != 0 {
		file.mode = modeExec
	}
	return file, nil
}
