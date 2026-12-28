package store

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

// unpackZip writes the files of a ZIP archive to the folder target, which must not exist. Each size that counts is the
// real one, because the header can give another.
func unpackZip(root *os.Root, target string, archive io.ReaderAt, size int64, copies *limits) (err error) {
	content, err := zip.NewReader(archive, size)
	if err != nil {
		return fmt.Errorf("open the archive: %w", err)
	}
	var entries []entry
	var files []*zip.File
	for _, file := range content.File {
		mode := file.Mode()
		switch {
		case mode.IsDir():
			continue
		case !mode.IsRegular():
			return fmt.Errorf("the archive has %q, which is a link or no file", file.Name)
		case strings.Contains(file.Name, `\`):
			return fmt.Errorf("the path %q of the archive has a backslash", file.Name)
		}
		next := entry{path: file.Name, mode: modeFile}
		if mode&0o111 != 0 {
			next.mode = modeExec
		}
		if entries, files = append(entries, next), append(files, file); len(entries) > maxFiles {
			return fmt.Errorf("the archive has more than %d files", maxFiles)
		}
	}
	if err := checkPaths(entries); err != nil {
		return fmt.Errorf("the archive: %w", err)
	}
	if err := root.MkdirAll(target, 0o700); err != nil {
		return fmt.Errorf("make folder %q: %w", target, err)
	}
	for i, file := range files {
		data, err := readZipped(file)
		if err != nil {
			return err
		}
		if err := copies.add(file.Name, int64(len(data))); err != nil {
			return fmt.Errorf("the archive: %w", err)
		}
		name := path.Join(target, entries[i].path)
		if err := root.MkdirAll(path.Dir(name), 0o700); err != nil {
			return fmt.Errorf("make the folder of %q: %w", file.Name, err)
		}
		if err := writeFile(root, name, entries[i].mode == modeExec, data); err != nil {
			return fmt.Errorf("write %q: %w", file.Name, err)
		}
	}
	return nil
}

func readZipped(file *zip.File) (_ []byte, err error) {
	from, err := file.Open()
	if err != nil {
		return nil, fmt.Errorf("read %q of the archive: %w", file.Name, err)
	}
	defer func() { err = errors.Join(err, from.Close()) }()
	data, err := io.ReadAll(io.LimitReader(from, maxFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %q of the archive: %w", file.Name, err)
	}
	return data, nil
}

// makeExecutable marks one unpacked file, if it is there.
func makeExecutable(root *os.Root, name string) error {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
		return nil // reason: the server says what it lacks when it starts
	}
	if err == nil {
		err = root.Chmod(name, 0o700)
	}
	if err != nil {
		return fmt.Errorf("make %q executable: %w", name, err)
	}
	return nil
}
