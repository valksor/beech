package store

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
)

// DataFolder is the data folder of one package.
type DataFolder struct {
	Package, Path string
	Size          int64
}

// DataFolders lists the data folders of a marketplace. With an error, the list is there and a size can be too small.
func (s Store) DataFolders(market string) ([]DataFolder, error) {
	dir := s.DataDir(market, "")
	names, err := folders(dir)
	if err != nil {
		return nil, err
	}
	var result []DataFolder
	var failed []error
	for _, name := range names {
		folder := DataFolder{Package: name, Path: filepath.Join(dir, name)}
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
			failed = append(failed, fmt.Errorf("measure %s: %w", folder.Path, err))
		}
		result = append(result, folder)
	}
	return result, errors.Join(failed...)
}
