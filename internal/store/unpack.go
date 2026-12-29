package store

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
)

// unpackZip writes the files of a ZIP archive to the folder target, which must not exist. Each size that counts is the
// real one, because the header can give another. With inner, the files can also be in one folder of the archive, which is
// then left out.
func unpackZip(
	root *os.Root, target string, archive io.ReaderAt, size int64, copies *limits, inner bool,
) (err error) {
	content, err := zip.NewReader(archive, size)
	if err != nil {
		return fmt.Errorf("open the archive: %w", err)
	}
	// Folders count too, so that an archive of them cannot keep Beech busy.
	if len(content.File) > 2*maxFiles {
		return fmt.Errorf("the archive has more than %d entries", 2*maxFiles)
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
	if inner {
		entries, files = withoutFolder(entries, files)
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

// packageFolders are those that the root of a package can have, so that one of them alone is not taken for its root.
var packageFolders = []string{"skills", "commands", "agents", "hooks", "bin", "scripts", "output-styles", "themes"}

// withoutFolder leaves out the one folder that holds everything, and what macOS adds to an archive.
func withoutFolder(entries []entry, files []*zip.File) (kept []entry, _ []*zip.File) {
	var from []*zip.File
	folder, single := "", true
	for i, file := range entries {
		first, _, inside := strings.Cut(file.path, "/")
		if first == "__MACOSX" || path.Base(file.path) == ".DS_Store" {
			continue
		}
		single = single && inside && (folder == "" || folder == first)
		folder = first
		kept, from = append(kept, file), append(from, files[i])
	}
	if single && !strings.HasPrefix(folder, ".") && !slices.Contains(packageFolders, folder) {
		for i := range kept {
			kept[i].path = strings.TrimPrefix(kept[i].path, folder+"/")
		}
	}
	return kept, from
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
