package connect

import (
	"encoding/json/jsontext"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/pkgformat"
)

type MigrationFile struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

type MigrationEntry struct {
	Name        string   `json:"name"`
	File        string   `json:"file"`
	Kind        string   `json:"kind"`
	Scope       string   `json:"scope,omitempty"`
	Transport   string   `json:"transport,omitempty"`
	Status      string   `json:"status"`
	Fields      []string `json:"fields,omitempty"`
	Unsupported []string `json:"unsupported,omitempty"`
	Collision   bool     `json:"collision"`
	Next        string   `json:"next"`
}

type Migration struct {
	Files   []MigrationFile  `json:"files"`
	Entries []MigrationEntry `json:"entries"`
}

// InspectMigration projects client configuration onto declaration metadata without retaining values.
func InspectMigration(profile config.Profile, project string, existing map[string]bool) (Migration, error) {
	result := Migration{Files: []MigrationFile{}, Entries: []MigrationEntry{}}
	paths, skills, err := migrationPaths(profile, project)
	if err != nil {
		return result, err
	}
	read := map[string]bool{}
	for _, path := range paths {
		if read[path] {
			continue
		}
		read[path] = true
		entries, err := migrationServers(profile.Client, path, project)
		result.Files = append(result.Files, MigrationFile{path, migrationStatus(err)})
		for _, name := range slices.Sorted(maps.Keys(entries)) {
			value := entries[name]
			if duplicate, ok := value.(duplicateDeclaration); ok {
				profileEntry := migrationEntry(profile.Client, path, name, duplicate.profile)
				profileEntry.Scope = "profile"
				projectEntry := migrationEntry(profile.Client, path, name, duplicate.project)
				projectEntry.Scope = "project"
				result.Entries = append(result.Entries, profileEntry, projectEntry)
			} else {
				result.Entries = append(result.Entries, migrationEntry(profile.Client, path, name, value))
			}
		}
	}
	for _, root := range slices.Compact(skills) {
		result.skills(root)
	}
	count := map[string]int{}
	for _, entry := range result.Entries {
		count[entry.Kind+"/"+entry.Name]++
	}
	for i := range result.Entries {
		entry := &result.Entries[i]
		key := entry.Kind + "/" + entry.Name
		entry.Collision = entry.Collision || entry.Name != "" && (count[key] > 1 || existing[key])
	}
	return result, nil
}

func migrationPaths(profile config.Profile, project string) (paths, skills []string, err error) {
	skills = []string{filepath.Join(profile.Directory, "skills")}
	switch profile.Client {
	case config.ClientOpenCode:
		paths = append(openCodeFiles(profile), openCodeProjectFiles(project)...)
		for dir := project; dir != ""; dir = filepath.Dir(dir) {
			skills = append(skills, filepath.Join(dir, ".opencode", "skills"))
			if dir == filepath.Dir(dir) {
				break
			}
		}
	default:
		path, err := file(profile)
		if err != nil {
			return nil, nil, err
		}
		paths = []string{path}
		if project != "" && profile.Client == config.ClientClaude {
			paths = append(paths, filepath.Join(project, ".mcp.json"))
			skills = append(skills, filepath.Join(project, ".claude", "skills"))
		}
		if project != "" && profile.Client == config.ClientCodex {
			paths = append(paths, filepath.Join(project, ".codex", "config.toml"))
			skills = append(skills, filepath.Join(project, ".agents", "skills"))
		}
	}
	return paths, skills, nil
}

var (
	errMalformedDeclarations = errors.New("client declarations are not tables")
	errDuplicateMembers      = errors.New("the file repeats a declaration field")
)

func migrationServers(client, path, project string) (map[string]any, error) {
	if client == config.ClientOpenCode {
		document, err := openCodeDocument(path, true)
		if err != nil {
			return nil, err
		}
		section, err := declarationTable(document, "mcp")
		if err != nil {
			return nil, err
		}
		return declarationTable(section, "servers")
	}
	document, key, err := clientDocument(client, path, true)
	if err != nil {
		return nil, err
	}
	entries, err := declarationTable(document, key)
	if err != nil || client != config.ClientClaude || project == "" {
		return entries, err
	}
	// Claude Code also keeps local project declarations in the user profile.
	projects, _ := document["projects"].(map[string]any)
	current, _ := projects[project].(map[string]any)
	local, err := declarationTable(current, key)
	if err != nil {
		return nil, err
	}
	if entries == nil {
		entries = map[string]any{}
	}
	for name, entry := range local {
		if previous, exists := entries[name]; exists {
			entries[name] = duplicateDeclaration{profile: previous, project: entry}
		} else {
			entries[name] = entry
		}
	}
	return entries, nil
}

type duplicateDeclaration struct{ profile, project any }

func declarationTable(document map[string]any, key string) (map[string]any, error) {
	value, present := document[key]
	if !present {
		return nil, nil
	}
	table, ok := value.(map[string]any)
	if !ok {
		return nil, errMalformedDeclarations
	}
	return table, nil
}

func migrationStatus(err error) string {
	switch {
	case err == nil:
		return "read"
	case errors.Is(err, fs.ErrNotExist):
		return "missing"
	case errors.Is(err, jsontext.ErrDuplicateName), errors.Is(err, errDuplicateMembers):
		return "duplicate"
	default:
		return "unreadable"
	}
}

func (r *Migration) skills(root string) {
	folders, err := os.ReadDir(root)
	r.Files = append(r.Files, MigrationFile{root, migrationStatus(err)})
	for _, folder := range folders {
		dir := filepath.Join(root, folder.Name())
		file := filepath.Join(dir, "SKILL.md")
		if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
			continue
		}
		entry := MigrationEntry{File: file, Kind: "skill", Status: "review", Next: "Add the skill to a Beech source."}
		if pkgformat.ValidName(folder.Name()) {
			entry.Name = folder.Name()
		} else {
			entry.Status = "unsupported"
		}
		r.Entries = append(r.Entries, entry)
	}
}

func migrationEntry(client, path, name string, value any) MigrationEntry {
	entry := MigrationEntry{File: path, Kind: "server", Status: "review",
		Next: "Review beech server add and store any required credentials with beech secret set."}
	if pkgformat.ValidName(name) {
		entry.Name = name
	} else {
		entry.Status = "unsupported"
	}
	fields, ok := value.(map[string]any)
	if !ok {
		entry.Status = "malformed"
		return entry
	}
	for _, field := range slices.Sorted(maps.Keys(fields)) {
		if !pkgformat.ValidName(field) || len(field) > 80 {
			entry.Unsupported = append(entry.Unsupported, "(other field)")
			continue
		}
		entry.Fields = append(entry.Fields, field)
		if !slices.Contains(clientDeclarationFields[client], field) {
			entry.Unsupported = append(entry.Unsupported, field)
		}
	}
	entry.Transport = migrationTransport(client, fields)
	if entry.Transport == "unknown" {
		entry.Status = "unsupported"
	}
	return entry
}

var clientDeclarationFields = map[string][]string{
	config.ClientClaude: {"type", "command", "args", "env", "url", "headers", "oauth"},
	config.ClientCodex: {"command", "args", "env", "env_vars", "cwd", "url", "http_headers", "env_http_headers",
		"bearer_token_env_var", "enabled", "required", "startup_timeout_sec", "tool_timeout_sec", "enabled_tools", "disabled_tools"},
	config.ClientOpenCode: {"type", "command", "environment", "url", "headers", "oauth", "codemode", "disabled", "timeout"},
}

func migrationTransport(client string, fields map[string]any) string {
	if kind, _ := fields["type"].(string); kind == "sse" {
		return "sse"
	}
	if url, _ := fields["url"].(string); url != "" {
		return "http"
	}
	if client == config.ClientOpenCode {
		if command, _ := fields["command"].([]any); len(command) > 0 {
			return "stdio"
		}
	} else if command, _ := fields["command"].(string); strings.TrimSpace(command) != "" {
		return "stdio"
	}
	return "unknown"
}
