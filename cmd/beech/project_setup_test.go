package main

import (
	"encoding/json/v2"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/projectlock"
	"github.com/valksor/beech/internal/testrepo"
)

func projectFixture(t *testing.T) (computer, string, string, string) {
	t.Helper()
	from := newComputer(t)
	repo, project := testrepo.New(t, testrepo.Market("garden")), testrepo.Dir(t)
	install(t, repo)
	yes(t, "rule", "set", "garden", "--dir", project, "--package", "a@garden", "--sandbox", "a@garden")
	notes := folder(t, filepath.Join(project, "notes"))
	yes(t, "grant", "set", "a@garden", "--read", notes)
	callProject(t, "lock", project)
	return from, repo, project, filepath.Join(project, "beech.lock.json")
}

func callProject(t *testing.T, action string, args ...string) string {
	t.Helper()
	output, problems, code := fromShell(t, "", append([]string{"project", action}, args...)...)
	if code != 0 {
		t.Fatalf("project %s exited %d\n%s\n%s", action, code, output, problems)
	}
	return output
}

func TestProjectFrozenCheckVerifiesInstalledContent(t *testing.T) {
	from, _, project, _ := projectFixture(t)
	before := outside(t, "", from.beech)
	contains(t, callProject(t, "check", project), "matches the frozen lock")
	if !maps.Equal(before, outside(t, "", from.beech)) {
		t.Fatal("frozen check changed the store")
	}
	home := opened(t)
	snapshot, err := home.Load("garden")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(snapshot.Dir, "cache", "garden", "a", snapshot.Revision("a")[:12], "skills", "s", "SKILL.md")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	refused := func(want string) {
		t.Helper()
		store := outside(t, "", from.beech)
		output, err := plain(t, "", "project", "check", project)
		if err == nil || !strings.Contains(output, want) {
			t.Fatalf("%v: %s", err, output)
		}
		if !maps.Equal(store, outside(t, "", from.beech)) {
			t.Fatal("failed frozen check wrote to the store")
		}
	}
	refused("failed installed snapshot verification")
	if err := os.WriteFile(file, data, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(file), 0o555); err != nil {
		t.Fatal(err)
	}
	header := filepath.Join(snapshot.Dir, "snapshot.json")
	if err := os.Chmod(header, 0o600); err != nil {
		t.Fatal(err)
	}
	var modified map[string]any
	if err := json.Unmarshal([]byte(testrepo.Read(t, header)), &modified); err != nil {
		t.Fatal(err)
	}
	modified["support"] = snapshot.Support + 1
	encoded, err := json.Marshal(modified)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(header, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	refused("failed installed snapshot verification")

	path := filepath.Join(from.beech, "state.json")
	var prior map[string]any
	if err := json.Unmarshal([]byte(testrepo.Read(t, path)), &prior); err != nil {
		t.Fatal(err)
	}
	delete(prior["marketplaces"].(map[string]any)["garden"].(map[string]any), "active_approval")
	encoded, err = json.Marshal(prior)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	refused("no separate approval record")
}

func TestProjectApplyRelocatesAndAsksTwice(t *testing.T) {
	_, repo, _, lock := projectFixture(t)
	target, project := newComputer(t), testrepo.Dir(t)
	moved := filepath.Join(target.home, "moved-source")
	testrepo.Git(t, target.home, "", "clone", "--quiet", repo, moved)
	moved, err := filepath.EvalSymlinks(moved)
	if err != nil {
		t.Fatal(err)
	}
	commit := testrepo.Git(t, moved, "", "rev-parse", "HEAD")
	testrepo.Write(t, moved, map[string]string{"after-lock.txt": "newer revision"})
	testrepo.Commit(t, moved)
	folder(t, filepath.Join(project, "notes"))
	args := []string{project, "--file", lock, "--map", "garden=" + moved}
	preview := callProject(t, "preview", append(args, "--json")...)
	contains(t, preview, "activate the locked revision", "a@garden", "git", moved)
	doctorAbsent(t, target.beech)
	apply := append([]string{"project", "apply"}, args...)
	if output, err := answering(t, []string{"no\n"}, apply...); err == nil || !strings.Contains(output, "not approved") {
		t.Fatalf("fetch refusal: %v, %s", err, output)
	}
	doctorAbsent(t, target.beech)
	if output, err := answering(t, []string{"yes\n", "no\n"}, apply...); err == nil || !strings.Contains(output, "not approved") {
		t.Fatalf("final refusal: %v, %s", err, output)
	}
	doctorAbsent(t, target.beech)
	if output, err := answering(t, []string{"yes\n", "yes\n"}, apply...); err != nil {
		t.Fatalf("apply: %v, %s", err, output)
	}
	callProject(t, "check", project, "--file", lock)
	snapshot, err := opened(t).Load("garden")
	if err != nil || snapshot.Commits[0].Commit != commit || snapshot.Source != moved {
		t.Fatalf("restored a different source: %v, %+v", err, snapshot)
	}
	settings, _, err := config.Read(target.beech)
	if err != nil || !slices.Equal(settings.Grants["a@garden"].Read, []string{filepath.Join(project, "notes")}) {
		t.Fatalf("grant did not relocate: %v, %+v", err, settings.Grants)
	}
}

func TestProjectPreviewRefusesSharedGrants(t *testing.T) {
	from, repo, project, lock := projectFixture(t)
	other := testrepo.Dir(t)
	yes(t, "rule", "set", "other", "--dir", other, "--package", "a@garden", "--sandbox", "*")
	data, err := os.ReadFile(lock)
	if err != nil {
		t.Fatal(err)
	}
	locked, err := projectlock.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	grant := locked.Grants["a@garden"]
	grant.Write = []string{"notes"}
	locked.Grants["a@garden"] = grant
	data, err = locked.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock, data, 0o600); err != nil {
		t.Fatal(err)
	}
	before := outside(t, "", from.beech)
	output := callProject(t, "preview", project, "--map", "garden="+repo)
	contains(t, output, "sandbox grant for a@garden", "outside this project")
	if output, err := plain(t, "", "project", "apply", project, "--map", "garden="+repo); err == nil ||
		!strings.Contains(output, "unresolved") && !strings.Contains(output, "preview conflicts") {
		t.Fatalf("shared grant was not refused: %v, %s", err, output)
	}
	if _, err := os.Stat(filepath.Join(from.beech, "config.json")); errors.Is(err, fs.ErrNotExist) ||
		!maps.Equal(before, outside(t, "", from.beech)) {
		t.Fatal("preview or refusal changed shared state")
	}
}

func TestProjectPreviewRefusesNestedLinkedWorktree(t *testing.T) {
	_, repo, project, _ := projectFixture(t)
	nested := folder(t, filepath.Join(project, "checkout"))
	testrepo.Git(t, nested, "", "init", "-q")
	testrepo.Git(t, nested, "", "commit", "-q", "--allow-empty", "-m", "initial")
	linked := filepath.Join(testrepo.Dir(t), "linked")
	testrepo.Git(t, nested, "", "worktree", "add", "--detach", linked)
	yes(t, "rule", "set", "garden", "--dir", project, "--package", "a@garden", "--sandbox", "*")
	contains(t, callProject(t, "preview", project, "--map", "garden="+repo),
		"a linked worktree can inherit changes")
	testrepo.Git(t, nested, "", "worktree", "remove", linked)
	lacks(t, callProject(t, "preview", project, "--map", "garden="+repo),
		"a linked worktree can inherit changes")
}

func TestProjectPreviewShowsAccessOutsideLockViews(t *testing.T) {
	_, repo, project, lock := projectFixture(t)
	nested := folder(t, filepath.Join(project, "nested"))
	yes(t, "rule", "set", "nested", "--dir", nested, "--off", "a@garden/skill/s")
	if output, err := answering(t, []string{"yes\n", "no\n"}, "role", "set", "observer", "--all"); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	data := []byte(testrepo.Read(t, lock))
	locked, err := projectlock.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	locked.Rules[0].Sandbox = nil
	for dir, views := range locked.Views {
		for role, view := range views {
			view.Confined = nil
			locked.Views[dir][role] = view
		}
	}
	encoded, err := locked.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	output := callProject(t, "preview", project, "--map", "garden="+repo)
	contains(t, output, "Directory nested  Role observer", "Enable a@garden/skill/s", "Remove confinement for a@garden")
	lacks(t, output, "activate the locked revision", "Review effective access after staging")
}

func TestProjectCaptureSharesHookNamesAcrossMatchers(t *testing.T) {
	testrepo.Isolate(t)
	files := testrepo.Market("garden")
	files["a/hooks/hooks.json"] = `{"hooks":{"PreToolUse":[
		{"matcher":"Bash","hooks":[{"type":"command","command":"sh \"${CLAUDE_PLUGIN_ROOT}/guard.sh\""}]},
		{"matcher":"Read","hooks":[{"type":"command","command":"sh \"${CLAUDE_PLUGIN_ROOT}/guard.sh\""}]}
	]}}`
	files["a/guard.sh"] = "#!/bin/sh\nexit 0\n"
	install(t, testrepo.New(t, files))
	project := testrepo.Dir(t)
	yes(t, "rule", "set", "garden", "--dir", project, "--package", "a@garden")
	callProject(t, "lock", project)
	lock := testrepo.Read(t, filepath.Join(project, "beech.lock.json"))
	if strings.Count(lock, `"a@garden/hook/PreToolUse:guard.sh"`) != 1 {
		t.Fatalf("lock did not capture the shared hook name: %s", lock)
	}
	contains(t, callProject(t, "check", project), "matches the frozen lock")
}

func TestProjectApplyRejectsConcurrentConfig(t *testing.T) {
	_, repo, _, lock := projectFixture(t)
	target, project := newComputer(t), testrepo.Dir(t)
	folder(t, filepath.Join(project, "notes"))
	wait := startTalk(t, "project", "apply", project, "--file", lock, "--map", "garden="+repo)
	if !wait.await("Type yes to fetch") {
		t.Fatal("missing fetch prompt")
	}
	wait.send("yes\n")
	if !wait.await("Type yes to approve the exact content") {
		t.Fatal("missing final prompt")
	}
	const changed = `{"version":1,"roles":{"new":{}}}`
	testrepo.Write(t, target.beech, map[string]string{"config.json": changed})
	wait.send("yes\n")
	output, err := wait.end()
	if err == nil || !strings.Contains(output, "changed") {
		t.Fatalf("concurrent change: %v, %s", err, output)
	}
	if data := testrepo.Read(t, filepath.Join(target.beech, "config.json")); data != changed {
		t.Fatal("project apply overwrote the concurrent config")
	}
	doctorAbsent(t, filepath.Join(target.beech, "state.json"))
}

func TestProjectPreviewFindsOutsideDependencyConsumer(t *testing.T) {
	from, repo, project, lock := projectFixture(t)
	outsideProject := testrepo.Dir(t)
	files := testrepo.Market("other")
	files["a/.claude-plugin/plugin.json"] = `{"name":"a","dependencies":["a@garden"]}`
	install(t, testrepo.New(t, files))
	yes(t, "rule", "set", "other", "--dir", outsideProject, "--package", "a@other")

	updateHome := newComputer(t)
	testrepo.Write(t, repo, map[string]string{"a/skills/s/SKILL.md": "# Updated skill\n"})
	testrepo.Commit(t, repo)
	install(t, repo)
	yes(t, "rule", "set", "garden", "--dir", project, "--package", "a@garden", "--sandbox", "a@garden")
	yes(t, "grant", "set", "a@garden", "--read", filepath.Join(project, "notes"))
	newLock := filepath.Join(updateHome.home, "new-lock.json")
	callProject(t, "lock", project, "--file", newLock)

	from.use(t)
	before := outside(t, "", from.beech)
	output := callProject(t, "preview", project, "--file", newLock, "--map", "garden="+repo)
	contains(t, output, "source garden also affects rules outside this project")
	if !maps.Equal(before, outside(t, "", from.beech)) {
		t.Fatal("preview changed the shared sources")
	}
	callProject(t, "check", project, "--file", lock)
}
