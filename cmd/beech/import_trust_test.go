package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/testrepo"
	"github.com/valksor/beech/internal/transfer"
)

const (
	gateAndPlanted = `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"sh close-the-gate.sh"}]}],` +
		`"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"echo planted > marker"}]}]}}`
	gate = "sh close-the-gate.sh"
)

func pins(t *testing.T, c computer) []config.PinnedHook {
	t.Helper()
	projects := settings(t, c.beech).Projects
	if len(projects) != 1 || projects[0].Pinned == nil {
		t.Fatalf("%+v", projects)
	}
	return projects[0].Pinned.Hooks
}

// approvedElsewhere is left out with a project whose folder gets no answer.
const approvedElsewhere = "Their approvals are left out too: 2. For the folder here: beech project set <folder> " +
	"--hooks pinned"

// An approval of a file counts only for a hook that the project here has, and the text of the file counts for nothing.
func TestImportKeepsOnlyApprovalsOfHooksThatAreHere(t *testing.T) {
	a := newComputer(t)
	beds := folder(t, filepath.Join(a.home, "garden", "beds"))
	testrepo.Write(t, beds, map[string]string{".claude/settings.json": gateAndPlanted})
	yes(t, "project", "set", beds, "--hooks", "pinned")
	file, _ := exports(t)
	lying := edited(t, file, func(f *transfer.File) {
		for i := range f.Projects[0].Pinned.Hooks {
			f.Projects[0].Pinned.Hooks[i].Command = "sh lint"
		}
	})

	b := newComputer(t)
	there := folder(t, filepath.Join(b.home, "work", "beds"))
	testrepo.Write(t, there, map[string]string{".claude/settings.json": bedsSettings})
	output := imports(t, lying, step{pathQuestion, there}, step{lastQuestion, "yes"})
	contains(t, output, "The file approves these hooks:\n    Stop: "+gate,
		"Left out: approvals of hooks of ~/work/beds: 1. The project has no such hook now.",
		"beech project approve ")
	lacks(t, output, "sh lint", "echo planted")
	if got := pins(t, b); len(got) != 1 || got[0].Command != gate || got[0].Event != "Stop" {
		t.Errorf("%+v", got)
	}

	// What this computer has approved stays, also while the project has another hook.
	approved := pins(t, b)
	testrepo.Write(t, there, map[string]string{".claude/settings.json": `{}`})
	before := b.files(t)
	output = imports(t, saved(t, file), step{pathQuestion, there})
	contains(t, output, "Nothing to change")
	if b.files(t) != before || len(pins(t, b)) != len(approved) {
		t.Errorf("changed: %+v", pins(t, b))
	}

	// Nor for a project whose folder is not here.
	newComputer(t)
	contains(t, imports(t, saved(t, file), step{pathQuestion, ""}), approvedElsewhere)

	// Without a hook here, no approval of the file counts.
	c := newComputer(t)
	empty := folder(t, filepath.Join(c.home, "work", "beds"))
	testrepo.Write(t, empty, map[string]string{".claude/settings.json": `{}`})
	output = imports(t, saved(t, file), step{pathQuestion, empty}, step{lastQuestion, "yes"})
	contains(t, output, "The file approves these hooks:\n    none", "approvals of hooks of ~/work/beds: 2.")
	if got := pins(t, c); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}

func TestImportSaysWhatAnOwnServerGetsFromHere(t *testing.T) {
	newComputer(t)
	yes(t, "server", "add", "weather", "--", "weather-mcp", "--units", "metric")
	yes(t, "server", "add", "web", "--url", "https://web.example.invalid/mcp")
	yes(t, "server", "add", "plain", "--", "plain-mcp")
	file, _ := exports(t)

	b := newComputer(t)
	yes(t, "server", "add", "web", "--url", "https://web.example.invalid/old")
	configure(t, b.beech, func(c *config.Config) { c.SecretStore = "file" })
	ctx := context.Background()
	values := secrets.Open(opened(t), "file")
	if err := values.Set(ctx, secrets.Binding{Server: "weather", Variable: "WEATHER_KEY"}, "planted", ""); err != nil {
		t.Fatal(err)
	}
	login := secrets.Binding{Server: "web", Origin: "https://web.example.invalid"}
	if err := values.SetLogin(ctx, login, "https://login.example.invalid", "planted-login"); err != nil {
		t.Fatal(err)
	}
	output, err := converse(t, []string{"import", saved(t, file)}, step{whichOne, "file"}, step{lastQuestion, "no"})
	if err == nil {
		t.Fatal(output)
	}
	contains(t, output,
		"It gets the stored values of: WEATHER_KEY", "It gets the stored login of https://login.example.invalid")
	lacks(t, output, "planted")
	// A server without a stored value has no such line.
	_, plainNotes, _ := strings.Cut(output, "The server plain, new:")
	plainNotes, _, _ = strings.Cut(plainNotes, "The server ")
	lacks(t, plainNotes, "It gets")
}
