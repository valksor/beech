package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

func opened(t *testing.T) store.Store {
	t.Helper()
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	return home
}

func sourceOf(t *testing.T, name string) store.Source {
	t.Helper()
	found, err := opened(t).Source(name)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// yes runs a command that asks one question, and fails when the command does.
func yes(t *testing.T, args ...string) string {
	t.Helper()
	output, err := inTerminal(t, "yes\n", args...)
	if err != nil {
		t.Fatalf("%v: %v: %s", args, err, output)
	}
	// A terminal ends its lines with "\r\n".
	return strings.ReplaceAll(output, "\r\n", "\n")
}

// no answers a question with no, and checks that no file of the home folder changed.
func no(t *testing.T, beech string, args ...string) string {
	t.Helper()
	files := func() string {
		return testrepo.Read(t, filepath.Join(beech, "state.json")) + testrepo.Read(t, filepath.Join(beech, "config.json"))
	}
	before := files()
	output, err := inTerminal(t, "no\n", args...)
	if err == nil || !strings.Contains(output, "not approved") {
		t.Errorf("%v: %v: %s", args, err, output)
	}
	if files() != before {
		t.Errorf("%v: a no changed a file", args)
	}
	return strings.ReplaceAll(output, "\r\n", "\n")
}

func contains(t *testing.T, output string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(output, want) {
			t.Errorf("the output has no %q:\n%s", want, output)
		}
	}
}

func lacks(t *testing.T, output string, unwanted ...string) {
	t.Helper()
	for _, text := range unwanted {
		if strings.Contains(output, text) {
			t.Errorf("the output has %q:\n%s", text, output)
		}
	}
}

func there(path ...string) bool {
	_, err := os.Lstat(filepath.Join(path...))
	return err == nil
}

func skill(header, body string) string { return "---\n" + header + "\n---\n" + body + "\n" }

func link(t *testing.T, target, name string) {
	t.Helper()
	if err := os.RemoveAll(name); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

func mode(t *testing.T, file string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(file, mode); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateRepairsTheActiveSnapshot(t *testing.T) {
	testrepo.Isolate(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	yes(t, "source", "add", repo)
	home := opened(t)
	for _, step := range []string{"missing skill", "missing header", "malformed header", "changed approval", "new commit over damage"} {
		t.Run(step, func(t *testing.T) {
			before := sourceOf(t, "m")
			snapshot, err := home.CheckSnapshot("m", before)
			if err != nil {
				t.Fatal(err)
			}
			header := filepath.Join(snapshot.Dir, "snapshot.json")
			switch step {
			case "missing skill", "new commit over damage":
				dir := filepath.Join(store.PackageDir(snapshot.Dir, "m", "a", snapshot.Commits[0].Commit[:12]), "skills", "s")
				mode(t, dir, 0o700)
				if err := os.Remove(filepath.Join(dir, "SKILL.md")); err != nil {
					t.Fatal(err)
				}
				mode(t, dir, 0o555)
				if step == "new commit over damage" {
					testrepo.Write(t, repo, map[string]string{"a/skills/s/SKILL.md": skill("description: one", "new text")})
					testrepo.Commit(t, repo)
				}
			case "missing header":
				mode(t, snapshot.Dir, 0o700)
				if err := os.Remove(header); err != nil {
					t.Fatal(err)
				}
				mode(t, snapshot.Dir, 0o555)
			case "malformed header", "changed approval":
				data := "{"
				if step == "changed approval" {
					var fields map[string]json.RawMessage
					if err := json.Unmarshal([]byte(testrepo.Read(t, header)), &fields); err != nil {
						t.Fatal(err)
					}
					fields["support"] = json.RawMessage("0")
					encoded, err := json.Marshal(fields)
					if err != nil {
						t.Fatal(err)
					}
					data = string(encoded)
				}
				mode(t, header, 0o600)
				testrepo.Write(t, snapshot.Dir, map[string]string{"snapshot.json": data})
			}
			if _, err := home.CheckSnapshot("m", before); err == nil {
				t.Fatal("the damaged snapshot passed verification")
			}
			if output, err := inTerminal(t, "no\n", "source", "update", "m"); err == nil ||
				!strings.Contains(output, "Review all of the new snapshot") {
				t.Fatalf("the repair must ask before publication: %v\n%s", err, output)
			}
			if after := sourceOf(t, "m"); after.SnapshotFolder() != before.SnapshotFolder() {
				t.Fatal("a refusal changed the active generation")
			}
			output := yes(t, "source", "update", "m")
			contains(t, output, "Review all of the new snapshot", "Updated the marketplace m")
			lacks(t, output, "is up to date")
			after := sourceOf(t, "m")
			if _, err := home.CheckSnapshot("m", after); err != nil || after.SnapshotFolder() == before.SnapshotFolder() {
				t.Fatalf("the replacement did not publish a verified generation: %v", err)
			}
		})
	}
}

// changing is a marketplace before and after an update that changes each kind of thing.
func changing(t *testing.T) (repo string, change func()) {
	t.Helper()
	market := func(packages ...string) string {
		var entries []string
		for _, name := range packages {
			entries = append(entries, `{"name":"`+name+`","source":"./`+name+`"}`)
		}
		return `{"name":"m","plugins":[` + strings.Join(entries, ",") + `]}`
	}
	manifest := func(version, license, dependency string) string {
		return `{"name":"tools","version":"` + version + `","license":"` + license + `","dependencies":["` + dependency + `"]}`
	}
	hooks := func(command string) string {
		return `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"` + command + `"}]}]}}`
	}
	server := func(url string) string { return `{"mcpServers":{"almanac":{"type":"http","url":"` + url + `"}}}` }
	files := map[string]string{
		".claude-plugin/marketplace.json":     market("tools", "beds", "soil", "old", "fade"),
		"tools/.claude-plugin/plugin.json":    manifest("1.0.0", "MIT", "beds"),
		"tools/hooks/hooks.json":              hooks("sh old-frost.sh"),
		"tools/.mcp.json":                     server("https://old.example.invalid/mcp"),
		"tools/scripts/spacing.sh":            "echo 30\n",
		"tools/skills/pruning/SKILL.md":       skill("description: cut", "Old text."),
		"tools/skills/pruning/one.md":         "one\n",
		"tools/skills/pruning/two.md":         "two\n",
		"tools/skills/pruning/picture.bin":    "a\x00b",
		"tools/skills/gone/SKILL.md":          skill("description: gone", "Text."),
		"tools/skills/marked/SKILL.md":        skill("description: marked\ndisable-model-invocation: true", "Text."),
		"tools/skills/open/SKILL.md":          skill("description: open", "Text."),
		"tools/skills/count/SKILL.md":         skill("description: count", "Text."),
		"tools/skills/count/count.sh":         "echo 1\n",
		"beds/skills/dig/SKILL.md":            skill("description: dig", "Text."),
		"soil/skills/test/SKILL.md":           skill("description: test", "Text."),
		"old/skills/rake/SKILL.md":            skill("description: rake", "Text."),
		"fade/skills/fade/SKILL.md":           skill("description: fade", "Text."),
		"fresh-later/skills/sprout/SKILL.md":  skill("description: sprout", "Text."),
		"fresh-later/bin/sprout":              "#!/bin/sh\n",
		"README.md":                           "Garden.\n",
		"tools/skills/pruning/unchanged.data": "same\n",
	}
	repo = t.TempDir()
	testrepo.Write(t, repo, files)
	mode(t, filepath.Join(repo, "tools/skills/count/count.sh"), 0o755)
	link(t, "one.md", filepath.Join(repo, "tools/skills/pruning/link.md"))
	// A skill text and a program that links reach.
	testrepo.Write(t, repo, map[string]string{"tools/notes/linked.md": skill("description: linked", "Text.")})
	testrepo.Write(t, repo, map[string]string{"tools/scripts/linked.sh": "echo 1\n"})
	mode(t, filepath.Join(repo, "tools/scripts/linked.sh"), 0o755)
	if err := os.Mkdir(filepath.Join(repo, "tools/skills/linked"), 0o755); err != nil {
		t.Fatal(err)
	}
	link(t, "../../notes/linked.md", filepath.Join(repo, "tools/skills/linked/SKILL.md"))
	link(t, "../../scripts/linked.sh", filepath.Join(repo, "tools/skills/count/linked.sh"))
	testrepo.Commit(t, repo)

	return repo, func() {
		for _, gone := range []string{"tools/skills/gone", "old"} {
			remove(t, filepath.Join(repo, gone))
		}
		testrepo.Write(t, repo, map[string]string{
			".claude-plugin/marketplace.json": strings.Replace(market("tools", "beds", "soil", "fade", "fresh-later"),
				`"source":"./fade"`, `"source":"./faded"`, 1),
			"tools/.claude-plugin/plugin.json": manifest("1.1.0", "Apache-2.0", "soil"),
			"tools/hooks/hooks.json":           hooks("sh new-frost.sh"),
			"tools/.mcp.json":                  server("https://new.example.invalid/mcp"),
			// Control codes in the text of a skill and in its description.
			"tools/skills/pruning/SKILL.md": skill(`description: "cut \e[2J"`,
				"New \x1b[31mtext\u009b\u202e\rhidden\n\n!`date`"),
			"tools/skills/pruning/picture.bin": "a\x00c",
			"tools/skills/new/SKILL.md":        skill("description: new", "Text."),
			"tools/skills/marked/SKILL.md":     skill("description: marked", "Text."),
			"tools/skills/open/SKILL.md":       skill("description: open\ndisable-model-invocation: true", "Text."),
			"tools/skills/count/count.sh":      "echo 2\n",
			"tools/notes/linked.md":            skill("description: linked", "Changed text."),
			"tools/scripts/linked.sh":          "echo 2\n",
		})
		mode(t, filepath.Join(repo, "tools/scripts/spacing.sh"), 0o755)
		link(t, "two.md", filepath.Join(repo, "tools/skills/pruning/link.md"))
		testrepo.Commit(t, repo)
	}
}

func TestUpdateShowsEachChange(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	repo, change := changing(t)
	install(t, repo)
	first := sourceOf(t, "m")
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"rules":[` +
		`{"name":"keeps","global":true,"packages":["tools@m"],"items":["tools@m/skill/pruning"]},` +
		`{"name":"loses","global":true,"items":["tools@m/skill/gone"],"off":["old@m"]},` +
		`{"name":"elsewhere","global":true,"packages":["tools@other"]}],` +
		`"roles":{"limited":{"items":["tools@m/skill/gone","tools@m/skill/pruning","fade@m/skill/fade"]}}}`})

	output := yes(t, "source", "update", "m")
	contains(t, output, "The marketplace m is up to date")
	lacks(t, output, "Type yes")

	change()
	output = no(t, beech, "source", "update", "m")
	diff, summary, found := strings.Cut(output, "Summary of the change of the marketplace m:")
	if !found {
		t.Fatalf("no summary:\n%s", output)
	}
	contains(t, diff,
		"diff --git a/tools/skills/pruning/SKILL.md b/tools/skills/pruning/SKILL.md", "-Old text.",
		`+New \x1b[31mtext\u009b\u202e\rhidden`, "old-frost.sh", "new-frost.sh",
		"https://new.example.invalid/mcp", `+{"name":"tools","version":"1.1.0","license":"Apache-2.0","dependencies":["soil"]}`,
		"old mode 100644\nnew mode 100755", "-one.md", "+two.md",
		"Binary files a/tools/skills/pruning/picture.bin and b/tools/skills/pruning/picture.bin differ",
		"--- a/tools/skills/gone/SKILL.md", "+++ b/tools/skills/new/SKILL.md")
	contains(t, summary,
		"old commit: ", "new commit: ",
		"Changed: package tools@m",
		"version: 1.0.0 to 1.1.0",
		"license: MIT to Apache-2.0",
		"added: depends on: soil@m", "removed: depends on: beds@m",
		"changed: can run: hook PreToolUse:command-", "on Bash: sh new-frost.sh", "was: can run: hook PreToolUse:command-",
		"changed: can run: mcp-server almanac", "https://new.example.invalid/mcp",
		"added: can run: inline shell in the skill tools:pruning",
		"changed: can run: executable file skills/count/count.sh in the skill tools:count",
		"changed: can run: executable file skills/count/linked.sh in the skill tools:count",
		"changed: skill tools:linked: linked",
		"added: skill tools:new: new", "removed: skill tools:gone: gone",
		"removed the mark [only a person can run it]: skill tools:marked",
		"added the mark [only a person can run it]: skill tools:open",
		`changed: skill tools:pruning: cut \x1b[2J`, "changed: skill tools:count",
		"changed file: scripts/spacing.sh (mode 100644 to 100755)",
		"changed file: skills/pruning/link.md (link from one.md to two.md)",
		"changed file: skills/pruning/picture.bin (content)",
		"Added:\nPackage fresh-later@m, version ", "can run: program sprout (bin/sprout)",
		"Removed: package old@m",
		"Package fade@m is no longer available",
		`the rule "loses" names tools@m/skill/gone, which the new snapshot does not have`,
		`the rule "loses" names old@m, which the new snapshot does not have`,
		`the role "limited" names tools@m/skill/gone, which the new snapshot does not have`,
		`the role "limited" names fade@m/skill/fade, which the new snapshot does not have`,
	)
	// A version that only names the commit is no change.
	lacks(t, summary, "package beds@m", "package soil@m", "Nothing in the packages changed",
		`the rule "keeps"`, `"elsewhere"`, "names tools@m/skill/pruning", "unchanged.data")
	if found := controls(output); found != "" {
		t.Errorf("the output has control codes %q:\n%q", found, output)
	}

	// load and beech run use the new version only after a yes.
	dir := testrepo.Dir(t)
	loaded := func() string {
		item, err := catalog.Resolve(catalog.Caller{Dir: dir, Role: scope.DefaultRole}).Find("tools:pruning", "")
		if err != nil {
			t.Fatal(err)
		}
		return testrepo.Read(t, filepath.Join(item.Root, item.Info.File))
	}
	running := func() string {
		stdout, stderr, err := beechIn(t, dir, "run", "tools", "--", "sh", "-c", `cat "$CLAUDE_PLUGIN_ROOT/skills/pruning/SKILL.md"`)
		if err != nil {
			t.Fatalf("%v: %s", err, stderr)
		}
		return stdout
	}
	if !strings.Contains(loaded(), "Old text.") || !strings.Contains(running(), "Old text.") {
		t.Error("a no must keep the old version")
	}
	yes(t, "source", "update", "m")
	second := sourceOf(t, "m")
	if second.Active == first.Active || second.Previous != first.Active {
		t.Errorf("%+v", second)
	}
	if !strings.Contains(loaded(), "New ") || !strings.Contains(running(), "New ") {
		t.Error("load and run must use the new version")
	}
	for _, args := range [][]string{{"source", "list"}, {"source", "list", "--json"}, {"source", "show", "m"},
		{"source", "show", "m", "--json"}} {
		output, err := plain(t, "", args...)
		if err != nil || !strings.Contains(output, first.Active) || !strings.Contains(output, second.Active) {
			t.Errorf("%v: %v: %s", args, err, output)
		}
	}

	// Rollback: once with a no, once, and again to go forward.
	output = no(t, beech, "source", "rollback", "m")
	// A rollback shows the difference of the files, as the update did.
	contains(t, output, "version: 1.1.0 to 1.0.0", "removed: skill tools:new", "added: skill tools:gone", "diff --git")
	yes(t, "source", "rollback", "m")
	if got := sourceOf(t, "m"); got.Active != first.Active || got.Previous != second.Active {
		t.Errorf("%+v", got)
	}
	if !strings.Contains(loaded(), "Old text.") {
		t.Error("a rollback must bring the old version back")
	}
	yes(t, "source", "rollback", "m")
	if got := sourceOf(t, "m"); got.Active != second.Active || got.Previous != second.Previous {
		t.Errorf("%+v", got)
	}
}

func TestUpdateWithoutPackageChanges(t *testing.T) {
	beech := testrepo.Isolate(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	install(t, repo)
	output, err := inTerminal(t, "yes\n", "source", "rollback", "m")
	if err == nil || !strings.Contains(output, "has no previous snapshot") || strings.Contains(output, "Type yes") {
		t.Errorf("%v: %s", err, output)
	}
	testrepo.Write(t, repo, map[string]string{"README.md": "Garden.\n"})
	testrepo.Commit(t, repo)
	output = yes(t, "source", "update", "m")
	contains(t, output, "+++ b/README.md", "Nothing in the packages changed.")

	testrepo.Write(t, repo, map[string]string{
		".claude-plugin/marketplace.json": testrepo.Market("other")[".claude-plugin/marketplace.json"],
	})
	testrepo.Commit(t, repo)
	before := testrepo.Read(t, filepath.Join(beech, "state.json"))
	output, err = inTerminal(t, "yes\n", "source", "update", "m")
	if err == nil || !strings.Contains(output, `names the marketplace "other"`) || strings.Contains(output, "Type yes") {
		t.Errorf("%v: %s", err, output)
	}
	if testrepo.Read(t, filepath.Join(beech, "state.json")) != before {
		t.Error("state.json changed")
	}
}

func TestChangesOfASourceNeedATerminal(t *testing.T) {
	beech := testrepo.Isolate(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	install(t, repo)
	testrepo.Write(t, repo, map[string]string{"README.md": "x"})
	testrepo.Commit(t, repo)
	testrepo.Write(t, beech, map[string]string{
		"config.json": `{"version":1,"rules":[{"name":"r","global":true,"packages":["a@m"]}]}`,
		"data/m/a/x":  "x",
	})
	// A fetch would fail with another message.
	if err := os.Rename(repo, repo+"-gone"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { remove(t, repo+"-gone") })
	state, settings := testrepo.Read(t, filepath.Join(beech, "state.json")), testrepo.Read(t, filepath.Join(beech, "config.json"))
	for _, args := range [][]string{
		{"source", "update", "m"}, {"source", "rollback", "m"}, {"source", "remove", "m"}, {"package", "remove", "a@m"},
	} {
		output, err := plain(t, "yes\n", args...)
		if err == nil || !strings.Contains(output, "needs an interactive terminal") {
			t.Errorf("%v: %v: %s", args, err, output)
		}
	}
	if testrepo.Read(t, filepath.Join(beech, "state.json")) != state ||
		testrepo.Read(t, filepath.Join(beech, "config.json")) != settings || !there(beech, "data", "m", "a", "x") {
		t.Error("nothing may change")
	}
}

func TestRemoveSource(t *testing.T) {
	beech := testrepo.Isolate(t)
	install(t, testrepo.Example(t))
	// A package of another source needs one of this source.
	other := testrepo.Market("other")
	other["a/.claude-plugin/plugin.json"] = `{"name":"a","dependencies":["tools@garden"]}`
	install(t, testrepo.New(t, other))
	config := `{"version":1,"rules":[{"name":"r","global":true,"packages":["seeds@garden","a@other"]}],` +
		`"roles":{"limited":{"items":["tools@garden/skill/pruning"]}}}`
	testrepo.Write(t, beech, map[string]string{
		"config.json": config, "data/garden/tools/notes": strings.Repeat("x", 2048), "data/other/a/x": "1",
	})
	output := no(t, beech, "source", "remove", "garden")
	contains(t, output,
		"package tools@garden", "package seeds@garden", "2.0 KB", filepath.Join(beech, "data", "garden", "tools"),
		`the rule "r" names seeds@garden`, `the role "limited" names tools@garden/skill/pruning`,
		"a@other needs tools@garden")
	lacks(t, output, "names a@other")
	if !there(beech, "data", "garden") || !there(beech, "store", "garden") {
		t.Fatal("a no must keep the files")
	}

	yes(t, "source", "remove", "garden")
	if there(beech, "data", "garden") || there(beech, "store", "garden") {
		t.Error("the snapshots and the data must be gone")
	}
	if !there(beech, "data", "other", "a", "x") || testrepo.Read(t, filepath.Join(beech, "config.json")) != config {
		t.Error("the other source, the rules and the roles must stay")
	}
	sources, err := opened(t).Sources()
	if err != nil || len(sources) != 1 {
		t.Errorf("%v %v", sources, err)
	}
	if _, err := opened(t).Load("other"); err != nil {
		t.Error(err)
	}

	output = yes(t, "source", "add", testrepo.Example(t))
	contains(t, output, "Rules that already name a package of this marketplace", `the rule "r": seeds@garden`)
	lacks(t, output, `the role "limited"`, "a@other")
}

// A program of a package keeps its snapshot, also after the source is removed and added again.
func TestARunningProgramKeepsItsFiles(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	files := testrepo.Market("m")
	files["a/text"] = "old\n"
	repo := testrepo.New(t, files)
	install(t, repo)
	first := sourceOf(t, "m").Active
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"rules":[{"name":"r","global":true,"packages":["a@m"]}]}`})

	run := command(t, "run", "a", "--", "sh", "-c", `echo ready; read line; cat "$CLAUDE_PLUGIN_ROOT/text"`)
	run.Dir = testrepo.Dir(t)
	input, err := run.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := run.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}
	ended := false
	// The end of its input ends the program, also when the test fails.
	t.Cleanup(func() {
		if !ended {
			_ = input.Close()
			_ = run.Wait()
		}
	})
	output := bufio.NewReader(stdout)
	if line, err := output.ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatalf("%q %v", line, err)
	}

	testrepo.Write(t, repo, map[string]string{"a/text": "new\n"})
	testrepo.Commit(t, repo)
	yes(t, "source", "update", "m")
	yes(t, "source", "remove", "m")
	if !there(beech, "store", "m", first, "snapshot.json") {
		t.Fatal("the snapshot of the running program is gone")
	}
	yes(t, "source", "add", repo)
	if !there(beech, "store", "m", first, "snapshot.json") {
		t.Fatal("the snapshot of the running program is gone after the source was added again")
	}

	if _, err := io.WriteString(input, "go\n"); err != nil {
		t.Fatal(err)
	}
	text, err := io.ReadAll(output)
	if err != nil || string(text) != "old\n" {
		t.Errorf("the program must read its own files: %q %v", text, err)
	}
	ended = true
	if err := run.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := opened(t).Cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	if there(beech, "store", "m", first) {
		t.Error("the snapshot must go at the next cleanup")
	}
}

func TestRemovePackage(t *testing.T) {
	beech := testrepo.Isolate(t)
	install(t, testrepo.Example(t))
	testrepo.Write(t, beech, map[string]string{
		"data/garden/tools/x": "12345", "data/garden/seeds/x": "1",
		"config.json": `{"version":1,"rules":[` +
			`{"name":"beds","global":true,"packages":["seeds@garden"]},` +
			`{"name":"shed","directory":"/work","packages":["tools@garden"],"items":["tools@garden/skill/pruning"]},` +
			`{"name":"night","directory":"/night","off":["tools@garden/command/water","seeds@garden/command/harvest"]}],` +
			`"roles":{"limited":{"packages":["tools@garden","seeds@garden"],"items":["tools@garden/skill/compost"]}}}`,
	})
	refused := func(want string, args ...string) {
		t.Helper()
		before := testrepo.Read(t, filepath.Join(beech, "config.json"))
		output, err := inTerminal(t, "yes\n", args...)
		if err == nil || !strings.Contains(output, want) || strings.Contains(output, "Type yes") {
			t.Errorf("%v: %v: %s", args, err, output)
		}
		if testrepo.Read(t, filepath.Join(beech, "config.json")) != before || !there(beech, "data", "garden", "tools", "x") {
			t.Errorf("%v: nothing may change", args)
		}
	}
	needed := `the rule "beds" turns on seeds@garden, which needs it`
	refused(needed, "package", "remove", "tools@garden")
	refused("is not <package>@<marketplace>", "package", "remove", "tools")
	refused("is not <package>@<marketplace>", "package", "remove", "tools@garden/skill/pruning")
	refused("is written tools@garden", "package", "remove", "Tools@garden")
	refused("no package", "package", "remove", "weeds@garden")
	// An "off" of the package itself goes with the package, so it does not allow the removal.
	yes(t, "rule", "set", "stop", "--global", "--off", "tools@garden")
	refused(needed, "package", "remove", "tools@garden")

	yes(t, "rule", "set", "stop", "--global", "--off", "seeds@garden")
	output := no(t, beech, "package", "remove", "tools@garden")
	contains(t, output,
		`the rule "shed" loses tools@garden, tools@garden/skill/pruning`,
		`the rule "night" loses tools@garden/command/water`,
		`the role "limited" loses tools@garden, tools@garden/skill/compost`,
		"data folder "+filepath.Join(beech, "data", "garden", "tools")+", 5 bytes",
		"The package stays in the snapshot")
	lacks(t, output, "harvest", filepath.Join("data", "garden", "seeds"))
	if !there(beech, "data", "garden", "tools", "x") {
		t.Fatal("a no must keep the data")
	}
	yes(t, "package", "remove", "tools@garden")
	settings := testrepo.Read(t, filepath.Join(beech, "config.json"))
	lacks(t, settings, "tools@garden")
	contains(t, settings, `"seeds@garden"`, `"seeds@garden/command/harvest"`, `"beds"`, `"shed"`)
	if there(beech, "data", "garden", "tools") || !there(beech, "data", "garden", "seeds", "x") {
		t.Error("only the data of the removed package goes")
	}
	if _, err := opened(t).Load("garden"); err != nil {
		t.Error(err)
	}
	output = yes(t, "package", "remove", "tools@garden")
	contains(t, output, "there is nothing to remove")
}

func TestUpdateRecordsRuntimes(t *testing.T) {
	beech := testrepo.Isolate(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	install(t, repo)
	testrepo.Write(t, repo, map[string]string{"a/bin/tool": "#!/usr/bin/env node\n"})
	mode(t, filepath.Join(repo, "a/bin/tool"), 0o755)
	testrepo.Commit(t, repo)
	node := fake(t, runtimePath(t), "node", "echo v22.1.0")

	no(t, beech, "source", "update", "m")
	output := yes(t, "source", "update", "m")
	contains(t, output, "node: "+node+", version 22.1.0", "added: can run: program tool (bin/tool)")
	contains(t, testrepo.Read(t, filepath.Join(beech, "config.json")), node, "22.1.0")
}

// The change has succeeded when only the cleanup after it fails.
func TestAFailedCleanupIsAWarning(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions do not stop root")
	}
	beech := testrepo.Isolate(t)
	install(t, testrepo.New(t, testrepo.Market("m")))
	dir := filepath.Join(beech, "store", "m")
	mode(t, dir, 0o500)
	t.Cleanup(func() { mode(t, dir, 0o700) })
	output := yes(t, "source", "remove", "m")
	contains(t, output, "warning: the cleanup failed", "Removed the marketplace m.")
}

// The rules change first. When the data cannot be removed, the same command removes it later.
func TestRemovePackageCanRunAgain(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions do not stop root")
	}
	beech := testrepo.Isolate(t)
	install(t, testrepo.New(t, testrepo.Market("m")))
	testrepo.Write(t, beech, map[string]string{
		"config.json": `{"version":1,"rules":[{"name":"r","global":true,"packages":["a@m"]}]}`, "data/m/a/x": "x",
	})
	dir := filepath.Join(beech, "data", "m")
	mode(t, dir, 0o500)
	t.Cleanup(func() { mode(t, dir, 0o700) })
	output, err := inTerminal(t, "yes\n", "package", "remove", "a@m")
	if err == nil || !strings.Contains(output, "but the data is not removed") {
		t.Errorf("%v: %s", err, output)
	}
	lacks(t, testrepo.Read(t, filepath.Join(beech, "config.json")), "a@m")
	mode(t, dir, 0o700)
	yes(t, "package", "remove", "a@m")
	if there(beech, "data", "m", "a") {
		t.Error("the data must be gone")
	}
}
