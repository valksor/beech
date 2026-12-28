// Package projecthooks reads the hooks that a project declares for Claude Code, and says which of them are approved.
package projecthooks

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/valksor/beech/internal/pkgformat"
)

// The files of a project that declare hooks, below its folder. The local one is often in no checkout.
const (
	sharedFile = "settings.json"
	LocalFile  = "settings.local.json"
	folder     = ".claude"
)

// fileLimit is the most that is read of a settings file.
const fileLimit = 4 << 20

// loose accepts what Claude Code accepts.
var loose = []json.Options{jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true)}

// Hook is one hook handler of a project.
type Hook struct {
	pkgformat.Handler
	// Source is the name of the settings file that declares it.
	Source string
	// Pin is what an approval holds of it now.
	Pin Pin
}

// Files are the hooks that the settings files of one project directory declare.
type Files struct {
	Hooks []Hook
	// Problems are the files that cannot be read, whose hooks are not there.
	Problems []string
	// Disabled means that "disableAllHooks" turns them off.
	Disabled bool
}

// Read reads both settings files of the project directory. An exact duplicate is there once.
func Read(directory string) Files {
	var result Files
	seen := map[string]bool{}
	for _, name := range []string{sharedFile, LocalFile} {
		hooks, disabled, err := readFile(directory, name)
		if err != nil {
			result.Problems = append(result.Problems, err.Error())
			continue
		}
		result.Disabled = result.Disabled || disabled
		for _, h := range hooks {
			if !seen[h.Pin.Digest] {
				seen[h.Pin.Digest] = true
				result.Hooks = append(result.Hooks, h)
			}
		}
	}
	return result
}

// readFile gives the hooks of one file. No error has a part of the file.
func readFile(directory, name string) (hooks []Hook, disabled bool, err error) {
	file := filepath.Join(directory, folder, name)
	data, err := readRegular(file)
	switch {
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("%s: its hooks are not enforced: %w", file, err)
	}
	var settings struct {
		Disable any                         `json:"disableAllHooks"`
		Hooks   map[string][]jsontext.Value `json:"hooks"`
	}
	if json.Unmarshal(data, &settings, loose...) != nil {
		return nil, false, fmt.Errorf("%s: its hooks are not enforced, because it is not the JSON that Beech can read", file)
	}
	for _, event := range slices.Sorted(maps.Keys(settings.Hooks)) {
		for _, group := range settings.Hooks[event] {
			hooks = append(hooks, groupHooks(directory, name, event, group)...)
		}
	}
	return hooks, settings.Disable == true, nil
}

// groupHooks reads one matcher group, in the form of a package.
func groupHooks(directory, source, event string, group jsontext.Value) []Hook {
	var declared struct {
		Matcher string           `json:"matcher"`
		Hooks   []jsontext.Value `json:"hooks"`
	}
	// reason: a group that cannot be read becomes one unsupported handler below
	_ = json.Unmarshal(group, &declared, loose...)
	// With "pinned", the approval lists each hook that can run. With "on", a person accepted each new one.
	handlers := pkgformat.Handlers(pkgformat.Package{
		Approval:   pkgformat.Approval{Support: pkgformat.Support()},
		Components: []pkgformat.Component{{Kind: "hook", Name: event, Declaration: group}},
	})
	var result []Hook
	for i, handler := range handlers {
		raw := group
		if i < len(declared.Hooks) {
			raw = declared.Hooks[i]
		}
		if name := scriptName(handler.Command, handler.Args); name != "" {
			handler.File, handler.Name = name, event+":"+name
		}
		result = append(result, Hook{
			Handler: handler, Source: source, Pin: pin(directory, event, declared.Matcher, raw, handler),
		})
	}
	return result
}

func readRegular(file string) (_ []byte, err error) {
	// A pipe would let the open wait without an end.
	handle, err := os.OpenFile(file, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, handle.Close()) }()
	info, err := handle.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > fileLimit {
		return nil, errors.New("it is not a plain file of at most 4 MB")
	}
	return io.ReadAll(io.LimitReader(handle, fileLimit))
}

func sum(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}
