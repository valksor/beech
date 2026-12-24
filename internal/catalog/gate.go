package catalog

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Interpreters can start a script of a package that is not executable.
var Interpreters = []string{"node", "python3", "python", "ruby", "php", "sh", "bash"}

// ProgramOf is the gate of the run tool and of declared programs: only programs of the package and of those that it
// needs start. It returns the command with its program found.
func ProgramOf(pkg Package, command []string) ([]string, error) {
	if len(command) == 0 || command[0] == "" {
		return nil, errors.New("the command is empty")
	}
	roots := append([]string{pkg.Root}, pkg.Requires...)
	inPackage := func(path string) string {
		if filepath.IsAbs(path) {
			return path
		}
		return filepath.Join(pkg.Root, path)
	}

	first, file := command[0], ""
	if strings.Contains(first, "/") {
		file = packageFile(roots, inPackage(first), true)
	} else {
		for _, root := range roots {
			if bin := filepath.Join(root, "bin", first); packageFile(roots, bin, true) != "" {
				file = bin // the name in bin, as a lookup on PATH starts it
				break
			}
		}
		if file == "" && len(command) > 1 && slices.Contains(Interpreters, first) {
			// The absolute path cannot be read as an option.
			if script := packageFile(roots, inPackage(command[1]), false); script != "" {
				return append([]string{first, script}, command[2:]...), nil
			}
		}
	}
	if file == "" {
		return nil, fmt.Errorf("%q is not a program of the package. Use the name of a program in its bin folder, "+
			"a path to an executable file of the package, or %s with the path of a script of the package as the next word. "+
			"A package that it needs counts too. A relative path starts at %q",
			strings.Join(command[:min(2, len(command))], " "), strings.Join(Interpreters, ", "), pkg.Root)
	}
	name, err := Interpreter(file)
	if err != nil {
		return nil, err
	}
	// bun runs what bunfig.toml in the working folder names, and that folder is in the project.
	if filepath.Base(name) == "bun" {
		return nil, fmt.Errorf("the tool does not run %q, because bun runs code that a bunfig.toml of the project names. "+
			"Use beech run in your shell", first)
	}
	return append([]string{file}, command[1:]...), nil
}

// packageFile returns the file with its links resolved, if one of the roots holds it, and else nothing.
func packageFile(roots []string, name string, executable bool) string {
	file, err := filepath.EvalSymlinks(name)
	if err != nil {
		return "" // reason: a name that cannot be resolved names no file of the package
	}
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() || (executable && info.Mode()&0o111 == 0) {
		return ""
	}
	if !slices.ContainsFunc(roots, func(root string) bool { return Contains(root, file) }) {
		return ""
	}
	return file
}

// Interpreter is the program in the first line of a script, also the one that env looks up.
func Interpreter(file string) (_ string, err error) {
	opened, err := os.Open(file)
	if err != nil {
		return "", fmt.Errorf("read a program: %w", err)
	}
	defer func() { err = errors.Join(err, opened.Close()) }()
	// No system reads a longer first line.
	start, err := io.ReadAll(io.LimitReader(opened, 512))
	if err != nil {
		return "", fmt.Errorf("read a program: %w", err)
	}
	first, _, _ := bytes.Cut(start, []byte("\n"))
	line, ok := strings.CutPrefix(string(first), "#!")
	words := strings.Fields(line)
	switch {
	case !ok || len(words) == 0:
		return "", nil
	case filepath.Base(words[0]) != "env":
		return words[0], nil
	}
	for _, word := range words[1:] {
		if !strings.HasPrefix(word, "-") && !strings.Contains(word, "=") {
			return word, nil
		}
	}
	return "", nil
}
