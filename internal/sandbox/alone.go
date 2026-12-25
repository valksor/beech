package sandbox

import (
	"fmt"
	"path/filepath"
	"slices"
)

// Alone confines a start of Beech itself to nothing but its own file: no project, no home, no network and no folder to
// write. The program gets no variable. path is absolute, and args are those behind it.
func Alone(path string, args ...string) (*Started, error) {
	if err := Available(); err != nil {
		return nil, err
	}
	if err := closeInherited(); err != nil {
		return nil, err
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, fmt.Errorf("find the program of Beech: %w", err)
	}
	result := &Started{system: system, Env: []string{}}
	if system == "linux" {
		return result, result.bwrapAlone(path, args)
	}
	p := &profile{}
	p.text.WriteString(fixed)
	if err := p.each("(allow file-read* file-test-existence file-map-executable (literal %s))", []string{path}); err != nil {
		return nil, err
	}
	p.text.WriteString(secretFiles)
	before := append(p.arguments(Program), "--", path)
	result.Path, result.Args = Program, append(before, args...)
	return result, nil
}

func (s *Started) bwrapAlone(self string, args []string) error {
	path, err := findBwrap()
	if err != nil {
		return err
	}
	line := []string{path, "--unshare-all", "--die-with-parent", "--new-session"}
	line = append(line, systemMounts([]string{"/etc/ld.so.cache", "/etc/localtime"})...)
	// bwrap sets PWD after all of its own options, so env starts the program with nothing.
	line = append(line, "--proc", "/proc", "--dev", "/dev", "--ro-bind", self, relayPath, "--remount-ro", "/", "--",
		"/usr/bin/env", "-i", relayPath)
	s.Path, s.Args = path, append(slices.Clip(line), args...)
	return nil
}
