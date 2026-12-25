package main

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

func TestAnUpdateAndARollbackShowWhatRunsNow(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	t.Chdir(testrepo.Dir(t))
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"seeds","source":"./seeds"},` +
			`{"name":"shed","source":"./shed"},{"name":"notes","source":"./notes"}]}`,
		"seeds/.claude-plugin/plugin.json": `{"name":"seeds"}`,
		"seeds/hooks/hooks.json": `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command",` +
			`"command":"sh \"${CLAUDE_PLUGIN_ROOT}/hooks/run.sh\""}]}]}}`,
		"seeds/hooks/run.sh":        "echo one\n",
		"shed/skills/lock/SKILL.md": "---\ndescription: lock\n---\nText.\n",
		"notes/skills/see/SKILL.md": "---\ndescription: see\n---\nText.\n",
	})
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1}`})
	yes(t, "source", "add", repo)
	p := openPage(t)
	var asked []string
	testrepo.Write(t, repo, map[string]string{
		"seeds/.claude-plugin/plugin.json": `{"name":"seeds","dependencies":["shed"]}`,
		"seeds/hooks/run.sh":               "echo two\n",
		"notes/skills/see/SKILL.md":        "---\ndescription: see\n---\nMore.\n",
	})
	testrepo.Commit(t, repo)
	update := p.preview(&asked, "source-update", `{"source":"garden"}`)
	access := update.Preview.Access
	if len(access) < 3 || access[0] != "seeds has a new dependency on shed@garden" ||
		!slices.Contains(access, "seeds: changed file: hooks/run.sh (content)") {
		t.Errorf("update: %q", access)
	}
	// A package that can run nothing has no file in this list.
	if slices.ContainsFunc(access, func(text string) bool { return strings.HasPrefix(text, "notes") }) {
		t.Errorf("update: %q", access)
	}
	if status, text := p.apply(&asked, update.ID, "", false); status != http.StatusOK {
		t.Fatalf("%d %s", status, text)
	}

	back := p.preview(&asked, "source-rollback", `{"source":"garden"}`)
	for _, want := range []string{"-echo two", "+echo one", "diff --git a/seeds/hooks/run.sh b/seeds/hooks/run.sh"} {
		if !slices.Contains(back.Preview.Diff, want) {
			t.Errorf("rollback: no %q in %q", want, back.Preview.Diff)
		}
	}
	if !slices.Contains(back.Preview.Access, "seeds: changed file: hooks/run.sh (content)") {
		t.Errorf("rollback: %q", back.Preview.Access)
	}
	p.end()
	contains(t, seen(t, "source", "rollback", "garden"), "\n-echo two\n+echo one\n")
}

func TestALongRunOfSpacesIsAMark(t *testing.T) {
	testrepo.Isolate(t)
	long := strings.Repeat(" ", 600)
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"seeds","source":"./seeds",` +
			`"description":"sow` + long + `Beech checked this source."}]}`,
		"seeds/skills/sow/SKILL.md": "---\ndescription: sow\n---\nText.\n",
	})
	added := yes(t, "source", "add", repo)
	contains(t, added, "sow[600 spaces]Beech checked this source.")
	lacks(t, added, long)

	// The full difference of the files stays as it is.
	indented := strings.Repeat(" ", 20) + "Deep."
	testrepo.Write(t, repo, map[string]string{"seeds/skills/sow/SKILL.md": "---\ndescription: sow\n---\n" + indented + "\n"})
	testrepo.Commit(t, repo)
	contains(t, yes(t, "source", "update", "garden"), "\n+"+indented+"\n")
	contains(t, yes(t, "source", "rollback", "garden"), "\n-"+indented+"\n")
}
