package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

// bigMarket has "a" of its own, which needs "beds", and 11 packages of repositories that are not there.
func bigMarket(t *testing.T, beds string) string {
	t.Helper()
	entries := []string{
		`{"name": "a", "source": "./a", "dependencies": ["beds"]}`,
		fmt.Sprintf(`{"name": "beds", "source": {"source": "url", "url": %q}}`, beds),
	}
	for i := range 11 {
		entries = append(entries,
			fmt.Sprintf(`{"name": "shed%d", "source": {"source": "url", "url": "/nonexistent/s%d"}}`, i, i))
	}
	files := testrepo.Market("garden")
	files[".claude-plugin/marketplace.json"] = `{"name": "garden", "plugins": [` + strings.Join(entries, ", ") + `]}`
	return testrepo.New(t, files)
}

func TestChoosingPackagesInATerminal(t *testing.T) {
	beech := testrepo.Isolate(t)
	beds := testrepo.New(t, map[string]string{"skills/s/SKILL.md": skill("description: a bed", "Dig.")})
	repo := bigMarket(t, beds)

	output := no(t, beech, "source", "add", repo)
	contains(t, output, "This marketplace names 12 other repositories, more than 10, so none of them was read.",
		"Their packages: beds, shed0, shed1,", "add \"--package <name>\" to this command",
		"beech source choose garden --add <name>", "Type yes to add the marketplace without them: ",
		"a@garden depends on beds@garden, which is not chosen. To choose it, run: beech source choose garden --add beds")
	lacks(t, output, "Reading repository", "Package beds@garden")

	output, err := inTerminal(t, "yes\n", "source", "add", repo, "--package", "bed")
	if err == nil || !strings.Contains(output, `has no package "bed". Close names: beds`) {
		t.Errorf("%v: %s", err, output)
	}
	if there(beech, "state.json") {
		t.Error("nothing may change")
	}

	yes(t, "source", "add", repo)
	output, err = plain(t, "", "source", "show", "garden")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, output, `Package beds@garden is not chosen: run "beech source choose garden --add beds"`,
		`Package shed10@garden is not chosen: run`)
	output, err = plain(t, "", "show", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	contains(t, output, `not chosen: run "beech source choose garden --add <name>" for one of: beds, shed0,`)
	lacks(t, output, "problem:")
	output, err = plain(t, "", "show", t.TempDir(), "--json")
	if err != nil {
		t.Fatal(err)
	}
	contains(t, output, `"package": "beds@garden"`, `"not_chosen": [`)

	output = no(t, beech, "source", "choose", "garden", "--add", "beds")
	contains(t, output, "Reading repository 1 of 1", "Chosen:", "Package beds@garden, version ", "skill beds:s")
	lacks(t, output, "which is not chosen", "shed0")
	yes(t, "source", "choose", "garden", "--add", "beds")
	if got := sourceOf(t, "garden").Chosen; len(got) != 1 || got[0] != "beds" {
		t.Errorf("%q", got)
	}

	output, err = inTerminal(t, "", "source", "choose", "garden", "--add", "beds")
	output = strings.ReplaceAll(output, "\r\n", "\n")
	if err != nil || !strings.Contains(output, "is up to date") {
		t.Errorf("%v: %s", err, output)
	}
	output = yes(t, "source", "choose", "garden", "--remove", "beds")
	contains(t, output, `Package beds@garden is no longer chosen, and is not chosen: run`)

	output, err = inTerminal(t, "yes\n", "source", "choose", "garden", "--add", "shed")
	if err == nil || !strings.Contains(output, "Close names: shed0, shed1") {
		t.Errorf("%v: %s", err, output)
	}
	output, err = plain(t, "", "source", "choose", "garden", "--add", "beds")
	if err == nil || !strings.Contains(output, "needs an interactive terminal") {
		t.Errorf("%v: %s", err, output)
	}
	output, err = plain(t, "", "source", "choose", "garden")
	if err == nil || !strings.Contains(output, "needs --add or --remove") {
		t.Errorf("%v: %s", err, output)
	}
}

func TestAddWithPackages(t *testing.T) {
	testrepo.Isolate(t)
	beds := testrepo.New(t, map[string]string{"skills/s/SKILL.md": skill("description: a bed", "Dig.")})
	output := yes(t, "source", "add", bigMarket(t, beds), "--package", "beds")
	contains(t, output, "Package beds@garden, version ", "because you did not choose them.",
		"Their packages: shed0, shed1,", "Type yes to approve and activate this snapshot: ")
	lacks(t, output, "more than 10", "which is not chosen")
}
