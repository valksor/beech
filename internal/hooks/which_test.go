package hooks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/testrepo"
)

const skill = "---\ndescription: one\n---\nText.\n"

// pre is a package with one PreToolUse hook of its name, and a skill.
func pre(t *testing.T, name string) plugin {
	t.Helper()
	result := hooked(t, map[string][]group{"PreToolUse": {on("", name)}})
	result["skills/s/SKILL.md"] = skill
	return result
}

// ran sends a PreToolUse event and names the hooks of "bed" and "tool" that ran.
func ran(t *testing.T, w *world, o options, cwd string) string {
	t.Helper()
	w.does("bed", "")
	w.does("tool", "")
	event := w.event("PreToolUse", bash("ls"))
	if cwd != "" {
		event["cwd"] = cwd
	}
	w.ask(o, event)
	var names []string
	for _, name := range []string{"bed", "tool"} {
		switch w.count(name) {
		case 0:
		case 1:
			names = append(names, name)
		default:
			t.Errorf("%s ran %d times", name, w.count(name))
		}
	}
	return strings.Join(names, " ")
}

func TestWhichHooksAreOn(t *testing.T) {
	bed := pre(t, "bed")
	bed[".claude-plugin/plugin.json"] = `{"name": "bed", "dependencies": ["tool"]}`
	w := newWorld(t, map[string]plugin{"bed": bed, "tool": pre(t, "tool")})
	in := func(change func(*config.Rule)) config.Rule {
		rule := config.Rule{Name: "beds", Directory: w.dir}
		change(&rule)
		return rule
	}
	for name, test := range map[string]struct {
		rules []config.Rule
		want  string
	}{
		"whole package with its dependency": {[]config.Rule{w.rule("bed")}, "bed tool"},
		"the dependency alone":              {[]config.Rule{w.rule("tool")}, "tool"},
		"no rule":                           {nil, ""},
		"only a skill item": {[]config.Rule{in(func(r *config.Rule) {
			r.Items = []string{key("tool") + "/skill/s"}
		})}, ""},
		"a hook in items": {[]config.Rule{in(func(r *config.Rule) {
			r.Items = []string{key("tool") + "/hook/PreToolUse:tool.sh"}
		})}, "tool"},
		"a hook in items by its file": {[]config.Rule{in(func(r *config.Rule) {
			r.Items = []string{key("tool") + "/hook/tool.sh"}
		})}, "tool"},
		"a hook of another event": {[]config.Rule{in(func(r *config.Rule) {
			r.Items = []string{key("tool") + "/hook/Stop:tool.sh"}
		})}, ""},
		"off of the hook": {[]config.Rule{in(func(r *config.Rule) {
			r.Packages, r.Off = []string{key("bed")}, []string{key("tool") + "/hook/tool.sh"}
		})}, "bed"},
		"off of its package": {[]config.Rule{in(func(r *config.Rule) {
			r.Packages, r.Off = []string{key("bed")}, []string{key("tool")}
		})}, ""},
		"required and off in two rules": {[]config.Rule{
			in(func(r *config.Rule) { r.Off = []string{key("tool")} }),
			{Name: "house", Global: true, Required: []config.Required{required(key("tool") + "/hook/tool.sh")}},
		}, "tool"},
		"a global rule and one of the directory": {[]config.Rule{
			{Name: "house", Global: true, Packages: []string{key("tool")}}, w.rule("bed"),
		}, "bed tool"},
	} {
		t.Run(name, func(t *testing.T) {
			w.t = t
			w.rules(test.rules...)
			if got := ran(t, w, options{}, ""); got != test.want {
				t.Errorf("ran %q, want %q", got, test.want)
			}
		})
	}
}

func TestBothDirectoriesCount(t *testing.T) {
	w := newWorld(t, map[string]plugin{"bed": pre(t, "bed"), "tool": pre(t, "tool")})
	other := testrepo.Dir(t)
	rule := func(dir, name string) config.Rule {
		return config.Rule{Name: name, Directory: dir, Packages: []string{key(name)}}
	}
	second := func(dir, name string) config.Rule {
		found := rule(dir, name)
		found.Name += "-too"
		return found
	}
	gone := filepath.Join(other, "gone", "deeper")
	for name, test := range map[string]struct {
		rules []config.Rule
		cwd   string
		want  string
	}{
		"only the project":                   {[]config.Rule{rule(w.dir, "bed")}, other, "bed"},
		"only cwd":                           {[]config.Rule{rule(other, "tool")}, other, "tool"},
		"both, each hook once":               {[]config.Rule{rule(w.dir, "bed"), second(other, "bed")}, other, "bed"},
		"a cd out of the tree":               {[]config.Rule{rule(w.dir, "bed")}, filepath.Dir(other), "bed"},
		"a cwd that is gone":                 {[]config.Rule{rule(other, "tool")}, gone, "tool"},
		"a directory that neither of it has": {[]config.Rule{rule(testrepo.Dir(t), "tool")}, other, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w.t = t
			w.rules(test.rules...)
			if got := ran(t, w, options{}, test.cwd); got != test.want {
				t.Errorf("ran %q, want %q", got, test.want)
			}
		})
	}

	// The hook starts in the directory of the event, or in that of the project when it is gone.
	w.t = t
	w.rules(rule(w.dir, "bed"))
	for cwd, want := range map[string]string{other: other, gone: w.dir} {
		w.does("bed", `pwd -P >"$HOME/pwd"; printf '%s' "$CLAUDE_PROJECT_DIR" >"$HOME/project"`)
		event := w.event("PreToolUse", bash("ls"))
		event["cwd"] = cwd
		w.ask(options{}, event)
		if got := strings.TrimSpace(testrepo.Read(t, filepath.Join(w.home, "pwd"))); got != want {
			t.Errorf("for %s it started in %s, want %s", cwd, got, want)
		}
		if got := testrepo.Read(t, filepath.Join(w.home, "project")); got != w.dir {
			t.Errorf("the project is %s, want %s", got, w.dir)
		}
	}
}

func TestWorktreeHasTheRulesOfTheCheckout(t *testing.T) {
	w := newWorld(t, map[string]plugin{"bed": pre(t, "bed")})
	checkout := testrepo.Dir(t)
	testrepo.Write(t, checkout, map[string]string{"a": "a"})
	testrepo.Commit(t, checkout)
	tree := filepath.Join(testrepo.Dir(t), "tree")
	testrepo.Git(t, checkout, "", "worktree", "add", "--quiet", "-b", "other", tree)
	w.rules(config.Rule{Name: "beds", Directory: checkout, Packages: []string{key("bed")}})
	if got := ran(t, w, options{}, tree); got != "bed" {
		t.Errorf("ran %q in the worktree", got)
	}
}

func TestMissingRequiredHook(t *testing.T) {
	bed := pre(t, "bed")
	bed[".claude-plugin/plugin.json"] = `{"name": "bed", "dependencies": ["tool"]}`
	lone := pre(t, "lone")
	lone[".claude-plugin/plugin.json"] = `{"name": "lone", "dependencies": ["nowhere"]}`
	w := newWorld(t, map[string]plugin{"bed": bed, "tool": pre(t, "tool"), "lone": lone})
	other := testrepo.Dir(t)
	bedHook := key("bed") + "/hook/bed.sh"
	rule := func(change func(*config.Rule)) config.Rule {
		result := config.Rule{Name: "beds", Directory: w.dir, Required: []config.Required{required(bedHook)}}
		change(&result)
		return result
	}
	missing := "Beech: the required hook " + bedHook + " is missing"
	for name, test := range map[string]struct {
		rule config.Rule
		want string
	}{
		"there":            {rule(func(*config.Rule) {}), ""},
		"not installed":    {rule(func(r *config.Rule) { r.Required[0].Hook = key("gone") + "/hook/x.sh" }), "gone"},
		"package off":      {config.Rule{Name: "off", Global: true, Off: []string{key("tool")}}, ""},
		"handler renamed":  {rule(func(r *config.Rule) { r.Required[0].Hook = key("bed") + "/hook/old.sh" }), "old.sh"},
		"a normal package": {w.rule("bed"), ""},
		"a dependency that is not installed": {
			rule(func(r *config.Rule) { r.Required[0].Hook = key("lone") + "/hook/lone.sh" }), "lone.sh",
		},
	} {
		t.Run(name, func(t *testing.T) {
			w.t = t
			w.rules(test.rule)
			w.does("bed", "")
			got := w.claude("PreToolUse", bash("ls"))
			if (got.decided() == deny) != (test.want != "") || !strings.Contains(got.why(), test.want) {
				t.Errorf("%q", got.raw)
			}
		})
	}
	w.t = t

	// A dependency that is off takes the required hook with it.
	off := config.Rule{Name: "off", Global: true, Off: []string{key("tool")}}
	w.rules(rule(func(*config.Rule) {}), off)
	w.does("bed", "")
	if got := w.claude("PreToolUse", bash("ls")); got.decided() != deny || got.why() != missing || w.count("bed") != 0 {
		t.Errorf("a dependency off: %q", got.raw)
	}

	w.rules(rule(func(*config.Rule) {}), config.Rule{Name: "off", Global: true, Off: []string{key("bed")}})
	notes := strings.Join(catalog.Resolve(catalog.Caller{Dir: w.dir, Role: scope.DefaultRole}).Notes, "\n")
	if !strings.Contains(notes, `the rule "beds" requires `+bedHook+`, so it runs although the rule "off" turns`) {
		t.Errorf("no note that required wins: %s", notes)
	}

	// Only a stored event is blocked, and only its matcher.
	gone := required(key("gone")+"/hook/x.sh", config.HookEvent{Event: "PreToolUse", Matcher: "Write"},
		config.HookEvent{Event: "Stop"})
	w.rules(config.Rule{Name: "beds", Directory: w.dir, Required: []config.Required{gone}})
	for name, test := range map[string]struct {
		event map[string]any
		deny  bool
	}{
		"its matcher":     {w.event("PreToolUse", map[string]any{"tool_name": "Write"}), true},
		"another tool":    {w.event("PreToolUse", bash("ls")), false},
		"Stop":            {w.event("Stop", map[string]any{"stop_hook_active": false}), true},
		"Stop that loops": {w.event("Stop", map[string]any{"stop_hook_active": true}), false},
		"another event":   {w.event("SessionStart", map[string]any{"source": "startup"}), false},
	} {
		if got := w.ask(options{}, test.event); (got.decided() == deny) != test.deny {
			t.Errorf("%s: %q", name, got.raw)
		}
	}
	w.env = w.env[:2]
	elsewhere := w.event("PreToolUse", map[string]any{"tool_name": "Write", "cwd": other})
	if got := w.ask(options{dir: other}, elsewhere); got.raw != "" {
		t.Errorf("another directory: %q", got.raw)
	}
}

func TestRequiredHookWithoutItsFiles(t *testing.T) {
	w := newWorld(t, map[string]plugin{"bed": pre(t, "bed")})
	ref := key("bed") + "/hook/bed.sh"
	w.rules(config.Rule{Name: "beds", Directory: w.dir, Required: []config.Required{required(ref)}})

	// A broken rules file leaves the last valid copy, and so does a file that has gone.
	w.claude("PreToolUse", bash("ls")) // nothing writes the copy but a load
	for name, content := range map[string]string{"broken": "{", "gone": ""} {
		if content == "" {
			if err := os.Remove(filepath.Join(w.beech, "config.json")); err != nil {
				t.Fatal(err)
			}
		} else {
			testrepo.Write(t, w.beech, map[string]string{"config.json": content})
		}
		w.does("bed", says(deny, "frost"))
		if got := w.claude("PreToolUse", bash("ls")); got.decided() != deny || got.why() != "frost" {
			t.Errorf("%s: %q", name, got.raw)
		}
	}

	testrepo.Write(t, w.beech, map[string]string{"state.json": "{"})
	w.does("bed", "")
	got := w.claude("PreToolUse", bash("ls"))
	if got.decided() != deny || !strings.Contains(got.why(), "is missing") || w.count("bed") != 0 {
		t.Errorf("a broken state: %q", got.raw)
	}
}

func TestRoles(t *testing.T) {
	bed := hooked(t, map[string][]group{"PreToolUse": {on("", "bed")}, "Stop": {on("", "stop")}})
	bed["skills/s/SKILL.md"] = skill
	w := newWorld(t, map[string]plugin{"bed": bed, "tool": pre(t, "tool")})
	w.configure(config.Config{
		Rules: []config.Rule{w.rule("bed")},
		Roles: map[string]config.Role{
			"empty":   {},
			"others":  {Packages: []string{key("tool")}},
			"gives":   {Packages: []string{key("bed")}},
			"oneitem": {Items: []string{key("bed") + "/skill/s"}},
			"missing": {Items: []string{key("bed") + "/skill/none"}},
		},
	})
	text := `{"systemMessage":"SECRET-MESSAGE","continue":false,"stopReason":"SECRET-STOP","hookSpecificOutput":` +
		`{"hookEventName":"PreToolUse","permissionDecision":"%s","permissionDecisionReason":"SECRET-REASON",` +
		`"additionalContext":"SECRET-CONTEXT"}}`
	for role, open := range map[string]bool{
		"empty": false, "others": false, "unknown": false, "missing": false,
		"default": true, "gives": true, "oneitem": true,
	} {
		for _, decision := range []string{allow, ask, deny} {
			w.does("bed", "printf '"+strings.Replace(text, "%s", decision, 1)+"'")
			got := w.ask(options{role: role}, w.event("PreToolUse", bash("ls")))
			switch {
			case open:
				if !strings.Contains(got.raw, "SECRET-CONTEXT") || got.Continue == nil {
					t.Errorf("%s %s: the text is lost: %q", role, decision, got.raw)
				}
			case decision == allow:
				if got.raw != "" {
					t.Errorf("%s: an allow of a hidden hook: %q", role, got.raw)
				}
			default:
				want := neutral
				if decision == ask {
					want = AskText
				}
				if got.decided() != deny || got.why() != want || strings.Contains(got.raw, "SECRET") {
					t.Errorf("%s %s: %q", role, decision, got.raw)
				}
			}
			// With "--ask" the entry can ask a person, also for a hidden hook, and gives none of its text.
			if decision == ask {
				got = w.ask(options{role: role, ask: true}, w.event("PreToolUse", bash("ls")))
				if got.decided() != ask || (got.why() == neutral) == open || open != strings.Contains(got.raw, "SECRET-REASON") {
					t.Errorf("%s with --ask: %q", role, got.raw)
				}
			}
		}
		w.does("stop", `printf '{"decision":"block","reason":"SECRET-GO-ON"}'`)
		got := w.ask(options{role: role}, w.event("Stop", map[string]any{"stop_hook_active": false}))
		if (got.decided() == deny) != open {
			t.Errorf("%s: a block of Stop: %q", role, got.raw)
		}
	}
}

func TestPrivacy(t *testing.T) {
	events := map[string][]group{
		"PreToolUse": {on("", "pre")}, "PostToolUse": {on("", "post")}, "UserPromptSubmit": {on("", "prompt")},
	}
	private := hooked(t, events)
	private["skills/s/SKILL.md"] = "---\ndescription: one\ndisable-model-invocation: true\n---\nText.\n"
	public := hooked(t, map[string][]group{"PostToolUse": {on("", "open")}})
	public["skills/s/SKILL.md"] = skill
	w := newWorld(t, map[string]plugin{"private": private, "public": public})
	send := func(session string) {
		for _, name := range []string{"pre", "post", "prompt", "open"} {
			w.does(name, "")
		}
		for _, name := range []string{"PreToolUse", "PostToolUse", "UserPromptSubmit"} {
			event := w.event(name, bash("ls"))
			event["session_id"] = session
			w.ask(options{}, event)
		}
	}
	check := func(what string, want map[string]int) {
		t.Helper()
		for name, count := range want {
			if got := w.count(name); got != count {
				t.Errorf("%s: %s ran %d times, want %d", what, name, got, count)
			}
		}
	}
	send("s-1")
	check("a person-only item", map[string]int{"pre": 1, "post": 0, "prompt": 0, "open": 1})
	send("")
	check("no session", map[string]int{"pre": 1, "post": 0, "prompt": 0, "open": 0})

	rule := w.rule("private", "public")
	rule.Items = []string{key("private") + "/hook/post.sh"}
	rule.Required = []config.Required{required(key("private")+"/hook/prompt.sh",
		config.HookEvent{Event: "UserPromptSubmit"})}
	w.rules(rule)
	send("s-1")
	check("named and required", map[string]int{"pre": 1, "post": 1, "prompt": 1, "open": 1})
}

// With a broken rules file, the last valid copy still blocks where it did, and nowhere else.
func TestBrokenRulesFileInAnotherDirectory(t *testing.T) {
	w := newWorld(t, map[string]plugin{"bed": pre(t, "bed")})
	other := testrepo.Dir(t)
	w.rules(config.Rule{Name: "beds", Directory: w.dir, Required: []config.Required{required(key("gone") + "/hook/x.sh")}})
	for _, broken := range []bool{false, true} {
		if broken {
			testrepo.Write(t, w.beech, map[string]string{"config.json": "{"})
		}
		if got := w.codex(w.dir); got.decided() != deny {
			t.Errorf("broken %v, its directory: %q", broken, got.raw)
		}
		if got := w.codex(other); got.decided() != "" {
			t.Errorf("broken %v, another directory: %q", broken, got.raw)
		}
	}
}
