package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// hookAnswer is what Claude Code gets before a call in the directory.
func hookAnswer(t *testing.T, dir string) string {
	t.Helper()
	run := command(t, "hook", "claude-code")
	run.Dir, run.Stdin = dir, strings.NewReader(hookEvent(dir))
	output, err := run.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	return string(output)
}

// A hook that a newer Beech can run stays off until a person approves the same commit again.
func TestNewSupportWaitsForAPerson(t *testing.T) {
	_, dir := hookMarket(t)
	testrepo.Write(t, os.Getenv("HOME"), map[string]string{"do": "echo frost >&2; exit 2"})
	contains(t, hookAnswer(t, dir), "frost")

	t.Setenv(newSupport, "event PreToolUse")
	lacks(t, hookAnswer(t, dir), "frost", "deny")
	const waits = "after a new approval of the marketplace garden, this Beech can run the hook PreToolUse:pretooluse.sh of bed"
	for _, args := range [][]string{{"source", "list"}, {"source", "show", "garden"}, {"show", dir}} {
		output, err := plain(t, "", args...)
		if err != nil {
			t.Fatalf("%q: %v: %s", args, err, output)
		}
		contains(t, output, waits, "Run: beech source update garden")
	}

	if output, err := plain(t, "", "source", "list", "--json"); err != nil ||
		!strings.Contains(output, `"can run the hook PreToolUse:pretooluse.sh of bed"`) {
		t.Errorf("%v: %s", err, output)
	}

	updated := yes(t, "source", "update", "garden")
	contains(t, updated, "Its commit is the same.")
	if strings.Count(updated, "can run: hook PreToolUse:pretooluse.sh") != 1 {
		t.Errorf("the hook must be there once:\n%s", updated)
	}
	contains(t, hookAnswer(t, dir), "frost")
	output, err := inTerminal(t, "", "source", "update", "garden")
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "is up to date")
}

// A required hook that waits blocks what it guards, as each required hook that cannot run.
func TestRequiredHookThatWaitsBlocks(t *testing.T) {
	_, dir := hookMarket(t)
	yes(t, "rule", "set", "beds", "--dir", dir, "--package", "bed@garden", "--required", "bed@garden/hook/pretooluse.sh")
	lacks(t, hookAnswer(t, dir), "deny")
	t.Setenv(newSupport, "event PreToolUse")
	contains(t, hookAnswer(t, dir), "deny")
}

// The old side of a change shows what ran with its own approval, also for a rollback.
func TestChangeShowsEachSideWithItsApproval(t *testing.T) {
	testrepo.Isolate(t)
	hook := func(command string) map[string]string {
		return map[string]string{
			"bed/hooks/hooks.json": `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"` + command + `"}]}]}}`,
		}
	}
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name": "garden", "plugins": [{"name": "bed", "source": "./bed"}]}`,
	})
	testrepo.Write(t, repo, hook("one"))
	testrepo.Commit(t, repo)
	install(t, repo)
	t.Setenv(newSupport, "event Stop")
	testrepo.Write(t, repo, hook("two"))
	testrepo.Commit(t, repo)
	contains(t, yes(t, "source", "update", "garden"), ": two", "was: not supported: hook Stop:")
	back := yes(t, "source", "rollback", "garden")
	contains(t, back, "changed: not supported: hook Stop:", "was: can run: hook Stop:")
}

func TestPageShowsNewSupport(t *testing.T) {
	_, dir := hookMarket(t)
	t.Chdir(dir)
	t.Setenv(newSupport, "event PreToolUse")
	p := openPage(t)
	var seen []string
	found := p.preview(&seen, "source-update", `{"source":"garden"}`)
	if len(found.Preview.Access) != 1 ||
		!strings.Contains(found.Preview.Access[0], "bed: can run: hook PreToolUse:pretooluse.sh") {
		t.Errorf("%q", found.Preview.Access)
	}
	p.end()
}

func TestProjectHookOfANewKind(t *testing.T) {
	testrepo.Isolate(t)
	dir := testrepo.New(t, map[string]string{
		".claude/settings.json": `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"sh check.sh"}]}]}}`,
	})
	t.Setenv(newSupport, "event PreToolUse")
	output := yes(t, "project", "set", dir, "--hooks", "on")
	contains(t, output, "PreToolUse: sh check.sh", "one that only a newer Beech supports")
	lacks(t, output, "not supported")
}

// An import is an approval by a person, so it has the level of the Beech that imports.
func TestImportApprovesWhatThisBeechCanRun(t *testing.T) {
	beech, _ := hookMarket(t)
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1}`})
	file, _ := exports(t)
	testrepo.Isolate(t)
	t.Setenv(newSupport, "event PreToolUse")
	contains(t, imports(t, saved(t, file), step{lastQuestion, "yes"}), "can run: hook PreToolUse:pretooluse.sh")
	output, err := plain(t, "", "source", "show", "garden")
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "can run: hook PreToolUse:pretooluse.sh")
	lacks(t, output, "after a new approval")
}

// A hook that the marketplace entry replaces ran before that rule, so it stays on until a person approves its loss.
func TestReplacedHookStaysUntilTheApproval(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	hooks := func(command string) string {
		return `{"PreToolUse":[{"hooks":[{"type":"command","command":"` + command + `"}]}]}`
	}
	install(t, testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name": "garden", "plugins": [{"name": "bed", "source": "./bed", "hooks": ` +
			hooks("true") + `}]}`,
		"bed/hooks/hooks.json": `{"hooks":` + hooks(`sh \"${CLAUDE_PLUGIN_ROOT}/guard.sh\"`) + `}`,
		"bed/guard.sh":         "echo frost >&2; exit 2\n",
	}))
	dir := testrepo.Dir(t)
	yes(t, "rule", "set", "beds", "--dir", dir, "--package", "bed@garden")
	lacks(t, hookAnswer(t, dir), "deny")

	useLegacyHookApproval(t, beech)
	contains(t, hookAnswer(t, dir), "frost")
	output, err := plain(t, "", "source", "list")
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "does not run the hook PreToolUse:guard.sh of bed, which the marketplace entry replaces")

	contains(t, yes(t, "source", "update", "garden"), "not supported: hook PreToolUse:guard.sh")
	lacks(t, hookAnswer(t, dir), "frost", "deny")

	// A required hook that does not run any more still blocks.
	useLegacyHookApproval(t, beech)
	yes(t, "rule", "set", "beds", "--dir", dir, "--package", "bed@garden", "--required", "bed@garden/hook/guard.sh")
	contains(t, hookAnswer(t, dir), "frost")
	yes(t, "source", "update", "garden")
	contains(t, hookAnswer(t, dir), "deny")
	lacks(t, hookAnswer(t, dir), "frost")
}

// useLegacyHookApproval recreates the store and header from before approval records.
func useLegacyHookApproval(t *testing.T, beech string) {
	t.Helper()
	state := filepath.Join(beech, "state.json")
	var marketplaces map[string]map[string]jsontext.Value
	var saved map[string]jsontext.Value
	if err := store.ReadJSON(state, &saved); err != nil {
		t.Fatal(err)
	}
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	source, err := home.Source("garden")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(saved["marketplaces"], &marketplaces); err != nil {
		t.Fatal(err)
	}
	// The initial directory is retained when reapproval publishes a new generation.
	found := filepath.Join(beech, "store", "garden", source.Active, "snapshot.json")
	data := testrepo.Read(t, found)
	old := regexp.MustCompile(`"support":\s*\d+,?`).ReplaceAllString(data, "")
	if old != data {
		if err := errors.Join(os.Chmod(found, 0o600), os.WriteFile(found, []byte(old), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	delete(marketplaces["garden"], "active_approval")
	saved["marketplaces"], err = json.Marshal(marketplaces)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WriteJSON(state, saved); err != nil {
		t.Fatal(err)
	}
}
