package main

import (
	"encoding/json/v2"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/testrepo"
)

// declarations is the example garden with seeds in the working folder, and a role "reader" that may not write.
func declarations(t *testing.T) (beech, dir string) {
	t.Helper()
	beech, dir = sown(t, `{"reader":{"all":true}}`)
	t.Chdir(dir)
	return beech, dir
}

// denied runs beech with a terminal, for a command that must end without a change, and returns its standard error.
// That is a pipe, because a terminal can lose the last text of a program that ends at once.
func denied(t *testing.T, args ...string) string {
	t.Helper()
	master, slave := openPTY(t)
	run := command(t, args...)
	var stderr strings.Builder
	run.Stdin, run.Stdout, run.Stderr = slave, slave, &stderr
	// A command that asks after all gets a no and ends.
	if _, err := io.WriteString(master, "no\n"); err != nil {
		t.Fatal(err)
	}
	failed := run.Run()
	if err := errors.Join(slave.Close(), master.Close()); err != nil {
		t.Fatal(err)
	}
	if failed == nil {
		t.Errorf("%v ran: %s", args, stderr.String())
	}
	return stderr.String()
}

// declare adds a program, and returns what the person read.
func declare(t *testing.T, name, pkg string, command ...string) string {
	t.Helper()
	return yes(t, append([]string{"program", "add", name, pkg, "--"}, command...)...)
}

func programNames(t *testing.T, beech string) []string {
	t.Helper()
	return slices.Sorted(maps.Keys(settings(t, beech).Programs))
}

func TestProgramAddIsRefused(t *testing.T) {
	beech, _ := declarations(t)
	before := testrepo.Read(t, filepath.Join(beech, "config.json"))
	for _, args := range [][]string{{"program", "add", "rows", "seeds@garden", "--", "rows"}, {"program", "remove", "rows"}} {
		if output, err := plain(t, "yes\n", args...); err == nil || !strings.Contains(output, "needs an interactive terminal") {
			t.Errorf("%v: %v: %s", args, err, output)
		}
	}
	refused := func(want string, args ...string) {
		t.Helper()
		if output := denied(t, append([]string{"program", "add"}, args...)...); !strings.Contains(output, want) {
			t.Errorf("%v: %s", args, output)
		}
	}
	for _, name := range []string{"a__b", "_a", "a_", "a.b", "a b", "", strings.Repeat("a", 41)} {
		refused("cannot be the name of a program", name, "seeds@garden", "--", "rows")
	}
	for _, command := range [][]string{{"/bin/ls"}, {"sh", "-c", "echo"}, {"sh"}, {"none"}, {"bun", "scripts/sow.sh"}} {
		refused("is not a program of the package", append([]string{"rows", "seeds@garden", "--"}, command...)...)
	}
	refused("no installed package is", "rows", "seeds@shed", "--", "rows")
	refused("program add takes a name", "rows", "seeds@garden", "rows")
	refused("program add takes a name", "rows", "seeds@garden", "--")
	refused("needs 2 argument(s)", "rows", "--", "rows")
	if got := testrepo.Read(t, filepath.Join(beech, "config.json")); got != before {
		t.Errorf("a refused command changed config.json: %s", got)
	}
}

func TestProgramsOfTheGarden(t *testing.T) {
	beech, dir := declarations(t)
	add := []string{"program", "add", "rows", "seeds", "--description", "Count the rows", "--arguments", "--", "rows"}
	contains(t, no(t, beech, add...), "program rows, reference seeds@garden/program/rows", "old: (none)")

	reader := connectAgent(t, dir, "--role", "reader")
	reader.refused("load", "name", "program_rows", "is not available")

	contains(t, yes(t, add...), "old: (none)", "It starts: ", "/bin/rows",
		"An agent can run it without a question, outside the sandbox of its client, also with a role that may not write.",
		"An update of the package can change what it does.", "its output can show them to an agent",
		"An agent can add any argument")
	if got := settings(t, beech).Programs["rows"]; got.Package != "seeds@garden" || got.Source == "" || !got.Arguments ||
		!slices.Equal(got.Command, []string{"rows"}) || got.Description != "Count the rows" {
		t.Errorf("declared: %+v", got)
	}

	// The same agent gets it without a new start, in both forms.
	reader.gets("search", "query", "rows", "program_rows", "Count the rows")
	reader.gets("load", "name", "program_rows", "Call it with call_read", "It runs: rows")
	call := func(a agent, tool string, arguments map[string]any) {
		t.Helper()
		if text, failed := a.call(tool, arguments); failed || !strings.Contains(text, "2 rows") {
			t.Errorf("%s: %s", tool, text)
		}
	}
	call(reader, "call_read", map[string]any{"tool": "program_rows", "arguments": map[string]any{"args": []string{"50"}}})
	direct := connectAgent(t, dir, "--role", "reader", "--tools", "direct")
	if names, _ := direct.tools(); !slices.Contains(names, "program_rows") || slices.Contains(names, "call_read") {
		t.Errorf("direct: %v", names)
	}
	call(direct, "program_rows", map[string]any{"args": []string{"50"}})

	output := denied(t, "program", "add", "Rows", "seeds@garden", "--", "rows")
	contains(t, output, `the name "Rows" is taken: "rows" is a program`)
	contains(t, declare(t, "sow", "seeds@garden", "scripts/sow.sh", "50"), "scripts/sow.sh 50")
	// The same name again changes the declaration.
	changed := declare(t, "sow", "seeds@garden", "sh", "scripts/sow.sh", "75")
	contains(t, changed, `old: {"source":`, `"command":["scripts/sow.sh","50"]`, `"command":["sh","scripts/sow.sh","75"]`)
	lacks(t, changed, "any argument")

	list, err := plain(t, "", "program", "list")
	if err != nil {
		t.Fatalf("%v: %s", err, list)
	}
	contains(t, list, "rows (seeds@garden): rows, and arguments of the agent\n  Count the rows\n",
		"sow (seeds@garden): sh scripts/sow.sh 75\n")
	lacks(t, list, "problem")
	output, err = plain(t, "", "program", "list", "--json")
	var listed programList
	if err == nil {
		err = json.Unmarshal([]byte(output), &listed)
	}
	if err != nil || len(listed.Programs) != 2 || listed.Programs[0].Name != "rows" || !listed.Programs[0].Arguments ||
		listed.Programs[0].Source == "" || listed.Programs[0].Problem != "" {
		t.Errorf("%v: %s", err, output)
	}

	here, err := plain(t, "", "show")
	if err != nil {
		t.Fatalf("%v: %s", err, here)
	}
	contains(t, here, "programs:\n  rows (seeds@garden): rows, and arguments of the agent\n")
	elsewhere, err := plain(t, "", "show", testrepo.Dir(t))
	if err != nil {
		t.Fatalf("%v: %s", err, elsewhere)
	}
	contains(t, elsewhere, "rows, and arguments of the agent, not offered: no matching rule turns it on")
	output, err = plain(t, "", "show", "--json")
	var view shown
	if err == nil {
		err = json.Unmarshal([]byte(output), &view)
	}
	if err != nil || len(view.Programs) != 2 || view.Programs[1].Name != "sow" || view.Programs[1].Reason != "" ||
		!slices.Equal(view.Programs[1].Command, []string{"sh", "scripts/sow.sh", "75"}) {
		t.Errorf("%v: %s", err, output)
	}

	const ref = "seeds@garden/program/rows"
	yes(t, "rule", "set", "extra", "--global", "--item", ref, "--item", "seeds@garden/program/sow", "--off", ref)
	yes(t, "role", "set", "picker", "--item", ref, "--item", "seeds@garden/program/sow")
	contains(t, no(t, beech, "program", "remove", "rows"), "its declaration in config.json",
		`the rule "extra" loses `+ref, `the role "picker" loses `+ref)
	contains(t, denied(t, "program", "remove", "Rows"), `"Rows" is written rows`)
	yes(t, "program", "remove", "rows")
	got := settings(t, beech)
	want := []string{"seeds@garden/program/sow"}
	rule := got.Rules[slices.IndexFunc(got.Rules, func(r config.Rule) bool { return r.Name == "extra" })]
	if !slices.Equal(programNames(t, beech), []string{"sow"}) || !slices.Equal(rule.Items, want) || len(rule.Off) != 0 ||
		!slices.Equal(got.Roles["picker"].Items, want) {
		t.Errorf("after the removal: %+v %+v", got.Rules, got.Roles)
	}
	reader.refused("load", "name", "program_rows", "is not available")
}

func TestProgramsGoWithTheirPackageAndSource(t *testing.T) {
	beech, _ := declarations(t)
	repo := t.TempDir()
	testrepo.Write(t, repo, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"shed","plugins":[{"name":"a","source":"./a"}]}`,
		"a/bin/tick":                      "#!/bin/sh\necho tick\n",
	})
	if err := os.Chmod(filepath.Join(repo, "a/bin/tick"), 0o755); err != nil {
		t.Fatal(err)
	}
	testrepo.Commit(t, repo)
	install(t, repo)
	declare(t, "tick", "a@shed", "tick")
	declare(t, "rows", "seeds@garden", "rows")
	declare(t, "spacing", "tools@garden", "scripts/spacing.sh")

	// A rule that names only a program of a package still needs what that package needs.
	yes(t, "rule", "set", "garden", "--global", "--item", "seeds@garden/program/rows")
	contains(t, denied(t, "package", "remove", "tools@garden"), `the rule "garden" turns on seeds@garden, which needs it`)

	output := no(t, beech, "package", "remove", "seeds@garden")
	contains(t, output, "the program rows that you declared", `the rule "garden" loses seeds@garden/program/rows`)
	lacks(t, output, "tick", "spacing")
	yes(t, "package", "remove", "seeds@garden")
	if got := programNames(t, beech); !slices.Equal(got, []string{"spacing", "tick"}) {
		t.Errorf("after package remove: %v", got)
	}

	output = no(t, beech, "source", "remove", "shed")
	contains(t, output, "the program tick that you declared")
	lacks(t, output, "spacing")
	yes(t, "source", "remove", "shed")
	if got := programNames(t, beech); !slices.Equal(got, []string{"spacing"}) {
		t.Errorf("after source remove: %v", got)
	}
}
