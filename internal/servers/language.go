package servers

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/valksor/beech/internal/pkgformat"
)

// maxMillis is the longest time that a declaration can ask for.
const maxMillis = int64(time.Hour / time.Millisecond)

// Language is the definition of a language server.
type Language struct {
	// Program has only the command, its arguments and its environment.
	Program Definition
	// Languages are the language IDs by file extension, with the dot.
	Languages map[string]string
	// Options go into the first request, and Settings answer each question for them.
	Options, Settings jsontext.Value
	// Folder is the declared workspace folder, or empty for the project.
	Folder string
	// A time is 0 when it is not declared.
	Startup, Request, Shutdown time.Duration
}

// UserOptions are the keys of the userConfig options that the declaration names.
func (l Language) UserOptions() []string {
	return slices.Compact(slices.Sorted(slices.Values(append(folderOf(l.Folder).names(true), l.Program.Options...))))
}

// folderOf makes the folder a definition, so that its variables are filled in as those of a command.
func folderOf(folder string) Definition { return Definition{Transport: Stdio, Command: folder} }

// Fill returns the definition with each value in place, as Definition.Fill does.
func (l Language) Fill(folders Folders, stored func(name string) (string, bool)) (Language, error) {
	var err error
	if l.Program, err = l.Program.Fill(folders, stored); err != nil {
		return Language{}, err
	}
	folder, err := folderOf(l.Folder).Fill(folders, stored)
	if err != nil {
		return Language{}, err
	}
	if l.Folder = folder.Command; !filepath.IsAbs(l.Folder) {
		l.Folder = filepath.Join(folders.Project, l.Folder)
	}
	return l, nil
}

// ReadLanguage turns the declaration of a component of the kind "lsp-server" into a definition. As in Claude Code, a
// key that is not known is an error.
func ReadLanguage(component pkgformat.Component) (Language, error) {
	l, err := readLanguage(component)
	if err != nil {
		return Language{}, fmt.Errorf("the language server %q: %w", component.Name, err)
	}
	return l, nil
}

func readLanguage(component pkgformat.Component) (Language, error) {
	if component.Name == "" {
		return Language{}, errors.New("it has no name")
	}
	if component.Waits {
		return Language{}, errors.New("it was not supported when you approved it: run \"beech source update\"")
	}
	var declared struct {
		Command   string            `json:"command"`
		Languages map[string]string `json:"extensionToLanguage"`
		Args      []string          `json:"args"`
		Transport string            `json:"transport"`
		Env       map[string]string `json:"env"`
		Options   jsontext.Value    `json:"initializationOptions"`
		Settings  jsontext.Value    `json:"settings"`
		Folder    string            `json:"workspaceFolder"`
		Startup   *int64            `json:"startupTimeout"`
		Shutdown  *int64            `json:"shutdownTimeout"`
		Request   *int64            `json:"requestTimeout"`
		// Beech starts a server only for a call, and gives diagnostics only when asked, so these three change nothing.
		Restart     bool `json:"restartOnCrash"`
		MaxRestarts int  `json:"maxRestarts"`
		Diagnostics bool `json:"diagnostics"`
	}
	if err := json.Unmarshal(component.Declaration, &declared, json.RejectUnknownMembers(true)); err != nil {
		return Language{}, fmt.Errorf("the declaration: %w", err)
	}
	switch {
	case declared.Command == "":
		return Language{}, errors.New(`"command" is empty`)
	case strings.Contains(declared.Command, " ") && !strings.HasPrefix(declared.Command, "/"):
		return Language{}, errors.New(`"command" has a space: put the arguments into "args"`)
	case declared.Transport != "" && declared.Transport != "stdio" && declared.Transport != "socket":
		return Language{}, fmt.Errorf(`"transport" is %q: use "stdio"`, declared.Transport)
	case len(declared.Languages) == 0:
		return Language{}, errors.New(`"extensionToLanguage" is empty`)
	}
	for _, extension := range slices.Sorted(maps.Keys(declared.Languages)) {
		if !strings.HasPrefix(extension, ".") || extension == "." || declared.Languages[extension] == "" {
			return Language{}, fmt.Errorf(
				`"extensionToLanguage" has %q: use an extension with its dot, and the ID of a language`, extension)
		}
	}
	result := Language{
		Program: Definition{
			Transport: Stdio, Command: declared.Command, Args: declared.Args, Env: declared.Env,
		},
		Languages: declared.Languages, Options: declared.Options, Settings: declared.Settings, Folder: declared.Folder,
	}
	for _, limit := range []struct {
		key    string
		from   *int64
		target *time.Duration
	}{
		{"startupTimeout", declared.Startup, &result.Startup}, {"requestTimeout", declared.Request, &result.Request},
		{"shutdownTimeout", declared.Shutdown, &result.Shutdown},
	} {
		switch {
		case limit.from == nil:
		case *limit.from <= 0 || *limit.from > maxMillis:
			return Language{}, fmt.Errorf("%q is not a number of milliseconds from 1 to %d", limit.key, maxMillis)
		default:
			*limit.target = time.Duration(*limit.from) * time.Millisecond
		}
	}
	result.Program.Options = result.Program.names(true)
	result.Program.Variables = result.Program.names(false)
	return result, nil
}

// names are the variables of the definition that Beech does not give itself: the keys of userConfig options, or the
// others.
func (d Definition) names(options bool) []string {
	found := map[string]bool{}
	d.substitute(func(name string) (string, bool) {
		key, option := OptionName(name)
		if option == options && !fromBeech(name) {
			found[key] = true
		}
		return "", false
	})
	return slices.Sorted(maps.Keys(found))
}
