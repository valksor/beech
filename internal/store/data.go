package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// DataFolder is the data folder of one package.
type DataFolder struct {
	Package, Path string
	Size          int64
}

// DataFolders lists the data folders of a marketplace, with the private folders of its sandboxes. With an error, the
// list is there and a size can be too small.
func (s Store) DataFolders(market string) ([]DataFolder, error) {
	var result []DataFolder
	var failed []error
	for _, dir := range []string{s.DataDir(market, ""), SandboxDir(s.dir, market, "")} {
		names, err := folders(dir)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			folder, err := measure(name, filepath.Join(dir, name))
			failed = append(failed, err)
			result = append(result, folder)
		}
	}
	return result, errors.Join(failed...)
}

// ServerData lists the data folder of a server that a person added, if there is one.
func (s Store) ServerData(name string) ([]DataFolder, error) {
	if err := CheckOwnName(name); err != nil {
		return nil, err
	}
	dir := s.ServerDir(name)
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	folder, err := measure("", dir)
	return []DataFolder{folder}, err
}

func measure(pkg, dir string) (DataFolder, error) {
	folder := DataFolder{Package: pkg, Path: dir}
	err := filepath.WalkDir(folder.Path, func(_ string, found fs.DirEntry, err error) error {
		if err != nil || !found.Type().IsRegular() {
			return err
		}
		info, err := found.Info()
		if err == nil {
			folder.Size += info.Size()
		}
		return err
	})
	if err != nil {
		err = fmt.Errorf("measure %s: %w", folder.Path, err)
	}
	return folder, err
}

// RemoveTree removes a folder, also when a program left read-only folders in it. A link is removed and not followed.
func RemoveTree(dir string) error { return removeAll(dir) }
