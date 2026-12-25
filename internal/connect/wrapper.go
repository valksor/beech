package connect

import (
	_ "embed"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
)

// prefixName is the value of Claude Code that names the program that runs its shell commands.
const prefixName = "CLAUDE_CODE_SHELL_PREFIX"

//go:embed claude-shell.sh
var wrapperBody string

// WrapperLimit is how many seconds the shell wrapper waits for Beech. A test changes this.
var WrapperLimit = "2"

// WrapperFile is the shell wrapper of Claude Code.
func WrapperFile(home string) string { return filepath.Join(home, "bin", "claude-shell") }

// wrapperScript is the wrapper of this Beech program and home.
func wrapperScript(home string) (string, error) {
	path, err := program()
	if err != nil {
		return "", err
	}
	return "#!/bin/sh\nbeech_program=" + catalog.ShellWord(path) + "\nbeech_home=" + catalog.ShellWord(home) +
		"\nbeech_limit=" + catalog.ShellWord(WrapperLimit) + "\n" + wrapperBody, nil
}

// WriteWrapper writes the wrapper when it differs. Claude Code starts no command without the file, so it is replaced
// in one step.
func WriteWrapper(home string) (err error) {
	file := WrapperFile(home)
	if problem, err := wrapperProblem(home, file); err != nil || problem == "" {
		return err
	}
	script, err := wrapperScript(home)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return fmt.Errorf("make %s: %w", filepath.Dir(file), err)
	}
	temp, err := os.CreateTemp(filepath.Dir(file), "new-*")
	if err != nil {
		return fmt.Errorf("write %s: %w", file, err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(temp.Name()))
		}
	}()
	_, err = temp.WriteString(script)
	if err == nil {
		err = temp.Chmod(0o700)
	}
	if err == nil {
		err = temp.Sync()
	}
	if err = errors.Join(err, temp.Close()); err != nil {
		return fmt.Errorf("write %s: %w", file, err)
	}
	if err := os.Rename(temp.Name(), file); err != nil {
		return fmt.Errorf("replace %s: %w", file, err)
	}
	return nil
}

// wrapperProblem says why the file is not the wrapper that Beech writes now, or nothing.
func wrapperProblem(home, file string) (string, error) {
	script, err := wrapperScript(home)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "the wrapper file is gone", nil
	}
	if err != nil {
		return "", fmt.Errorf("look at %s: %w", file, err)
	}
	found, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", file, err)
	}
	if string(found) != script || info.Mode()&0o100 == 0 {
		return "the wrapper file is changed", nil
	}
	return "", nil
}

// PrepareWrapper builds the third entry of a profile of Claude Code, which is optional.
func PrepareWrapper(home string, profile config.Profile) (HookSetup, error) {
	data, err := json.Marshal(map[string]any{"env": map[string]string{prefixName: WrapperFile(home)}},
		jsontext.WithIndent("  "))
	if err != nil {
		return HookSetup{}, fmt.Errorf("encode the entry of the wrapper: %w", err)
	}
	return HookSetup{File: hookFiles(profile)[0], Entry: string(data)}, nil
}

// WrapperState is what the settings of a profile of Claude Code say about the shell wrapper.
type WrapperState struct {
	WrapperStatus string `json:"wrapper_status,omitempty"`
	WrapperDetail string `json:"wrapper_detail,omitempty"`
}

// inspectWrapper reads the "env" of the settings of the profile. A detail never has text of that file.
func inspectWrapper(home string, profile config.Profile) (WrapperState, error) {
	if profile.Client != config.ClientClaude {
		return WrapperState{}, nil
	}
	var settings struct {
		Env map[string]any `json:"env"`
	}
	data, err := os.ReadFile(hookFiles(profile)[0])
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return WrapperState{WrapperStatus: Missing}, nil
	case err != nil, json.Unmarshal(data, &settings, jsontext.AllowDuplicateNames(true),
		jsontext.AllowInvalidUTF8(true)) != nil:
		return WrapperState{Unreadable, "the settings of the client cannot be read"}, nil
	}
	value, _ := settings.Env[prefixName].(string)
	file := WrapperFile(home)
	switch {
	case strings.TrimSpace(value) == "":
		return WrapperState{WrapperStatus: Missing}, nil
	case value != file:
		return WrapperState{Different, "another shell prefix is set"}, nil
	}
	problem, err := wrapperProblem(home, file)
	if err != nil || problem != "" {
		return WrapperState{Different, problem}, err
	}
	return WrapperState{WrapperStatus: Present}, nil
}
