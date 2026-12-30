package main

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/testrepo"
)

// fake makes a runtime that is a shell script.
func fake(t *testing.T, dir, name, content string) string {
	t.Helper()
	testrepo.Write(t, dir, map[string]string{name: "#!/bin/sh\n" + content + "\n"})
	file := filepath.Join(dir, name)
	if err := os.Chmod(file, 0o755); err != nil {
		t.Fatal(err)
	}
	return file
}

// needy is a marketplace whose package asks for runtimes in each way, and for programs that do not count.
func needy(t *testing.T) string {
	t.Helper()
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"m","plugins":[{"name":"a","source":"./a"}]}`,
		"a/skills/s/SKILL.md":             "Text.\n",
		"a/bin/tool":                      "#!/usr/bin/env node\n",
		"a/scripts/absolute":              "#!/usr/bin/ruby\n",
		"a/scripts/not-executable":        "#!/usr/bin/env php\n",
		"a/.mcp.json": `{"mcpServers":{"one":{"command":"python3"},` +
			`"two":{"command":"${CLAUDE_PLUGIN_ROOT}/jq"}}}`,
		"a/hooks/hooks.json": `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"deno run x"},` +
			`{"type":"command","command":"sh x"}]}]}}`,
		"a/commands/c.md": "---\nhooks:\n  Stop:\n    - hooks:\n        - type: command\n          command: bun x\n---\n",
	})
	testrepo.Git(t, repo, "", "update-index", "--chmod=+x", "a/bin/tool", "a/scripts/absolute")
	testrepo.Git(t, repo, "", "commit", "--quiet", "--message", "executable")
	return repo
}

// runtimePath sets a PATH with only the folder of the fake runtimes, Git and the system.
func runtimePath(t *testing.T) (fakes string) {
	t.Helper()
	fakes = testrepo.Dir(t)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(git, filepath.Join(fakes, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakes+":.:/usr/bin:/bin")
	return fakes
}

func TestSourceAddRecordsRuntimes(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	repo := needy(t)
	fakes := runtimePath(t)
	node := fake(t, fakes, "node", "echo v22.1.0")
	python := fake(t, fakes, "python3", `printf 'Python \033[2J\007 3.12.1\n'`)
	bun := fake(t, fakes, "bun", "exit 1")
	// The terminal tests start in a folder of this package, and a relative PATH entry must not find a program there.
	work := testrepo.Dir(t)
	fake(t, work, "deno", "echo 1.0.0")
	t.Chdir(work)

	output, err := inTerminal(t, "no\n", "source", "add", repo)
	if err == nil || !strings.Contains(output, "not approved") {
		t.Fatalf("%v: %s", err, output)
	}
	for _, shown := range []string{
		"Runtimes that the packages need",
		"  node: " + node + ", version 22.1.0",
		"  python3: " + python + ", version 3.12.1",
		"  bun: " + bun + ", not recorded: ",
		"  deno: missing",
	} {
		if at := strings.Index(output, shown); at < 0 || at > strings.Index(output, "Type yes") {
			t.Errorf("no %q before the question:\n%s", shown, output)
		}
	}
	for _, not := range []string{"ruby:", "php:", "jq:", "sh:"} {
		if strings.Contains(output, "  "+not) {
			t.Errorf("%s does not count:\n%s", not, output)
		}
	}
	if found := controls(output); found != "" {
		t.Errorf("control codes %q", found)
	}
	if _, err := os.Lstat(beech); !os.IsNotExist(err) {
		t.Fatalf("a no records nothing: %v", err)
	}

	if output, err = inTerminal(t, "yes\n", "source", "add", repo); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	want := map[string]config.Runtime{
		"node": {Path: node, Version: "22.1.0"}, "python3": {Path: python, Version: "3.12.1"},
	}
	got := settings(t, beech).Runtimes
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%v, want %v", got, want)
	}
	for name, runtime := range want {
		if target, err := os.Readlink(filepath.Join(beech, "runtimes", name)); err != nil || target != runtime.Path {
			t.Errorf("link of %s: %q %v", name, target, err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(beech, "runtimes"))
	if err != nil || len(entries) != 2 {
		t.Errorf("links: %v %v", entries, err)
	}
}

func TestSourceAddKeepsARuntime(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	repo := needy(t)
	fakes := runtimePath(t)
	fake(t, fakes, "node", "echo v22.1.0")
	own := fake(t, testrepo.Dir(t), "node", "echo v18.0.0")
	if output, err := inTerminal(t, "yes\n", "runtime", "set", "node", own, "--minimum", "20"); err != nil ||
		!strings.Contains(output, "below the minimum 20") {
		t.Fatalf("%v: %s", err, output)
	}
	output, err := inTerminal(t, "yes\n", "source", "add", repo)
	if err != nil || strings.Contains(output, "  node: ") {
		t.Fatalf("%v: %s", err, output)
	}
	want := config.Runtime{Path: own, Version: "18.0.0", Minimum: "20"}
	if got := settings(t, beech).Runtimes["node"]; got != want {
		t.Errorf("%+v", got)
	}
}

func TestSourceAddWithABrokenConfiguration(t *testing.T) {
	beech := testrepo.Isolate(t)
	repo := needy(t)
	runtimePath(t)
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"later":{}}`})
	output, err := inTerminal(t, "yes\n", "source", "add", repo)
	if err == nil || strings.Contains(output, "Type yes") || !strings.Contains(output, "later") {
		t.Errorf("%v: %s", err, output)
	}
	if _, err := os.Lstat(filepath.Join(beech, "state.json")); !os.IsNotExist(err) {
		t.Errorf("nothing may change: %v", err)
	}
	// A marketplace that needs no runtime does not read the file.
	if output, err := inTerminal(t, "yes\n", "source", "add", testrepo.New(t, testrepo.Market("plain"))); err != nil {
		t.Errorf("%v: %s", err, output)
	}
}

func TestRuntimeCommands(t *testing.T) {
	beech, dir := sown(t, "")
	fakes := testrepo.Dir(t)
	// Not "$0": the program runs through its link.
	node := fake(t, fakes, "node", `cat "`+fakes+`/node.version" 2>/dev/null || echo v22.1.0`)
	// The recorded runtime comes before the one of the client.
	client := testrepo.Dir(t)
	fake(t, client, "node", "echo v1.0.0")
	t.Setenv("PATH", client+":"+os.Getenv("PATH"))
	link := filepath.Join(beech, "runtimes", "node")
	file := filepath.Join(beech, "config.json")

	for name, args := range map[string][]string{
		"no program": {"node", filepath.Join(fakes, "absent")}, "a bad name": {"a/b", node},
		"a bad minimum": {"node", node, "--minimum", "new"},
	} {
		before := testrepo.Read(t, file)
		output, err := inTerminal(t, "yes\n", append([]string{"runtime", "set"}, args...)...)
		if err == nil || strings.Contains(output, "Type yes") || testrepo.Read(t, file) != before {
			t.Errorf("%s: %v: %s", name, err, output)
		}
	}
	if output, err := inTerminal(t, "no\n", "runtime", "set", "node", node); err == nil {
		t.Errorf("a no: %s", output)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("a no makes no link: %v", err)
	}
	output, err := inTerminal(t, "yes\n", "runtime", "set", "node", node, "--minimum", "20")
	if err != nil || !strings.Contains(output, "old: (none)") || strings.Contains(output, "below") {
		t.Fatalf("%v: %s", err, output)
	}
	// A link cannot point to itself or to another link.
	output, err = inTerminal(t, "yes\n", "runtime", "set", "other", link)
	if err == nil || !strings.Contains(output, "cannot point into") {
		t.Errorf("%v: %s", err, output)
	}
	// Other changes keep the runtimes.
	if output, err := inTerminal(t, "yes\n", "rule", "set", "other", "--global"); err != nil {
		t.Fatalf("%v: %s", err, output)
	}

	run := func() (string, string) {
		t.Helper()
		stdout, stderr, err := beechIn(t, dir, "run", "seeds", "--", "node")
		if err != nil {
			t.Fatalf("%v: %q", err, stderr)
		}
		return strings.TrimSpace(stdout), stderr
	}
	list := func() listedRuntime {
		t.Helper()
		output, err := plain(t, "", "runtime", "list", "--json")
		var found []listedRuntime
		if err != nil || json.Unmarshal([]byte(output), &found) != nil || len(found) != 1 {
			t.Fatalf("%v: %s", err, output)
		}
		return found[0]
	}
	if stdout, stderr := run(); stdout != "v22.1.0" || stderr != "" {
		t.Errorf("run: %q %q", stdout, stderr)
	}
	if got := list(); got.Path != node || got.Version != "22.1.0" || got.Current != "22.1.0" || got.BelowMinimum ||
		got.Problems != nil {
		t.Errorf("%+v", got)
	}

	// The version that the program has now is shown, also when it fell below the minimum.
	testrepo.Write(t, fakes, map[string]string{"node.version": "v19.0.0\n"})
	if got := list(); got.Version != "22.1.0" || got.Current != "19.0.0" || !got.BelowMinimum {
		t.Errorf("%+v", got)
	}
	text, err := plain(t, "", "runtime", "list")
	if err != nil || !strings.Contains(text, "node  "+node+"  recorded 22.1.0  now 19.0.0  below the minimum 20") {
		t.Errorf("%v: %s", err, text)
	}
	// Recorded again, the version below the minimum gives a warning at each run.
	if output, err := inTerminal(t, "yes\n", "runtime", "set", "node", node, "--minimum", "20"); err != nil ||
		!strings.Contains(output, "The version 19.0.0 is below the minimum 20.") {
		t.Fatalf("%v: %s", err, output)
	}
	if stdout, stderr := run(); stdout != "v19.0.0" ||
		stderr != "beech: warning: the runtime \"node\" has the version 19.0.0, below the minimum 20\n" {
		t.Errorf("run: %q %q", stdout, stderr)
	}
	if err := os.Remove(node + ".version"); err != nil {
		t.Fatal(err)
	}
	if output, err := inTerminal(t, "yes\n", "runtime", "set", "node", node); err != nil {
		t.Fatalf("%v: %s", err, output)
	}

	// A wrong link and a link without a runtime are reported, and the next change repairs both.
	stray := filepath.Join(beech, "runtimes", "stray")
	if err := errors.Join(os.Remove(link), os.Symlink(filepath.Join(client, "node"), link),
		os.Symlink(node, stray)); err != nil {
		t.Fatal(err)
	}
	wrong := fmt.Sprintf("the link %s points to %q and not to %q", link, filepath.Join(client, "node"), node)
	_, stderr := run()
	shown, err := plain(t, "", "show", dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, report := range []string{stderr, shown} {
		if !strings.Contains(report, wrong) || !strings.Contains(report, stray+" is not a runtime") {
			t.Errorf("not reported:\n%s", report)
		}
	}
	if got := list(); !slices.ContainsFunc(got.Problems, func(p string) bool { return strings.Contains(p, "points to") }) {
		t.Errorf("list: %+v", got)
	}
	if output, err := inTerminal(t, "yes\n", "rule", "remove", "other"); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	if stdout, stderr := run(); stdout != "v22.1.0" || stderr != "" {
		t.Errorf("repaired: %q %q", stdout, stderr)
	}

	if output, err := inTerminal(t, "yes\n", "runtime", "remove", "absent"); err == nil {
		t.Errorf("an unknown name: %s", output)
	}
	if output, err := inTerminal(t, "yes\n", "runtime", "remove", "node"); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) || len(settings(t, beech).Runtimes) != 0 {
		t.Errorf("removed: %v", err)
	}
	if text, err = plain(t, "", "runtime", "list"); err != nil || !strings.Contains(text, "No runtime") {
		t.Errorf("%v: %s", err, text)
	}
}
