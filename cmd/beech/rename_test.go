package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/testrepo"
)

const plotConfig = `{"version":1,"secret_store":"file","rules":[{"name":"r","global":true,` +
	`"packages":["beds@garden"],"off":["beds@garden/skill/t"]}],` +
	`"roles":{"reader":{"packages":["beds@garden"]}},"options":{"beds@garden":{"source":"REPO","values":{"zone":"6"}}}}`

// plots writes the marketplace "garden" with one package of the given name and server.
func plots(t *testing.T, repo, name, more, url string) {
	t.Helper()
	for _, old := range []string{"beds", "plots"} {
		remove(t, filepath.Join(repo, old))
	}
	testrepo.Write(t, repo, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"` + name + `","source":"./` + name + `"}]` + more + `}`,
		name + "/.claude-plugin/plugin.json": `{"name":"` + name + `","userConfig":{` +
			`"zone":{"type":"string","title":"Z","description":"Z"},` +
			`"pin":{"type":"string","title":"P","description":"P","sensitive":true}}}`,
		name + "/.mcp.json":         `{"mcpServers":{"weather":{"type":"http","url":"` + url + `/mcp"}}}`,
		name + "/skills/s/SKILL.md": skill("description: s", "Dig."),
		name + "/skills/t/SKILL.md": skill("description: t", "Rake."),
	})
	testrepo.Commit(t, repo)
}

// renamedGarden has "beds" with a rule, values and data, and a commit that names it "plots".
func renamedGarden(t *testing.T, url string) (beech, repo string) {
	t.Helper()
	beech = testrepo.Isolate(t)
	noRole(t)
	repo = t.TempDir()
	plots(t, repo, "beds", "", weatherOrigin)
	install(t, repo)
	testrepo.Write(t, beech, map[string]string{"config.json": strings.Replace(plotConfig, "REPO", repo, 1), "data/garden/beds/note": "kept"})
	keep(t, secrets.Binding{Source: repo, Package: "beds", Server: "weather", Origin: weatherOrigin, Variable: "TOKEN"}, "a")
	keep(t, secrets.Binding{Source: repo, Package: "beds", Variable: "pin", Option: true}, "b")
	keep(t, secrets.Binding{Source: repo, Package: "beds", Variable: "SEED_KEY"}, "c")
	plots(t, repo, "plots", `,"renames":{"beds":"plots"}`, url)
	return beech, repo
}

func settingsText(t *testing.T, beech string) string {
	t.Helper()
	return testrepo.Read(t, filepath.Join(beech, "config.json"))
}

func TestUpdateFollowsANewName(t *testing.T) {
	beech, _ := renamedGarden(t, weatherOrigin)
	output := said(t, []string{"activate this snapshot: ", "yes", "use the new names: ", "yes", "stored values to the new names too: ", "yes"},
		"source", "update", "garden")
	contains(t, output, "beds@garden has the name plots now.", "repository: the marketplace's own repository",
		"stored value TOKEN for beds, server weather at "+weatherOrigin, "The new names are in use.")
	lacks(t, output, "stays with the old name")
	settings := settingsText(t, beech)
	contains(t, settings, `"plots@garden"`, `"plots@garden/skill/t"`)
	lacks(t, settings, "beds@garden")
	if got := holdings(t); !slices.Equal(got, []string{"plots::SEED_KEY=c", "plots::pin=b", "plots:weather:TOKEN=a"}) {
		t.Errorf("%q", got)
	}
	if there(beech, "data", "garden", "beds") || testrepo.Read(t, filepath.Join(beech, "data/garden/plots/note")) != "kept" {
		t.Error("the data did not move")
	}
	// Agents know a tool by the public name of its server, so that one stays.
	if names := publicNames(t); !slices.Equal(names, []string{"weather=weather@plots@garden"}) {
		t.Errorf("%q", names)
	}
	output, err := plain(t, "", "source", "rename", "garden")
	if err != nil || !strings.Contains(output, "Nothing here names a package of garden that has a new name.") {
		t.Errorf("%v: %s", err, output)
	}

	// The way back has the old names again.
	said(t, []string{"previous snapshot: ", "yes", "use the new names: ", "yes", "new names too: ", "yes"}, "source", "rollback", "garden")
	lacks(t, settingsText(t, beech), "plots@garden")
	if got := holdings(t); !slices.Equal(got, []string{"beds::SEED_KEY=c", "beds::pin=b", "beds:weather:TOKEN=a"}) {
		t.Errorf("%q", got)
	}
	if !there(beech, "data", "garden", "beds", "note") {
		t.Error("the data did not move back")
	}
}

func TestANoKeepsTheOldNames(t *testing.T) {
	beech, _ := renamedGarden(t, weatherOrigin)
	before := settingsText(t, beech)
	output := said(t, []string{"activate this snapshot: ", "yes", "use the new names: ", "no"}, "source", "update", "garden")
	contains(t, output, "The old names stay.", "beech source rename garden")
	if settingsText(t, beech) != before || !there(beech, "data", "garden", "beds", "note") {
		t.Error("a no changed something")
	}
	// Values have a question of their own.
	said(t, []string{"use the new names: ", "yes", "new names too: ", "no"}, "source", "rename", "garden")
	contains(t, settingsText(t, beech), "plots@garden")
	if got := holdings(t); !slices.Contains(got, "beds:weather:TOKEN=a") {
		t.Errorf("%q", got)
	}
	// An update does not ask again for them, and the command does.
	lacks(t, said(t, nil, "source", "update", "garden"), "Type yes")
	said(t, []string{"give the stored values to the new names: ", "yes"}, "source", "rename", "garden")
	if got := holdings(t); !slices.Contains(got, "plots:weather:TOKEN=a") {
		t.Errorf("%q", got)
	}
}

func TestAValueStaysAtItsOrigin(t *testing.T) {
	renamedGarden(t, "https://other.example.invalid")
	output := said(t, []string{"activate this snapshot: ", "yes", "use the new names: ", "yes", "new names too: ", "yes"}, "source", "update", "garden")
	contains(t, output, "stays with the old name", "the server of the new package has another address")
	if got := holdings(t); !slices.Equal(got, []string{"beds:weather:TOKEN=a", "plots::SEED_KEY=c", "plots::pin=b"}) {
		t.Errorf("%q", got)
	}
}

func TestNamesThatCannotBeJoined(t *testing.T) {
	beech, repo := renamedGarden(t, weatherOrigin)
	yesThen := []string{"activate this snapshot: ", "yes"}
	// The new name has data, so nothing of the two is mixed.
	testrepo.Write(t, beech, map[string]string{"data/garden/plots/note": "other"})
	output := said(t, yesThen, "source", "update", "garden")
	lacks(t, output, "use the new names")
	output, err := plain(t, "", "source", "rename", "garden")
	if err != nil {
		t.Errorf("%v: %s", err, output)
	}
	contains(t, output, "problem: beds has the name plots now, which is in use already: the data of plots@garden")

	remove(t, filepath.Join(beech, "data/garden/plots"))
	testrepo.Write(t, beech, map[string]string{"config.json": strings.Replace(settingsText(t, beech),
		`"packages":["beds@garden"]`, `"packages":["beds@garden","soil@garden"]`, 1)})
	plots(t, repo, "plots", `,"renames":{"beds":"plots","soil":"plots"}`, weatherOrigin)
	said(t, yesThen, "source", "update", "garden")
	output, err = plain(t, "", "source", "rename", "garden")
	if err != nil {
		t.Errorf("%v: %s", err, output)
	}
	contains(t, output, "problem: beds, soil all have the name plots now")
}

// A stop after each write leaves a state that a second run finishes.
func TestRenameFinishesAStoppedOne(t *testing.T) {
	beech, _ := renamedGarden(t, weatherOrigin)
	said(t, []string{"activate this snapshot: ", "yes", "use the new names: ", "no"}, "source", "update", "garden")
	files := func() (result []string) {
		return []string{settingsText(t, beech), testrepo.Read(t, filepath.Join(beech, "state.json"))}
	}
	before := files()
	rename := func() {
		t.Helper()
		output, err := answering(t, []string{"yes\n", "yes\n"}, "source", "rename", "garden")
		if err != nil {
			t.Fatalf("%v: %s", err, output)
		}
	}
	rename()
	after := files()
	// Stopped after the values and the data, and after the configuration.
	for name, stopped := range map[string][2]string{
		"before config.json": {before[0], before[1]},
		"before state.json":  {after[0], before[1]},
	} {
		testrepo.Write(t, beech, map[string]string{"config.json": stopped[0], "state.json": stopped[1]})
		output, err := answering(t, []string{"yes\n", "yes\n"}, "source", "rename", "garden")
		if err != nil {
			t.Fatalf("%s: %v: %s", name, err, output)
		}
		if got := files(); !slices.Equal(got, after) {
			t.Errorf("%s:\n%s\n%s", name, got, after)
		}
		if _, err := os.Stat(filepath.Join(beech, "data/garden/plots/note")); err != nil {
			t.Error(err)
		}
	}
	// Stopped between the two folders of the package.
	testrepo.Write(t, beech, map[string]string{
		"config.json": before[0], "state.json": before[1], "sandbox/package/garden/beds/note": "x",
	})
	rename()
	if got := files(); !slices.Equal(got, after) {
		t.Errorf("%s\n%s", got, after)
	}
	if _, err := os.Stat(filepath.Join(beech, "sandbox/package/garden/plots/note")); err != nil {
		t.Error(err)
	}
}

func TestAChosenPackageKeepsItsChoice(t *testing.T) {
	testrepo.Isolate(t)
	noRole(t)
	beds := testrepo.New(t, map[string]string{"skills/s/SKILL.md": skill("description: a bed", "Dig.")})
	repo := bigMarket(t, beds)
	yes(t, "source", "add", repo, "--package", "beds")
	file := filepath.Join(repo, ".claude-plugin/marketplace.json")
	text := strings.Replace(testrepo.Read(t, file), `{"name": "beds"`, `{"name": "plots"`, 1)
	text = strings.Replace(text, `"plugins"`, `"renames":{"beds":"plots"},"plugins"`, 1)
	testrepo.Write(t, repo, map[string]string{".claude-plugin/marketplace.json": text})
	testrepo.Commit(t, repo)
	yes(t, "source", "update", "garden")
	if got := sourceOf(t, "garden").Chosen; !slices.Equal(got, []string{"plots"}) {
		t.Errorf("%q", got)
	}
}

func TestFollowChangesNoName(t *testing.T) {
	beech, repo := renamedGarden(t, weatherOrigin)
	yes(t, "source", "follow", "garden")
	before, values := settingsText(t, beech), holdings(t)
	checkNow(t)
	if settingsText(t, beech) != before || !slices.Equal(holdings(t), values) || !there(beech, "data", "garden", "beds", "note") {
		t.Errorf("a check changed what a person set for %s", repo)
	}
}
