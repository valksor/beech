package claudedir

import (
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
	"strings"
	"syscall"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/scope"
)

type installation struct {
	Scope        string `json:"scope"`
	ProjectPath  string `json:"projectPath"`
	InstallPath  string `json:"installPath"`
	Version      string `json:"version"`
	InstalledAt  string `json:"installedAt"`
	LastUpdated  string `json:"lastUpdated"`
	GitCommitSha string `json:"gitCommitSha"`
}

// Native are the plugins that Claude Code itself loads in the directory with the profile. main is the same directory
// in the main checkout of a worktree, or empty. It only reads. With an error, no plugin counts.
func Native(profile, directory, main string) (Registry, error) {
	none := Registry{}
	var listed struct {
		Version int                       `json:"version"`
		Plugins map[string][]installation `json:"plugins"`
	}
	installedFile := filepath.Join(profile, "plugins", "installed_plugins.json")
	switch there, err := readJSON(installedFile, &listed); {
	case err != nil || !there:
		return none, err
	case listed.Version != 2:
		return none, fmt.Errorf("%s: \"version\" is %d, and Beech reads 2", installedFile, listed.Version)
	}
	var markets map[string]map[string]jsontext.Value
	if _, err := readJSON(filepath.Join(profile, "plugins", "known_marketplaces.json"), &markets); err != nil {
		return none, err
	}
	enabled, err := enabledBy(append([]string{filepath.Join(profile, settingsFile)}, projectSettings(directory)...))
	if err != nil {
		return none, err
	}
	result := Registry{Plugins: map[string]Plugin{}, Markets: map[string]Market{}}
	for key, installations := range listed.Plugins {
		name, market, _ := strings.Cut(key, "@")
		if !enabled[key] || !pkgformat.ValidName(name) || !pkgformat.ValidName(market) {
			continue
		}
		found, ok := loaded(installations, directory, main)
		if !ok {
			continue
		}
		version := found.Version
		if version == "." || !filepath.IsLocal(version) || strings.ContainsRune(version, filepath.Separator) {
			version = "unknown"
		}
		result.Plugins[key] = Plugin{
			Market: market, Name: name, Version: version, Folder: found.InstallPath,
			Installed: found.InstalledAt, Updated: found.LastUpdated, Commit: found.GitCommitSha,
		}
		if entry, ok := markets[market]; ok {
			result.Markets[market] = nativeMarket(entry)
		}
	}
	return result, nil
}

func projectSettings(directory string) []string {
	return []string{
		filepath.Join(directory, ".claude", settingsFile),
		filepath.Join(directory, ".claude", "settings.local.json"),
	}
}

// enabledBy merges "enabledPlugins" of the files, where a later file wins.
func enabledBy(files []string) (map[string]bool, error) {
	enabled := map[string]bool{}
	for _, file := range files {
		var settings struct {
			Enabled map[string]jsontext.Value `json:"enabledPlugins"`
		}
		if _, err := readJSON(file, &settings); err != nil {
			return nil, err
		}
		for key, value := range settings.Enabled {
			// Claude Code also takes a list of versions for "on".
			enabled[key] = value.Kind() == 't' || value.Kind() == '['
		}
	}
	return enabled, nil
}

// ProjectEnabled are the plugins that the project itself turns on for Claude Code. A file that cannot be read turns
// none on, and the report of the project hooks names it.
func ProjectEnabled(directory string) []string {
	enabled := map[string]bool{}
	for _, file := range projectSettings(directory) {
		if found, err := enabledBy([]string{file}); err == nil {
			maps.Copy(enabled, found)
		}
	}
	var result []string
	for key, on := range enabled {
		if on {
			result = append(result, key)
		}
	}
	slices.Sort(result)
	return result
}

func nativeMarket(entry map[string]jsontext.Value) Market {
	result := Market{Members: map[string]any{}}
	for name, value := range entry {
		if name != "installLocation" {
			result.Members[name] = value
		}
	}
	var folder string
	if json.Unmarshal(entry["installLocation"], &folder) == nil && isFolder(folder) {
		result.Folder = folder
	}
	return result
}

// loaded is the installation that counts in the directory: the local one, then that of the project, then of the user.
func loaded(found []installation, directory, main string) (result installation, ok bool) {
	rank := map[string]int{"user": 1, "project": 2, "local": 3}
	best := 0
	for _, i := range found {
		here := i.Scope == "user" || scope.SameDir(i.ProjectPath, directory) ||
			main != "" && scope.SameDir(i.ProjectPath, main)
		if here && rank[i.Scope] > best && isFolder(i.InstallPath) {
			result, best = i, rank[i.Scope]
		}
	}
	return result, best > 0
}

func isFolder(path string) bool {
	info, err := os.Stat(path)
	return filepath.IsAbs(path) && err == nil && info.IsDir()
}

// readJSON reads a file of Claude Code, which can have more members. A missing file is no error. No error has a part
// of the file.
func readJSON(file string, target any) (there bool, err error) {
	info, err := os.Stat(file)
	switch {
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
		return false, nil
	case err != nil:
		return true, fmt.Errorf("read %s: %w", file, err)
	case !info.Mode().IsRegular() || info.Size() > fileLimit:
		return true, fmt.Errorf("%s: not a file that Beech reads", file)
	}
	handle, err := os.Open(file)
	if err != nil {
		return true, fmt.Errorf("read %s: %w", file, err)
	}
	data, err := io.ReadAll(io.LimitReader(handle, fileLimit))
	if err = errors.Join(err, handle.Close()); err != nil {
		return true, fmt.Errorf("read %s: %w", file, err)
	}
	if json.Unmarshal(data, target, loose...) != nil {
		return true, fmt.Errorf("%s: not the JSON that Beech can read", file)
	}
	return true, nil
}
