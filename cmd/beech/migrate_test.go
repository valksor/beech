package main

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/testrepo"
)

func TestMigrationPreviewKeepsValuesPrivate(t *testing.T) {
	tests := []struct {
		client, profileFile, profileText, projectFile, projectText string
	}{
		{"claude-code", ".claude.json",
			`{"mcpServers":{"remote":{"url":"https://user:private-url@example.invalid","headers":{"Authorization":"private-header"},"extra":"private-field"},"local":{"command":"beech-test","args":["private-argument"],"env":{"TOKEN":"private-env"}}}}`,
			".mcp.json", `{"mcpServers":{"remote":{"type":"http","url":"https://example.invalid"}}}`},
		{"codex", "config.toml",
			"[mcp_servers.remote]\nurl = 'https://user:private-url@example.invalid'\nextra = 'private-field'\n" +
				"[mcp_servers.remote.http_headers]\nAuthorization = 'private-header'\n" +
				"[mcp_servers.local]\ncommand = 'beech-test'\nargs = ['private-argument']\n[mcp_servers.local.env]\nTOKEN = 'private-env'\n",
			".codex/config.toml", "[mcp_servers.remote]\nurl = 'https://example.invalid'\n"},
		{"opencode", "opencode.json",
			`{"mcp":{"servers":{"remote":{"type":"remote","url":"https://user:private-url@example.invalid","headers":{"Authorization":"private-header"},"extra":"private-field"},"local":{"type":"local","command":["beech-test","private-argument"],"environment":{"TOKEN":"private-env"}}}}}`,
			".opencode/opencode.jsonc", `{/* second declaration */"mcp":{"servers":{"remote":{"type":"remote","url":"https://example.invalid"}}}}`},
	}
	for _, test := range tests {
		t.Run(test.client, func(t *testing.T) {
			beech, _ := isolate(t)
			profile, project := testrepo.Dir(t), testrepo.Dir(t)
			testrepo.Write(t, profile, map[string]string{
				test.profileFile: test.profileText, "skills/pruning/SKILL.md": "Pruning.",
			})
			testrepo.Write(t, project, map[string]string{test.projectFile: test.projectText})
			before := outside(t, "", profile, project)
			args := []string{"migrate", "preview", test.client, "--profile", profile, "--project", project}
			for _, flags := range [][]string{nil, {"--json"}} {
				output, err := plain(t, "", append(slices.Clone(args), flags...)...)
				if err != nil || strings.Contains(output, "private-") || strings.Contains(output, "Authorization") {
					t.Fatalf("migration preview: %v, %s", err, output)
				}
				contains(t, output, "remote", "local", "pruning", "headers", "extra")
				if len(flags) != 0 {
					assertMigrationEntries(t, output)
				}
			}
			testrepo.Write(t, project, map[string]string{test.projectFile: "[{private-malformed"})
			output, err := plain(t, "", append(args, "--json")...)
			if err != nil || !strings.Contains(output, "unreadable") || strings.Contains(output, "private-") {
				t.Fatalf("malformed file: %v, %s", err, output)
			}
			testrepo.Write(t, project, map[string]string{test.projectFile: test.projectText})
			if !maps.Equal(before, outside(t, "", profile, project)) {
				t.Fatal("migration preview changed a client file")
			}
			if _, err := os.Stat(beech); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("migration preview created the Beech home: %v", err)
			}
		})
	}
}

func assertMigrationEntries(t *testing.T, output string) {
	t.Helper()
	var got connect.Migration
	if err := json.Unmarshal([]byte(output), &got); err != nil {
		t.Fatal(err)
	}
	remote, local, skills := 0, 0, 0
	for _, entry := range got.Entries {
		switch entry.Name {
		case "remote":
			if entry.Kind != "server" || entry.Transport != "http" || !entry.Collision {
				t.Errorf("remote server: %+v", entry)
			}
			remote++
		case "local":
			if entry.Kind != "server" || entry.Transport != "stdio" || entry.Collision {
				t.Errorf("local server: %+v", entry)
			}
			local++
		case "pruning":
			if entry.Kind != "skill" {
				t.Errorf("skill: %+v", entry)
			}
			skills++
		}
	}
	if remote != 2 || local != 1 || skills != 1 {
		t.Fatalf("missing entries: %s", output)
	}
}

func TestMigrationPreviewReportsDuplicateMembers(t *testing.T) {
	_, _ = isolate(t)
	profile, project := testrepo.Dir(t), testrepo.Dir(t)
	testrepo.Write(t, profile, map[string]string{
		".claude.json": `{"mcpServers":{"remote":{"url":"private-original","url":"private-duplicate"}}}`,
	})
	output, err := plain(t, "", "migrate", "preview", "claude-code", "--profile", profile, "--project", project, "--json")
	if err != nil || !strings.Contains(output, `"duplicate"`) || strings.Contains(output, "private-") {
		t.Fatalf("duplicate declaration member: %v, %s", err, output)
	}
}

func TestMigrationPreviewKeepsBothClaudeDeclarations(t *testing.T) {
	testrepo.Isolate(t)
	profile, project := testrepo.Dir(t), testrepo.Dir(t)
	testrepo.Write(t, profile, map[string]string{".claude.json": fmt.Sprintf(`{
		"mcpServers":{"calendar":{"url":"https://example.invalid","headers":{"Authorization":"private-header"}}},
		"projects":{%q:{"mcpServers":{"calendar":{"command":"private-command","args":["private-argument"]}}}}
	}`, project)})
	output, err := plain(t, "", "migrate", "preview", "claude-code", "--profile", profile, "--project", project, "--json")
	var got connect.Migration
	if err != nil || strings.Contains(output, "private-") || json.Unmarshal([]byte(output), &got) != nil || len(got.Entries) != 2 {
		t.Fatalf("%v: %s", err, output)
	}
	profileEntry, projectEntry := got.Entries[0], got.Entries[1]
	if profileEntry.Scope != "profile" || profileEntry.Transport != "http" || !profileEntry.Collision ||
		projectEntry.Scope != "project" || projectEntry.Transport != "stdio" || !projectEntry.Collision {
		t.Fatalf("%+v", got.Entries)
	}
}
