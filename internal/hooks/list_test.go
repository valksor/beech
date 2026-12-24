package hooks

import (
	"encoding/json/v2"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
)

// list is the context that "--catalog" gives for the event, or "".
func (w *world) list(client, role, source string) string {
	w.t.Helper()
	input, err := json.Marshal(w.event("SessionStart", map[string]any{"source": source}))
	if err != nil {
		w.t.Fatal(err)
	}
	caller := catalog.Caller{Dir: w.dir, Role: role}
	out, err := Catalog(w.t.Context(), Request{Client: client, Caller: caller, Env: w.env, Input: input})
	if err != nil {
		w.t.Fatal(err)
	}
	if len(out) == 0 {
		return ""
	}
	var printed reply
	if err := json.Unmarshal(out, &printed); err != nil || printed.Specific.Event != "SessionStart" {
		w.t.Fatalf("%q: %v", out, err)
	}
	return printed.Specific.Context
}

func skillText(description string) string {
	return "---\ndescription: " + description + "\n---\nText.\n"
}

func TestListOfSkills(t *testing.T) {
	w := newWorld(t, map[string]plugin{"beds": {
		"skills/sow/SKILL.md":    skillText("Sow seeds in rows."),
		"skills/rake/SKILL.md":   skillText("Rake the soil."),
		"commands/water.md":      skillText("Water the beds."),
		"commands/weed.md":       skillText("Weed the beds."),
		"agents/scout.md":        "---\nname: scout\ndescription: Looks for slugs.\n---\nText.\n",
		"skills/hidden/SKILL.md": skillText("Turn the compost."),
	}})
	w.configure(config.Config{
		Rules: []config.Rule{w.rule("beds")},
		Roles: map[string]config.Role{
			"sowing": {Items: []string{key("beds") + "/skill/sow", key("beds") + "/command/water"}},
			"empty":  {},
		},
	})

	got := w.list(ClaudeCode, "default", "startup")
	for _, want := range []string{
		"Load one with the Beech tool load", "- beds:sow: Sow seeds in rows.", "- beds:rake: Rake the soil.",
		"Commands and agents per package:\n- beds: 2 commands, 1 agent",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q:\n%s", want, got)
		}
	}
	if strings.Index(got, "Skills:") > strings.Index(got, "Commands and agents") {
		t.Errorf("skills come first:\n%s", got)
	}
	got = w.list(Codex, "sowing", "clear")
	if !strings.Contains(got, "beds:sow") || !strings.Contains(got, "- beds: 1 command") ||
		strings.Contains(got, "rake") || strings.Contains(got, "hidden") || strings.Contains(got, "agent,") {
		t.Errorf("the role: %s", got)
	}
	for label, got := range map[string]string{
		"an empty role":     w.list(ClaudeCode, "empty", "startup"),
		"an unknown role":   w.list(ClaudeCode, "nobody", "startup"),
		"a resumed session": w.list(ClaudeCode, "default", "resume"),
	} {
		if got != "" {
			t.Errorf("%s: %q", label, got)
		}
	}
	// Another event gets no list.
	input, err := json.Marshal(w.event("UserPromptSubmit"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := Catalog(t.Context(), Request{Client: ClaudeCode, Caller: catalog.Caller{Dir: w.dir, Role: "default"}, Input: input})
	if err != nil || len(out) != 0 {
		t.Errorf("%v: %q", err, out)
	}
}

func TestLongListOfSkills(t *testing.T) {
	for name, test := range map[string]struct {
		count int
		// suffix ends the name of each skill.
		suffix, description string
		// What the list has, and what it does not have.
		has, lacks string
	}{
		"shorter descriptions": {60, "", strings.Repeat("long ", 80), "- beds:s000: long long", strings.Repeat("long ", 50)},
		"names only":           {300, "", strings.Repeat("long ", 80), "- beds:s299\n", "s000: long"},
		"hidden items":         {500, "-of-the-long-bed", "Sow.", "Not listed here: ", "s499"},
	} {
		t.Run(name, func(t *testing.T) {
			files := plugin{}
			for i := range test.count {
				files[fmt.Sprintf("skills/s%03d%s/SKILL.md", i, test.suffix)] = skillText(test.description)
			}
			w := newWorld(t, map[string]plugin{"beds": files})
			got := w.list(ClaudeCode, "default", "startup") + "\n"
			if len(got) > listLimit+1 || !strings.Contains(got, test.has) || strings.Contains(got, test.lacks) {
				t.Fatalf("%d bytes: %s", len(got), got)
			}
			_, after, hidden := strings.Cut(got, "Not listed here: ")
			if !hidden {
				return
			}
			number, _, _ := strings.Cut(after, " ")
			count, err := strconv.Atoi(number)
			if listed := strings.Count(got, "\n- beds:"); err != nil || listed+count != test.count {
				t.Errorf("%d listed and %q hidden of %d", listed, number, test.count)
			}
		})
	}
}
