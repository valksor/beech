package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/valksor/beech/internal/testrepo"
)

const (
	keeper  = "Fern <fern@example.invalid>"
	guest   = "Moss <12+moss-grower@users.noreply.github.com>"
	intro   = "# Changelog\n\nEach release.\n"
	pansies = folder + "2026-01-02-pansies.md"
)

func entryOf(kind, text string) string { return "---\ntype: " + kind + "\n---\n\n" + text + "\n" }

// commit writes the files, commits them for the author, and returns the commit.
func commit(t *testing.T, repo, author string, files map[string]string) string {
	t.Helper()
	testrepo.Write(t, repo, files)
	testrepo.Git(t, repo, "", "add", "--all")
	testrepo.Git(t, repo, "", "commit", "--quiet", "--allow-empty", "--author", author, "--message", "change")
	return testrepo.Git(t, repo, "", "rev-parse", "HEAD")
}

// garden is a repository with one commit and no entry.
func garden(t *testing.T) (repo, first string) {
	t.Helper()
	testrepo.Isolate(t)
	repo = t.TempDir()
	testrepo.Git(t, repo, "", "init", "--quiet")
	return repo, commit(t, repo, keeper, map[string]string{file: intro, "garden.txt": "soil"})
}

// next runs a release and returns its files.
func next(t *testing.T, repo, message string) (version, changelog, notes string) {
	t.Helper()
	target := t.TempDir()
	if err := release(repo, target, message, time.Date(2026, 1, 9, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	read := func(name string) string { return testrepo.Read(t, filepath.Join(target, name)) }
	return read("version"), read(file), read("notes.md")
}

// fails expects an error with the text.
func fails(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("got %v, want an error with %q", err, want)
	}
}

func TestText(t *testing.T) {
	good := entryOf("feature", "Pansies bloom at 5-10 degrees.\n\nThe key: water them (often).")
	if found := checkText(pansies, good); found != nil {
		t.Error(found)
	}
	for name, text := range map[string]string{
		folder + "pansies.md":                 good,
		folder + "2026-01-02-Pansies.md":      good,
		folder + "beds/2026-01-02-pansies.md": good,
		pansies:                               entryOf("news", "Pansies bloom."),
		folder + "2026-01-02-a.md":            "Pansies bloom.\n",
		folder + "2026-01-02-b.md":            entryOf("fix", "Pansies bloom.") + "\n",
	} {
		if found := checkText(name, text); len(found) != 1 {
			t.Errorf("%s: %q", name, found)
		}
	}
	// The parts are apart, so that a search for secrets does not find this file.
	for text, kind := range map[string]string{
		"Thanks to @moss.":                                    "a mention",
		"Repairs #12.":                                        "a mention",
		"Repairs GH-12.":                                      "a mention",
		"See [the bed](bed.md).":                              "a mention",
		"See https" + "://example.invalid now.":               "a mention",
		"See www.example.invalid now.":                        "a mention",
		"A <b>big</b> bed.":                                   "a mention",
		"It is gh" + "p_" + strings.Repeat("a", 24) + " now.": "a token or key",
		strings.Repeat("a", 20) + "." + strings.Repeat("b", 20) + "." + strings.Repeat("c", 20): "a web token",
		"-----BEGIN " + "PRIVATE KEY-----":       "a private key",
		"moss:" + "stone@example.invalid":        "a password",
		"GARDEN_" + "TOKEN=" + "abcdefabcdef":    "a value of a secret",
		"Good.\r\r[bed]: //example.invalid":      "a mention",
		"Moss \u202e turns.":                     "a mention",
		"Thanks to &commat;moss and &#x40;fern.": "a mention",
		"It is in /home" + "/moss/garden.":       "a home folder",
	} {
		found := checkText(pansies, entryOf("fix", text))
		if len(found) != 1 || !strings.Contains(found[0], ":5: "+kind) {
			t.Errorf("%q: %q", text, found)
		}
		if !strings.HasPrefix(kind, "a mention") && strings.Contains(strings.Join(found, ""), text) {
			t.Errorf("the message repeats a secret")
		}
	}
	// Each paragraph is good, but the release writes them as one line.
	found := checkText(pansies, entryOf("fix", "The page shows the name of each token:\n\nauthentication-server is one."))
	if len(found) != 1 || !strings.Contains(found[0], "a value of a secret, when its paragraphs are one line") {
		t.Errorf("paragraphs: %q", found)
	}
}

func TestThanks(t *testing.T) {
	for _, test := range []struct{ name, email, want string }{
		{"Moss", "12+moss-grower@users.noreply.github.com", "[@moss-grower](https://github.com/moss-grower)"},
		{"Moss O'Fern", "moss@example.invalid", "Moss O'Fern"},
		{"[bed](https://example.invalid)", "moss@example.invalid", ""},
		{"@everybody", "moss@example.invalid", ""},
		{"<b>", "moss@example.invalid", ""},
		{"www.example.invalid", "moss@example.invalid", ""},
		{"Moss", "-moss@users.noreply.github.com", "Moss"},
	} {
		if got := thanksTo(test.name, test.email); got != test.want {
			t.Errorf("%s <%s>: %q", test.name, test.email, got)
		}
	}
	commit := strings.Repeat("ab", 20)
	for _, line := range []string{prefix(commit, ""), prefix(commit, "Moss O'Fern"), prefix(commit, linked("moss-grower"))} {
		if found := checkText(file, line+"Pansies bloom.\n"); found != nil {
			t.Error(found)
		}
		for _, changed := range []string{
			line + "See [the bed](bed.md).",
			strings.Replace(line, "valksor/beech", "example/beech", 1) + "Pansies bloom.",
			strings.Replace(line, "`aba", "`bab", 1) + "Pansies bloom.",
			strings.Replace(line, " - ", " Thanks [@moss](https://github.com/fern)! - ", 1) + "Pansies bloom.",
		} {
			if checkText(file, changed) == nil {
				t.Errorf("accepted %q", changed)
			}
		}
	}
}

func TestVersion(t *testing.T) {
	from := version{1, 2, 3}
	for message, want := range map[string]string{
		"Plant pansies":                     "1.2.4",
		"":                                  "1.2.4",
		"[minor] Plant pansies":             "1.3.0",
		"Plant pansies [major]\n\n[minor]":  "2.0.0",
		"Plant pansies\n\n[major], [minor]": "1.2.4",
	} {
		if got := from.next(message).String(); got != want {
			t.Errorf("%q: %s, want %s", message, got, want)
		}
	}
}

func TestCheck(t *testing.T) {
	repo, first := garden(t)
	fails(t, check(repo, first), "no entry in the commits")
	planted := commit(t, repo, keeper, map[string]string{pansies: entryOf("feature", "Pansies bloom.")})
	if err := check(repo, first); err != nil {
		t.Error(err)
	}
	for _, since := range []string{"", "0000000000000000000000000000000000000000", "--all"} {
		fails(t, check(repo, since), "is no commit here")
	}
	testrepo.Git(t, repo, "", "checkout", "--quiet", "--orphan", "other")
	other := commit(t, repo, keeper, nil)
	testrepo.Git(t, repo, "", "checkout", "--quiet", planted)
	fails(t, check(repo, other), "is not before HEAD")

	testrepo.Git(t, repo, "", "tag", "v0.1.0")
	bot := commit(t, repo, dependabot, map[string]string{"garden.txt": "new soil"})
	if err := check(repo, planted); err != nil {
		t.Errorf("an update of a dependency: %v", err)
	}
	repair := commit(t, repo, keeper, map[string]string{pansies: entryOf("fix", "Pansies bloom."), folder + "README.md": "x"})
	if err := check(repo, bot); err != nil {
		t.Errorf("a repair of the changelog: %v", err)
	}
	pretender := commit(t, repo, "dependabot[bot] <moss@example.invalid>", map[string]string{"garden.txt": "clay"})
	fails(t, check(repo, repair), "no entry in the commits")
	// The change is pushed already, and its own check failed.
	commit(t, repo, dependabot, map[string]string{"garden.txt": "sand"})
	fails(t, check(repo, pretender), `no entry in the commits of "git log v0.1.0..HEAD"`)

	// Without a commit, it compares with the branch on the server.
	testrepo.Git(t, repo, "", "update-ref", "refs/remotes/origin/master", planted)
	fails(t, check(repo, "origin/master"), `no entry in the commits of "git log `+planted+`..HEAD"`)

	commit(t, repo, keeper, map[string]string{folder + "tulips.md": "Tulips"})
	fails(t, check(repo, pretender), "tulips.md: the name must be")
}

func TestReleases(t *testing.T) {
	repo, _ := garden(t)
	_, _, notes := next(t, repo, "")
	if !strings.Contains(notes, noEntries) {
		t.Errorf("without an entry: %s", notes)
	}
	pansy := commit(t, repo, guest, map[string]string{pansies: entryOf("feature", "Pansies\n\nbloom.")})
	rose := commit(t, repo, keeper, map[string]string{folder + "2026-01-01-roses.md": entryOf("security", "Roses have thorns.")})

	version, changelog, notes := next(t, repo, "[minor] Plant")
	first := "## 0.1.0 - 2026-01-09\n\n### Security\n\n" + prefix(rose, "") + "Roses have thorns.\n\n" +
		"### Features\n\n" + prefix(pansy, linked("moss-grower")) + "Pansies bloom.\n"
	if want := intro + "\n" + first; version != "0.1.0\n" || changelog != want {
		t.Errorf("version %s, changelog:\n%s\nwant:\n%s", version, changelog, want)
	}
	if !strings.HasPrefix(notes, "## Changelog\n\n### Security\n") || !strings.Contains(notes, "Built from commit "+rose+".") {
		t.Errorf("notes:\n%s", notes)
	}

	// The commit of the release passes the check, also before its tag exists.
	written := commit(t, repo, keeper, map[string]string{file: changelog})
	if err := check(repo, rose); err != nil {
		t.Error(err)
	}
	if version, _, _ := next(t, repo, "[minor] Again"); version != "0.2.0\n" {
		t.Errorf("after a stopped release: %s", version)
	}

	testrepo.Git(t, repo, "", "tag", "v0.1.0")
	tulip := commit(t, repo, keeper, map[string]string{folder + "2026-01-03-tulips.md": entryOf("fix", "Tulips stand.")})
	if err := check(repo, written); err != nil {
		t.Error(err)
	}
	version, changelog, notes = next(t, repo, "Plant")
	second := "### Fixes\n\n" + prefix(tulip, "") + "Tulips stand.\n"
	if want := intro + "\n## 0.1.1 - 2026-01-09\n\n" + second + "\n" + first; version != "0.1.1\n" || changelog != want {
		t.Errorf("version %s, changelog:\n%s\nwant:\n%s", version, changelog, want)
	}
	if !strings.HasPrefix(notes, "## Changelog\n\n"+second+"\n## Install\n") {
		t.Errorf("notes:\n%s", notes)
	}

	refused := func(text, want string) {
		t.Helper()
		testrepo.Write(t, repo, map[string]string{file: text})
		fails(t, release(repo, t.TempDir(), "", time.Now()), want)
	}
	refused(intro, "0.1.0 is released")
	refused(intro+"\n## 0.0.9 - 2026-01-09\n", "0.1.0 is released")
	refused(intro+"\n## Next\n", "a heading that is no release")
	refused(intro+"\n## 0.1.0 - 2026-01-09\n\n## 0.1.0 - 2026-01-08\n", "0.1.0 below 0.1.0")
	refused("", "does not start with its title")
	refused(strings.TrimSuffix(intro, "\n"), "its last line is not complete")
	testrepo.Git(t, repo, "", "checkout", "--quiet", file)

	shallow := filepath.Join(t.TempDir(), "shallow")
	testrepo.Git(t, repo, "", "clone", "--quiet", "--depth", "1", "file://"+repo, shallow)
	fails(t, release(shallow, t.TempDir(), "", time.Now()), "only a part of the history")
	fails(t, check(shallow, "HEAD"), "only a part of the history")
}

// A branch brings an entry that is released already, and one that is new.
func TestReleasedEntryAgain(t *testing.T) {
	repo, _ := garden(t)
	run := func(args ...string) string { return testrepo.Git(t, repo, "", args...) }
	main := run("branch", "--show-current")
	run("checkout", "--quiet", "-b", "bed")
	pansy := commit(t, repo, keeper, map[string]string{pansies: entryOf("feature", "Pansies bloom."), "bed.txt": "a"})
	rose := commit(t, repo, keeper, map[string]string{folder + "2026-01-01-roses.md": entryOf("feature", "Roses bloom.")})
	run("checkout", "--quiet", main)
	run("cherry-pick", pansy)
	version, changelog, _ := next(t, repo, "")
	commit(t, repo, keeper, map[string]string{file: changelog})
	run("tag", "v"+strings.TrimSpace(version))
	tagged := run("rev-parse", "HEAD")
	run("merge", "--quiet", "--no-edit", "bed")

	if err := check(repo, tagged); err != nil {
		t.Error(err)
	}
	_, _, notes := next(t, repo, "")
	if want := "### Features\n\n" + prefix(rose, "") + "Roses bloom.\n\n"; !strings.Contains(notes, want) || strings.Contains(notes, "Pansies") {
		t.Errorf("notes:\n%s", notes)
	}

	// The entry goes away and comes back.
	run("tag", "v0.0.2")
	run("revert", "--no-edit", pansy)
	run("revert", "--no-edit", "HEAD")
	fails(t, check(repo, "v0.0.2"), "no entry in the commits")

	// Only the merge itself adds the entry.
	run("checkout", "--quiet", "-b", "path", "HEAD~1")
	commit(t, repo, keeper, map[string]string{"path.txt": "gravel"})
	run("checkout", "--quiet", main)
	run("merge", "--quiet", "--no-commit", "--no-ff", "path")
	commit(t, repo, keeper, map[string]string{folder + "2026-01-04-path.md": entryOf("feature", "A path.")})
	fails(t, check(repo, "v0.0.2"), "is in no commit of its own")
}

func TestCommand(t *testing.T) {
	t.Setenv("COMMIT_MESSAGE", "")
	if err := os.Unsetenv("COMMIT_MESSAGE"); err != nil {
		t.Fatal(err)
	}
	fails(t, run([]string{"release", t.TempDir()}), "COMMIT_MESSAGE is not set")
	for _, args := range [][]string{nil, {"release"}, {"check", "a", "b"}, {"other"}} {
		fails(t, run(args), "usage")
	}
}
