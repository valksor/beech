package follow

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

var bg = context.Background()

func opened(t *testing.T) store.Store {
	t.Helper()
	home, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	return home
}

func sourceOf(t *testing.T, home store.Store) store.Source {
	t.Helper()
	found, err := home.Source("garden")
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// setSource changes the source as state.json holds it, to set what only time or an address would.
func setSource(t *testing.T, home store.Store, edit func(*store.Source)) {
	t.Helper()
	source := sourceOf(t, home)
	edit(&source)
	state := map[string]any{"version": 1, "marketplaces": map[string]store.Source{"garden": source}}
	if err := store.WriteJSON(filepath.Join(home.Dir(), "state.json"), state); err != nil {
		t.Fatal(err)
	}
}

func makeDue(t *testing.T, home store.Store) {
	t.Helper()
	setSource(t, home, func(s *store.Source) { s.LastCheck = s.LastCheck.Add(-time.Hour) })
}

// followed adds the small marketplace "garden" from a repository and follows it.
func followed(t *testing.T) (beech, repo string, home store.Store) {
	t.Helper()
	beech = testrepo.Isolate(t)
	repo = testrepo.New(t, testrepo.Market("garden"))
	home = opened(t)
	candidate, err := home.Prepare(bg, repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(home.Activate(bg, candidate), candidate.Close()); err != nil {
		t.Fatal(err)
	}
	if err := home.SetFollow(bg, "garden", sourceOf(t, home), true); err != nil {
		t.Fatal(err)
	}
	return beech, repo, home
}

func commit(t *testing.T, repo string, changes files) {
	t.Helper()
	testrepo.Write(t, repo, changes)
	testrepo.Commit(t, repo)
}

func head(t *testing.T, repo string) string { return testrepo.Git(t, repo, "", "rev-parse", "HEAD") }

func check(t *testing.T, home store.Store) {
	t.Helper()
	if err := Check(bg, home, ""); err != nil {
		t.Fatal(err)
	}
}

// script writes a program that a test plants.
func script(t *testing.T, file, body string) string {
	t.Helper()
	if err := os.WriteFile(file, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return file
}

// counted makes Git at the source of a local repository write one line for each fetch that it serves.
func counted(t *testing.T) func() int {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "fetches")
	hook := script(t, filepath.Join(dir, "hook"), "echo x >> '"+log+"'\nexec \"$@\"\n")
	testrepo.Write(t, os.Getenv("HOME"), files{".gitconfig": "[uploadpack]\n\tpackObjectsHook = " + hook + "\n"})
	return func() int { return strings.Count(testrepo.Read(t, log), "x") }
}

const skill = "a/skills/s/SKILL.md"

func TestCheckApplies(t *testing.T) {
	beech, repo, home := followed(t)
	first := sourceOf(t, home)
	fetches := counted(t)
	commit(t, repo, files{skill: "---\ndescription: one\n---\nSecond.\n"})
	check(t, home)
	got := sourceOf(t, home)
	if got.Active == first.Active || got.Previous != first.Active || !got.Follow || got.LastCheck.IsZero() {
		t.Errorf("%+v", got)
	}
	if last := got.Applied[len(got.Applied)-1]; last.Kind != "follow" || last.Commit != head(t, repo) {
		t.Errorf("applied: %+v", got.Applied)
	}
	if text := testrepo.Read(t, filepath.Join(beech, "store", "garden", got.Active, "marketplaces", "garden", skill)); !strings.Contains(text, "Second.") {
		t.Errorf("text: %s", text)
	}

	// Not due again, so nothing is fetched and nothing is written.
	before := testrepo.Read(t, filepath.Join(beech, "state.json"))
	check(t, home)
	if fetches() != 1 || testrepo.Read(t, filepath.Join(beech, "state.json")) != before {
		t.Errorf("%d fetches", fetches())
	}
}

func TestCheckWaits(t *testing.T) {
	beech, repo, home := followed(t)
	first := sourceOf(t, home)
	testrepo.Write(t, beech, files{"config.json": `{"version":1,"rules":[{"name":"beds","global":true,` +
		`"items":["a@garden/skill/s"]}]}`})
	waits := func(wants ...string) {
		t.Helper()
		makeDue(t, home)
		check(t, home)
		got := sourceOf(t, home)
		if got.Active != first.Active || got.Waiting == nil || got.Waiting.Commit != head(t, repo) || got.LastError != "" {
			t.Fatalf("%+v %+v", got, got.Waiting)
		}
		for _, want := range wants {
			if !strings.Contains(strings.Join(got.Waiting.Reasons, "\n"), want) {
				t.Errorf("no %q in %q", want, got.Waiting.Reasons)
			}
		}
	}
	testrepo.Git(t, repo, "", "mv", "a/skills/s", "a/skills/other")
	testrepo.Commit(t, repo)
	waits(`the rule "beds" names a@garden/skill/s`)

	// Another name is a reason of a check, and not a failure of it.
	commit(t, repo, files{marketplaceFile: testrepo.Market("orchard")[marketplaceFile]})
	waits(`named "orchard" now`, `the rule "beds"`)

	// A broken configuration: the last valid copy does not count here.
	commit(t, repo, testrepo.Market("garden"))
	testrepo.Write(t, beech, files{"config.json": "{"})
	waits("config.json cannot be read")

	// A later commit without a reason, compared with the active snapshot, is applied.
	testrepo.Write(t, beech, files{"config.json": `{"version":1}`})
	makeDue(t, home)
	check(t, home)
	if got := sourceOf(t, home); got.Active == first.Active || got.Waiting != nil {
		t.Errorf("%+v %+v", got, got.Waiting)
	}
}

func TestCheckRecordsAFailure(t *testing.T) {
	_, repo, home := followed(t)
	first := sourceOf(t, home)
	away := repo + "-away"
	if err := os.Rename(repo, away); err != nil {
		t.Fatal(err)
	}
	check(t, home)
	got := sourceOf(t, home)
	if got.Active != first.Active || got.LastError == "" || got.LastCheck.IsZero() {
		t.Fatalf("%+v", got)
	}
	if err := os.Rename(away, repo); err != nil {
		t.Fatal(err)
	}
	// Not before one hour.
	check(t, home)
	if again := sourceOf(t, home); again.LastError != got.LastError || !again.LastCheck.Equal(got.LastCheck) {
		t.Errorf("%+v", again)
	}
	makeDue(t, home)
	check(t, home)
	if good := sourceOf(t, home); good.LastError != "" || good.Active != first.Active {
		t.Errorf("%+v", good)
	}
}

func TestOnlyFollowedSourcesAreFetched(t *testing.T) {
	_, repo, home := followed(t)
	fetches := counted(t)
	commit(t, repo, files{skill: "Second.\n"})
	for _, edit := range []func(*store.Source){
		func(s *store.Source) { s.Follow = false },
		func(s *store.Source) { s.Follow, s.Paused = true, true },
	} {
		setSource(t, home, edit)
		check(t, home)
		if fetches() != 0 {
			t.Fatalf("%d fetches", fetches())
		}
	}
	setSource(t, home, func(s *store.Source) { s.Paused = false })
	check(t, home)
	if fetches() != 1 {
		t.Errorf("%d fetches", fetches())
	}
}

func TestChecksAtTheSameTimeFetchOnce(t *testing.T) {
	_, repo, home := followed(t)
	fetches := counted(t)
	commit(t, repo, files{skill: "Second.\n"})
	var both sync.WaitGroup
	for range 2 {
		both.Go(func() {
			if err := Check(bg, home, ""); err != nil {
				t.Error(err)
			}
		})
	}
	both.Wait()
	if fetches() != 1 {
		t.Errorf("%d fetches", fetches())
	}
}

func TestAPersonWinsOverACheck(t *testing.T) {
	_, repo, home := followed(t)
	first := sourceOf(t, home)
	commit(t, repo, files{skill: "Second.\n"})
	name, claimed, err := home.ClaimCheck(bg)
	if err != nil || name != "garden" {
		t.Fatal(name, err)
	}
	if err := home.SetFollow(bg, name, sourceOf(t, home), false); err != nil {
		t.Fatal(err)
	}
	// Once with a new commit, and once with a failure of the fetch.
	if err := checkSource(bg, home, "", name, claimed); err != nil {
		t.Fatal(err)
	}
	claimed.Address = repo + "-away"
	if err := checkSource(bg, home, "", name, claimed); err != nil {
		t.Fatal(err)
	}
	if got := sourceOf(t, home); got.Active != first.Active || got.LastError != "" || got.Waiting != nil {
		t.Errorf("%+v", got)
	}
}

func TestBrokenState(t *testing.T) {
	beech, repo, home := followed(t)
	commit(t, repo, files{skill: "Second.\n"})
	testrepo.Write(t, beech, files{"state.json": "{"})
	if err := Check(bg, home, ""); err == nil {
		t.Error("a broken state.json must be an error")
	}
	if got := testrepo.Read(t, filepath.Join(beech, "state.json")); got != "{" {
		t.Errorf("state.json changed: %s", got)
	}
}

// asked are planted programs that a question of Git or SSH would start.
type asked struct{ askpass, ssh, helper, askLog, sshLog, helperLog string }

func planted(t *testing.T) asked {
	t.Helper()
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	result := asked{askLog: at("asked"), sshLog: at("ssh.log"), helperLog: at("helper.log")}
	result.askpass = script(t, at("askpass"), "echo \"$@\" >> '"+result.askLog+"'\necho secret\n")
	result.ssh = script(t, at("fakessh"), "echo \"args: $* require: $SSH_ASKPASS_REQUIRE askpass: $SSH_ASKPASS\" >> '"+
		result.sshLog+"'\nexit 255\n")
	result.helper = script(t, at("helper"), "echo \"$1 $GCM_INTERACTIVE $(git config --get credential.interactive)\" >> '"+
		result.helperLog+"'\n")
	t.Setenv("SSH_ASKPASS", result.askpass)
	t.Setenv("GIT_ASKPASS", result.askpass)
	return result
}

// A source that needs a password, a passphrase or a host key must not start a question.
func TestCheckNeverAsks(t *testing.T) {
	_, _, home := followed(t)
	traps := planted(t)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="`+base64.StdEncoding.EncodeToString([]byte("garden"))+`"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	for _, name := range []string{"http_proxy", "https_proxy", "HTTP_PROXY", "HTTPS_PROXY", "all_proxy", "ALL_PROXY"} {
		t.Setenv(name, "")
	}
	// The empty helper removes the ones of the system.
	testrepo.Write(t, os.Getenv("HOME"), files{".gitconfig": "[core]\n\taskPass = " + traps.askpass +
		"\n\tsshCommand = " + traps.ssh + "\n[http]\n\tsslVerify = false\n[credential]\n\thelper =\n\thelper = " +
		traps.helper + "\n"})

	for _, address := range []string{"ssh://git@garden.invalid/repo", server.URL + "/repo.git"} {
		setSource(t, home, func(s *store.Source) { s.Address, s.LastCheck = address, time.Time{} })
		check(t, home)
		if got := sourceOf(t, home); got.LastError == "" {
			t.Errorf("%s: %+v", address, got)
		}
	}
	if got := testrepo.Read(t, traps.askLog); got != "" {
		t.Errorf("a question was asked: %s", got)
	}
	ssh := testrepo.Read(t, traps.sshLog)
	if !strings.Contains(ssh, "BatchMode=yes") || !strings.Contains(ssh, "require: never askpass: \n") {
		t.Errorf("ssh: %q", ssh)
	}
	if got := testrepo.Read(t, traps.helperLog); !strings.Contains(got, "get never false\n") {
		t.Errorf("helper: %q", got)
	}

	// The traps work: a fetch that a person watches uses them.
	for _, address := range []string{"ssh://git@garden.invalid/repo", server.URL + "/repo.git"} {
		seen := sourceOf(t, home)
		seen.Address = address
		if _, err := home.PrepareCheck(bg, "garden", seen); err == nil {
			t.Fatal("the fetch must fail")
		}
	}
	if testrepo.Read(t, traps.askLog) == "" {
		t.Error("the askpass program never runs, so the test proves nothing")
	}
	if all := testrepo.Read(t, traps.sshLog); strings.Count(all, "BatchMode") >= strings.Count(all, "args:") {
		t.Errorf("ssh of a person: %q", all)
	}
}

// Only a folder that a sandboxed agent cannot write gives Git to a check.
func TestCheckLooksForGitOutsideTheTemporaryFolders(t *testing.T) {
	_, repo, home := followed(t)
	commit(t, repo, files{skill: "Second.\n"})
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir) // with GOTMPDIR, the folder of a test is not in the temporary folder
	log := filepath.Join(dir, "ran")
	script(t, filepath.Join(dir, "git"), "echo x >> '"+log+"'\nexit 1\n")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	first := sourceOf(t, home)
	check(t, home)
	if got := sourceOf(t, home); got.Active == first.Active || testrepo.Read(t, log) != "" {
		t.Errorf("%+v %q", got, testrepo.Read(t, log))
	}
	if _, err := home.PrepareCheck(bg, "garden", first); err == nil || testrepo.Read(t, log) == "" {
		t.Errorf("the planted program never runs, so the test proves nothing: %v", err)
	}
}

// A source that hangs ends at the limit, with all that Git started.
func TestCheckLimit(t *testing.T) {
	_, _, home := followed(t)
	dir := t.TempDir()
	pids := filepath.Join(dir, "pids")
	ssh := script(t, filepath.Join(dir, "fakessh"), "sleep 30 &\necho \"$$ $!\" >> '"+pids+"'\nwait\n")
	testrepo.Write(t, os.Getenv("HOME"), files{".gitconfig": "[core]\n\tsshCommand = " + ssh + "\n"})
	setSource(t, home, func(s *store.Source) { s.Address = "ssh://git@garden.invalid/repo" })
	t.Cleanup(func() { limit = 5 * time.Minute })
	limit = time.Second
	check(t, home)
	if got := sourceOf(t, home); got.LastError == "" {
		t.Errorf("%+v", got)
	}
	gone(t, testrepo.Read(t, pids))
	if left, err := os.ReadDir(filepath.Join(home.Dir(), "fetch")); err != nil || len(left) != 0 {
		t.Errorf("temporary folders: %v %v", left, err)
	}
}

// gone fails when a process of the list still runs, and ends it.
func gone(t *testing.T, list string) {
	t.Helper()
	if list == "" {
		t.Fatal("no process started")
	}
	for _, field := range strings.Fields(list) {
		pid, err := strconv.Atoi(field)
		if err != nil {
			t.Fatal(err)
		}
		// A killed child of a killed shell stays for a moment until the system collects it.
		for deadline := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Errorf("the process %d still runs", pid)
				_ = syscall.Kill(pid, syscall.SIGKILL) // reason: the test has failed already
				break
			}
		}
	}
}
