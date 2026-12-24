package store

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/testrepo"
)

func skills(snapshot Snapshot) (names []string) {
	for _, item := range snapshot.Marketplace.Packages[0].Items {
		names = append(names, item.Name)
	}
	return names
}

func addNamed(t *testing.T, home Store, repo, name string) Snapshot {
	t.Helper()
	found, err := home.PrepareNamed(bg, repo, "", nil, func(string) (string, error) { return name, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := found.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := home.Activate(bg, found); err != nil {
		t.Fatal(err)
	}
	return found.Snapshot
}

func TestProposedName(t *testing.T) {
	for address, want := range map[string]string{
		"https://garden.invalid/a/Beds.git": "Beds", "git@garden.invalid:beds.git": "beds",
		"ssh://git@garden.invalid/x/beds/": "beds", "/tmp/my beds": "my-beds", "https://garden.invalid/..": "skills",
		"/": "skills",
	} {
		if got := proposedName(address); got != want {
			t.Errorf("%q: %q, want %q", address, got, want)
		}
	}
}

func TestLooseSource(t *testing.T) {
	testrepo.Isolate(t)
	repo := testrepo.New(t, map[string]string{"skills/water/SKILL.md": bed("water")})
	home := open(t)
	if _, err := home.Prepare(bg, repo, ""); err == nil || !strings.Contains(err.Error(), "--name") {
		t.Errorf("%v", err)
	}
	var proposal string
	found, err := home.PrepareNamed(bg, repo, "", nil, func(given string) (string, error) {
		proposal = given
		return "garden", nil
	})
	if err != nil || proposal != filepath.Base(repo) || found.Snapshot.Marketplace.Name != "garden" {
		t.Fatalf("%q %v", proposal, err)
	}
	if err := found.Close(); err != nil {
		t.Fatal(err)
	}
	first := addNamed(t, home, repo, "garden")
	if !first.Marketplace.Loose || !slices.Equal(skills(first), []string{"water"}) {
		t.Errorf("%+v", first.Marketplace)
	}

	testrepo.Write(t, repo, map[string]string{"skills/compost/SKILL.md": bed("compost")})
	testrepo.Commit(t, repo)
	second := update(t, home, "garden")
	if !slices.Equal(skills(second), []string{"compost", "water"}) || second.Marketplace.Name != "garden" {
		t.Errorf("%+v", second.Marketplace)
	}
	rewrite(t, Snapshot{Dir: filepath.Join(home.Dir(), "store", "garden", second.ID)},
		func(m map[string]any) { m["format"] = 2 })
	again, err := home.Load("garden")
	if err != nil || !slices.Equal(skills(again), skills(second)) || !again.Marketplace.Loose {
		t.Errorf("%v %+v", err, again.Marketplace)
	}

	if err := os.RemoveAll(filepath.Join(repo, "skills")); err != nil {
		t.Fatal(err)
	}
	testrepo.Commit(t, repo)
	if _, err := home.PrepareUpdate(bg, "garden"); err == nil || !strings.Contains(err.Error(), "no SKILL.md") {
		t.Errorf("%v", err)
	}
}

// A source with a marketplace file does not become loose without a word.
func TestSourceThatLosesItsMarketplaceFile(t *testing.T) {
	testrepo.Isolate(t)
	repo := testrepo.New(t, testrepo.Market("m"))
	home := open(t)
	add(t, home, repo)
	if err := os.Remove(filepath.Join(repo, ".claude-plugin", "marketplace.json")); err != nil {
		t.Fatal(err)
	}
	testrepo.Write(t, repo, map[string]string{"skills/water/SKILL.md": bed("water")})
	testrepo.Commit(t, repo)
	if _, err := home.PrepareUpdate(bg, "m"); err == nil || !strings.Contains(err.Error(), "nothing changed") {
		t.Errorf("%v", err)
	}
}

func TestInlineCommandInASnapshot(t *testing.T) {
	testrepo.Isolate(t)
	market := func(text string) map[string]string {
		files := testrepo.Market("m")
		files[".claude-plugin/marketplace.json"] = `{"name":"m","plugins":[{"name":"a","source":"./a",
			"commands":{"plan":{"content":"` + text + `"}}}]}`
		return files
	}
	repo := testrepo.New(t, market("Plan with !`ls`."))
	home := open(t)
	old := add(t, home, repo)
	stored, err := home.Load("m")
	if err != nil {
		t.Fatal(err)
	}
	command := func(s Snapshot) pkgformat.Item {
		i := slices.IndexFunc(s.Marketplace.Packages[0].Items, func(i pkgformat.Item) bool { return i.Name == "plan" })
		return s.Marketplace.Packages[0].Items[i]
	}
	if got := command(stored); got.Content != "Plan with !`ls`." || got.File != "" || !got.InlineShell {
		t.Errorf("%+v", got)
	}
	testrepo.Write(t, repo, market("Plan with !`pwd`."))
	testrepo.Commit(t, repo)
	changes, err := Compare(old, update(t, home, "m"))
	if err != nil || len(changes) != 1 || len(changes[0].Items.Changed) != 1 || len(changes[0].InlineShell.Changed) != 1 {
		t.Errorf("%v %+v", err, changes)
	}
}
