package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

// shortChecks lets the server check at once, and look again soon.
func shortChecks(t *testing.T) {
	t.Helper()
	delay, interval := checkDelay, checkInterval
	checkDelay, checkInterval = 0, 20*time.Millisecond
	// Registered before the server, so it runs after the server ended.
	t.Cleanup(func() { checkDelay, checkInterval = delay, interval })
}

// orchard installs a small marketplace with a rule for everything that it has.
func orchard(t *testing.T, items string) (beech, repo string, home store.Store) {
	t.Helper()
	beech = testrepo.Isolate(t)
	repo = testrepo.New(t, testrepo.Market("m"))
	install(t, repo)
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"rules":[{"name":"all","global":true,` +
		`"packages":["a@m"]` + items + `}]}`})
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	return beech, repo, home
}

func sourceM(t *testing.T, home store.Store) store.Source {
	t.Helper()
	found, err := home.Source("m")
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func followM(t *testing.T, home store.Store) {
	t.Helper()
	if err := home.SetFollow(context.Background(), "m", sourceM(t, home), true); err != nil {
		t.Fatal(err)
	}
}

func TestACheckAppliesWhileRunning(t *testing.T) {
	_, repo, home := orchard(t, `,"items":["a@m/skill/s"]`)
	shortWatch(t)
	shortChecks(t)
	send := serve(t, catalog.Caller{Dir: testrepo.Dir(t), Role: "default"})
	listen(t, send)
	if got := send.prompts(); !slices.Equal(got, []string{"a:s"}) {
		t.Fatalf("prompts: %v", got)
	}
	testrepo.Write(t, repo, map[string]string{
		"a/skills/s/SKILL.md": "---\ndescription: one\n---\nSecond.\n",
		"a/commands/more.md":  "More.\n",
	})
	testrepo.Commit(t, repo)
	// Only now, so that the server has started with the first commit.
	followM(t, home)
	send.await(toolsChanged, promptsChanged)
	if got := send.prompts(); !slices.Equal(got, []string{"a:more", "a:s"}) {
		t.Errorf("prompts: %v", got)
	}
	if got := send.load(map[string]any{"name": "a:s"}); !strings.Contains(got.text(), "Second.") {
		t.Errorf("load: %s", got.text())
	}

	// The next commit waits, because the rule names what it removes. The agent is not told.
	testrepo.Git(t, repo, "", "mv", "a/skills/s", "a/skills/other")
	testrepo.Commit(t, repo)
	active := sourceM(t, home).Active
	source := sourceM(t, home)
	source.LastCheck = time.Time{}
	writeSource(t, home, source)
	waitFor(t, "the commit that waits", func() bool { return sourceM(t, home).Waiting != nil })
	if got := send.tool("search", map[string]any{}).Result.StructuredContent; len(got.Problems) != 0 || got.Total != 2 {
		t.Errorf("search: %+v", got)
	}
	if got := send.load(map[string]any{"name": "a:s"}); got.Result.IsError || len(got.Result.Content) != 1 {
		t.Errorf("load: %s", got.text())
	}
	if got := sourceM(t, home).Active; got != active {
		t.Errorf("the commit was applied: %s", got)
	}
}

func writeSource(t *testing.T, home store.Store, source store.Source) {
	t.Helper()
	state := map[string]any{"version": 1, "marketplaces": map[string]store.Source{"m": source}}
	if err := store.WriteJSON(filepath.Join(home.Dir(), "state.json"), state); err != nil {
		t.Fatal(err)
	}
}

func TestAHangingCheckDelaysNothingAndEndsWithTheServer(t *testing.T) {
	_, _, home := orchard(t, "")
	followM(t, home)
	dir := t.TempDir()
	pids := filepath.Join(dir, "pid-ssh")
	ssh := filepath.Join(dir, "fakessh")
	body := fmt.Sprintf("#!/bin/sh\nsleep 30 &\necho \"$$ $!\" > '%s.new' && mv '%s.new' '%s'\nwait\n", pids, pids, pids)
	if err := os.WriteFile(ssh, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	testrepo.Write(t, os.Getenv("HOME"), map[string]string{".gitconfig": "[core]\n\tsshCommand = " + ssh + "\n"})
	source := sourceM(t, home)
	source.Address = "ssh://git@garden.invalid/repo"
	writeSource(t, home, source)
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	shortChecks(t)
	c := connect(t, catalog.Caller{Dir: testrepo.Dir(t), Role: "default"})
	// What is left of the program ends with the test, also when it fails.
	t.Cleanup(func() {
		if testrepo.Read(t, pids) != "" {
			for _, pid := range pidsIn(t, pids) {
				_ = syscall.Kill(pid, syscall.SIGKILL) // reason: it has mostly ended
			}
		}
	})
	waitFor(t, "the check", func() bool { return testrepo.Read(t, pids) != "" })
	running := pidsIn(t, pids)

	answered, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := c.session.ListTools(answered, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"search", "load"} {
		got, err := c.session.CallTool(answered, &mcp.CallToolParams{Name: name, Arguments: map[string]any{"name": "a:s"}})
		if err != nil || (name == "load" && got.IsError) {
			t.Fatalf("%s: %v %+v", name, err, got)
		}
	}
	if !alive(running[0]) {
		t.Fatal("the check ended before the server")
	}
	fetches := filepath.Join(home.Dir(), "fetch")
	if used, err := os.ReadDir(fetches); err != nil || len(used) != 1 {
		t.Errorf("the check is not in the home folder: %v %v", used, err)
	}

	if err := c.input.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-c.done:
	case <-answered.Done():
		t.Fatal(errors.New("the server does not end"))
	}
	gone(t, running)
	for _, dir := range []string{temp, fetches} {
		if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
			t.Errorf("temporary folders: %v %v", left, err)
		}
	}
	if got := sourceM(t, home); got.LastError != "" {
		t.Errorf("the end of the server is no failure: %+v", got)
	}
}

func TestAServerWithBrokenFilesAndAFollowedSource(t *testing.T) {
	beech, repo, home := orchard(t, "")
	followM(t, home)
	testrepo.Write(t, repo, map[string]string{"a/skills/s/SKILL.md": "Second.\n"})
	testrepo.Commit(t, repo)
	active := sourceM(t, home).Active
	testrepo.Write(t, beech, map[string]string{"config.json": "{"})
	shortChecks(t)
	send := serve(t, catalog.Caller{Dir: testrepo.Dir(t), Role: "default"})
	waitFor(t, "the commit that waits", func() bool { return sourceM(t, home).Waiting != nil })
	if got := send.tool("search", map[string]any{}).Result.StructuredContent; len(got.Problems) == 0 {
		t.Errorf("search: %+v", got)
	}
	if got := sourceM(t, home).Active; got != active {
		t.Errorf("applied: %s", got)
	}
	testrepo.Write(t, beech, map[string]string{"state.json": "{"})
	if got := send.tool("search", map[string]any{}).Result.StructuredContent; len(got.Problems) == 0 {
		t.Errorf("search: %+v", got)
	}
	if got := testrepo.Read(t, filepath.Join(beech, "state.json")); got != "{" {
		t.Errorf("state.json: %s", got)
	}
}
