package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/config"
	profiles "github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/testrepo"
)

// frostLab has a command that only a person may run, and one that each may run.
func frostLab(t *testing.T) *lab {
	t.Helper()
	return newLab(t, func(l *lab) map[string]any {
		l.files["beds/commands/frost.md"] = "---\ndescription: Turn frost warnings on.\n" +
			"disable-model-invocation: true\n---\nWarn for $ARGUMENTS.\n"
		l.files["beds/commands/sow.md"] = "---\ndescription: Sow one bed.\n---\nSow.\n"
		return map[string]any{"beds": l.program("beds", nil)}
	})
}

// profile connects a profile of the client, with its hook entry if hooks says so, and returns its ID.
func (l *lab) profile(client string, hooks bool) string {
	l.t.Helper()
	profile := config.Profile{Client: client, Directory: testrepo.Dir(l.t)}
	data, err := json.Marshal([]config.Profile{profile})
	if err != nil {
		l.t.Fatal(err)
	}
	file := testrepo.Read(l.t, l.beech+"/config.json")
	testrepo.Write(l.t, l.beech, map[string]string{
		"config.json": strings.Replace(file, `"version":1,`, `"version":1,"profiles":`+string(data)+`,`, 1),
	})
	if hooks {
		setup, err := profiles.PrepareHooks(profile)
		if err != nil {
			l.t.Fatal(err)
		}
		name := "settings.json"
		if client == config.ClientCodex {
			name = "hooks.json"
		}
		testrepo.Write(l.t, profile.Directory, map[string]string{name: setup.Entry})
	}
	return profile.ID()
}

// prompted are the prompts of a client, and what it gets for the person-only one and for a name that does not exist.
func prompted(t *testing.T, l *lab, id, client, version string) (names []string, frost, unknown string) {
	t.Helper()
	caller := l.caller
	caller.Profile = id
	c := connectNamed(t, caller, nil, version, client)
	list, err := c.session.ListPrompts(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, listed := range list.Prompts {
		names = append(names, listed.Name)
		if listed.Name == "beds:frost" && !strings.HasPrefix(listed.Description, personMark) {
			t.Errorf("description %q", listed.Description)
		}
	}
	get := func(name string) string {
		result, err := c.session.GetPrompt(context.Background(), &mcp.GetPromptParams{
			Name: name, Arguments: map[string]string{"arguments": "north"},
		})
		if err != nil {
			return strings.ReplaceAll(err.Error(), name, "NAME")
		}
		return result.Messages[0].Content.(*mcp.TextContent).Text
	}
	return names, get("beds:frost"), get("beds:absent")
}

func TestOnlyAPersonGetsAPersonOnlyPrompt(t *testing.T) {
	for name, row := range map[string]struct {
		profile, client string
		hooks, listed   bool
	}{
		"Claude Code with the hook entry":    {config.ClientClaude, claudeCode, true, true},
		"Claude Code without the hook entry": {config.ClientClaude, claudeCode, false, false},
		"Claude Code without a profile":      {"", claudeCode, false, false},
		"another client of the profile":      {config.ClientClaude, "t", true, false},
		"Codex":                              {config.ClientCodex, codex, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			l := frostLab(t)
			id := ""
			if row.profile != "" {
				id = l.profile(row.profile, row.hooks)
			}
			for _, version := range []string{oldVersion, newProtocol} {
				names, frost, unknown := prompted(t, l, id, row.client, version)
				if !strings.Contains(strings.Join(names, " "), "beds:sow") {
					t.Errorf("%s: %v", version, names)
				}
				listed := strings.Contains(strings.Join(names, " "), "frost")
				if listed != row.listed {
					t.Errorf("%s: listed %v", version, names)
				}
				if row.listed && !strings.Contains(frost, "Warn for north.") {
					t.Errorf("%s: %q", version, frost)
				}
				if !row.listed && frost != unknown {
					t.Errorf("%s: %q and %q", version, frost, unknown)
				}
			}
		})
	}
}

func TestNoToolReturnsOrRunsAPersonOnlyCommand(t *testing.T) {
	l := frostLab(t)
	caller := l.caller
	caller.Profile = l.profile(config.ClientClaude, true)
	c := connectNamed(t, caller, nil, "", claudeCode)
	for _, query := range []map[string]any{{}, {"query": "frost"}, {"query": "beds:frost"}} {
		for _, found := range c.find(query).Matches {
			if strings.Contains(found.Name, "frost") {
				t.Errorf("search %v: %v", query, found)
			}
		}
	}
	for _, name := range []string{"beds:frost", "frost"} {
		got := c.invoke("load", map[string]any{"name": name})
		if !got.IsError || strings.Contains(said(got), "Warn for") {
			t.Errorf("load %s: %q", name, said(got))
		}
	}
	caller.Direct = true
	directly := connectNamed(t, caller, nil, "", claudeCode)
	for name := range directly.toolList() {
		if strings.Contains(name, "frost") {
			t.Errorf("direct tool %s", name)
		}
	}
}
