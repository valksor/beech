package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/testrepo"
)

const (
	approvesHooks = "A yes also approves these changed hooks:"
	harvest       = "seeds@garden/command/harvest"
	offLost       = "No longer turned off: " + harvest
	sandboxLost   = "No longer in the sandbox: tools@garden"
	requiredLost  = "Removes the required hook: " + frostHook
)

// seen is what a terminal shows before the question, which gets a no.
func seen(t *testing.T, args ...string) string {
	t.Helper()
	output, err := converse(t, args, step{"Type yes", "no"})
	if err == nil || !strings.Contains(output, "not approved") {
		t.Fatalf("%v: %v: %s", args, err, output)
	}
	return strings.ReplaceAll(output, "\r\n", "\n")
}

func TestProjectSetSaysWhichChangedHooksItApproves(t *testing.T) {
	isolate(t)
	dir := testrepo.Dir(t)
	testrepo.Write(t, dir, map[string]string{
		"check.sh": "true\n",
		".claude/settings.json": `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[` +
			`{"type":"command","command":"sh check.sh"}]}]}}`,
	})
	set := []string{"project", "set", dir, "--hooks", "pinned"}
	lacks(t, seen(t, set...), approvesHooks)
	yes(t, set...)
	lacks(t, seen(t, set...), approvesHooks, "changed file check.sh")

	testrepo.Write(t, dir, map[string]string{"check.sh": "false\n"})
	changed := "changed file check.sh of the hook PreToolUse on Bash: sh check.sh"
	for _, args := range [][]string{
		set, {"project", "set", dir, "--hooks", "pinned", "--sandbox"}, {"project", "set", dir, "--hooks", "on"},
	} {
		contains(t, seen(t, args...), approvesHooks, changed)
	}
	// An entry that pins nothing has no approval to change.
	yes(t, "project", "set", dir, "--hooks", "on")
	lacks(t, seen(t, set...), approvesHooks)
}

func TestARuleThatProtectsLessSaysWhat(t *testing.T) {
	g := newComputer(t)
	beds := folder(t, filepath.Join(g.home, "garden", "beds"))
	yes(t, "source", "add", testrepo.Example(t))
	protect := []string{"--off", harvest, "--sandbox", "tools@garden", "--required", frostHook}
	set := func(name string, args ...string) []string {
		return append([]string{"rule", "set", name, "--package", "seeds@garden"}, args...)
	}
	yes(t, set("plot", append([]string{"--dir", beds}, protect...)...)...)

	for _, args := range [][]string{set("plot", "--dir", beds), {"rule", "remove", "plot"}} {
		contains(t, seen(t, args...), offLost, sandboxLost, requiredLost)
	}
	// The same protection in another form is not gone.
	output := seen(t, set("plot", "--dir", beds, "--off", harvest, "--sandbox", "*",
		"--package", "tools@garden", "--required", frostHook)...)
	lacks(t, output, "No longer", "Removes the required hook")

	// A rule that counts for the same folder keeps it. One for a folder below does not.
	yes(t, set("shed", append([]string{"--dir", folder(t, filepath.Join(beds, "shed"))}, protect...)...)...)
	contains(t, seen(t, "rule", "remove", "plot"), offLost, sandboxLost, requiredLost)
	// An "off" of the whole package covers its items.
	yes(t, "rule", "set", "whole", "--global", "--off", "seeds@garden")
	output = seen(t, "rule", "remove", "plot")
	lacks(t, output, offLost)
	contains(t, output, sandboxLost, requiredLost)
	yes(t, set("everywhere", append([]string{"--global"}, protect...)...)...)
	for _, args := range [][]string{set("plot", "--dir", beds), {"rule", "remove", "plot"}} {
		lacks(t, seen(t, args...), "No longer", "Removes the required hook")
	}
}

func TestARuleThatMovesSaysWhereItStillProtects(t *testing.T) {
	g := newComputer(t)
	beds := folder(t, filepath.Join(g.home, "garden", "beds"))
	yes(t, "source", "add", testrepo.Example(t))
	set := func(where ...string) []string {
		return append([]string{"rule", "set", "plot", "--package", "seeds@garden", "--off", harvest,
			"--sandbox", "tools@garden"}, where...)
	}
	yes(t, set("--global")...)
	moved := []string{
		"This rule now turns off " + harvest + " in ", "This rule now puts tools@garden in the sandbox in ",
		"and not in each directory.",
	}
	contains(t, seen(t, set("--dir", beds)...), moved...)
	yes(t, set("--dir", beds)...)
	// A wider place takes nothing away.
	lacks(t, seen(t, set("--global")...), "This rule now")

	// "*" is each package that the rule turns on.
	star := []string{"rule", "set", "star", "--package", "tools@garden", "--sandbox", "*"}
	yes(t, append(star, "--global")...)
	contains(t, seen(t, "rule", "remove", "star"), "No longer in the sandbox: *")
	contains(t, seen(t, append(star, "--dir", beds)...), "This rule now puts all that it turns on in the sandbox in ")
}

func TestARoleThatGetsMoreSaysWhat(t *testing.T) {
	isolate(t)
	answer := func(yesNo string, args ...string) string {
		t.Helper()
		output, _ := answering(t, []string{yesNo + "\n", "no\n"}, args...)
		return output
	}
	answer("yes", "role", "set", "default", "--package", "seeds@garden")
	contains(t, answer("no", "role", "set", "default", "--package", "seeds@garden", "--package", "tools@garden",
		"--write"), "Wider than before: it may write, it gets tools@garden")
	contains(t, answer("no", "role", "set", "default", "--all"),
		"Wider than before: it gets all that the rules allow")
	lacks(t, answer("no", "role", "set", "default"), "Wider than")
	contains(t, answer("no", "role", "remove", "default"),
		"Without a default role, a caller with no role gets all that the rules allow.",
		"Wider than before: it may write, it gets all that the rules allow")

	answer("yes", "role", "set", "helper", "--package", "seeds@garden")
	lacks(t, answer("no", "role", "remove", "helper"), "Wider than")
}

func TestImportSaysWhereAMovedRuleStillProtects(t *testing.T) {
	newGarden(t)
	yes(t, "rule", "set", "garden", "--global", "--package", "seeds@garden", "--off", harvest,
		"--sandbox", "tools@garden")
	file, _ := exports(t)
	b, beds, notes := second(t)
	other := folder(t, filepath.Join(b.home, "other"))
	imports(t, saved(t, file), step{pathQuestion, beds}, step{pathQuestion, notes}, step{lastQuestion, "yes"})

	shown := refusedRule(t, file, beds, notes)
	contains(t, shown(func(r *config.Rule) { r.Global, r.Directory = false, "~/elsewhere" }, step{pathQuestion, other}),
		"This rule now turns off "+harvest+" in ~/other, and not in each directory.",
		"This rule now puts tools@garden in the sandbox in ~/other, and not in each directory.")
	lacks(t, shown(func(r *config.Rule) { r.Sandbox = []string{"*"} }), "This rule now")
}
