package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/testrepo"
	"github.com/valksor/beech/internal/transfer"
)

const (
	frostHook    = "seeds@garden/hook/PreToolUse:check-frost.sh"
	pathQuestion = "Its path here"
	whichOne     = "anything else to stop: "
	lastQuestion = "Type yes to apply"
	bedsSettings = `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"sh close-the-gate.sh"}]}]}}`
)

// computer is one home. A test has two of them and switches between them.
type computer struct{ home, beech string }

func newComputer(t *testing.T) computer {
	t.Helper()
	beech := testrepo.Isolate(t)
	noRole(t)
	return computer{os.Getenv("HOME"), beech}
}

func (c computer) use(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", c.home)
	t.Setenv("BEECH_HOME", c.beech)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(c.home, ".config"))
}

// files are those that an import can change, to compare them byte by byte.
func (c computer) files(t *testing.T) string {
	t.Helper()
	var all []string
	for _, name := range []string{"state.json", "config.json", "config.valid.json", "credentials.json"} {
		all = append(all, name+": "+testrepo.Read(t, filepath.Join(c.beech, name)))
	}
	return strings.Join(all, "\n")
}

type step struct{ question, answer string }

// converse answers the questions of a command in order, and returns what the terminal showed.
func converse(t *testing.T, args []string, steps ...step) (string, error) {
	t.Helper()
	talk := startTalk(t, args...)
	for _, s := range steps {
		if !talk.await(s.question) {
			break
		}
		talk.send(s.answer + "\n")
	}
	output, err := talk.end()
	return strings.ReplaceAll(output, "\r\n", "\n"), err
}

func imports(t *testing.T, file string, steps ...step) string {
	t.Helper()
	output, err := converse(t, []string{"import", file}, steps...)
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	return output
}

func exports(t *testing.T) (file, notes string) {
	t.Helper()
	run := command(t, "export")
	var out, errs strings.Builder
	run.Stdout, run.Stderr = &out, &errs
	if err := run.Run(); err != nil {
		t.Fatalf("%v: %s", err, errs.String())
	}
	return out.String(), errs.String()
}

func saved(t *testing.T, content string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "garden.json")
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// edited is the file after a change by hand.
func edited(t *testing.T, content string, change func(*transfer.File)) string {
	t.Helper()
	read, err := transfer.Read(saved(t, content))
	if err != nil {
		t.Fatal(err)
	}
	change(&read)
	data, err := read.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return saved(t, string(data))
}

// garden is a computer with the example package, and choices of each kind.
type garden struct {
	computer
	repo, beds, notes string
}

func newGarden(t *testing.T) garden {
	t.Helper()
	g := garden{computer: newComputer(t), repo: testrepo.Example(t)}
	g.beds = folder(t, filepath.Join(g.home, "garden", "beds"))
	g.notes = folder(t, filepath.Join(g.home, "garden", "notes"))
	testrepo.Write(t, g.beds, map[string]string{".claude/settings.json": bedsSettings})
	yes(t, "source", "add", g.repo)
	yes(t, "rule", "set", "garden", "--dir", g.beds, "--package", "seeds@garden", "--required", frostHook,
		"--sandbox", "seeds@garden")
	if output, err := answering(t, []string{"yes\n", "no\n"}, "role", "set", "helper", "--package", "seeds@garden"); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	yes(t, "grant", "set", "tools@garden", "--read", g.notes)
	yes(t, "project", "set", g.beds, "--hooks", "pinned")
	yes(t, "program", "add", "rows", "tools", "--", "rows")
	yes(t, "server", "add", "weather", "--", "weather-mcp", "--units", "metric")
	configure(t, g.beech, func(c *config.Config) {
		c.Servers = map[string]config.Server{
			"server/weather":              {ReadOnly: []string{"forecast"}},
			"seeds@garden/server/almanac": {Source: g.repo, ReadOnly: []string{"when"}},
		}
	})
	return g
}

// second is another computer with its own folders for the project and the notes of the first one.
func second(t *testing.T) (c computer, beds, notes string) {
	t.Helper()
	c = newComputer(t)
	beds = folder(t, filepath.Join(c.home, "work", "beds"))
	notes = folder(t, filepath.Join(c.home, "work", "notes"))
	testrepo.Write(t, beds, map[string]string{".claude/settings.json": bedsSettings})
	return c, beds, notes
}

// pathsOfTheSecond turns the paths of the first computer into those of the second one.
func pathsOfTheSecond(t *testing.T, a garden, b computer, beds, notes string) *strings.Replacer {
	t.Helper()
	return strings.NewReplacer(
		resolved(t, a.beds), resolved(t, beds), resolved(t, a.notes), resolved(t, notes), a.beds, beds, a.notes, notes,
		a.beech, b.beech, resolved(t, a.beech), resolved(t, b.beech),
	)
}

func resolved(t *testing.T, path string) string {
	t.Helper()
	result, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestImportGivesTheSameCatalog(t *testing.T) {
	a := newGarden(t)
	shownA, err := plain(t, "", "show", a.beds, "--json")
	if err != nil {
		t.Fatalf("%v: %s", err, shownA)
	}
	file, notes := exports(t)
	lacks(t, file, a.home)
	contains(t, file, `"~/garden/beds"`, `"~/garden/notes"`)
	lacks(t, notes, "${")

	// On the computer that made it, there is nothing to do.
	before := a.files(t)
	contains(t, imports(t, saved(t, file)), "Nothing to change")
	if a.files(t) != before {
		t.Error("an import of the own export changed a file")
	}

	b, beds, notesB := second(t)
	out := filepath.Join(t.TempDir(), "file.json")
	a.use(t)
	if output, err := plain(t, "", "export", out); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	if info, err := os.Stat(out); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v %v", info, err)
	}
	b.use(t)
	output := imports(t, out, step{pathQuestion, beds}, step{pathQuestion, notesB}, step{lastQuestion, "yes"})
	contains(t, output, "Package seeds@garden", "can run", "~/garden/beds is not on this computer",
		"The rule garden, new", "The grant tools@garden, new", "It starts: weather-mcp", "An agent can run it without",
		"these tools of it: forecast", "The project hooks of ~/work/beds, new", "sh close-the-gate.sh", "Required: "+frostHook,
		"Imported")

	shownB, err := plain(t, "", "show", beds, "--json")
	if err != nil {
		t.Fatalf("%v: %s", err, shownB)
	}
	want := pathsOfTheSecond(t, a, b, beds, notesB).Replace(shownA)
	if shownB != want {
		t.Errorf("another catalog:\n%s\nwant:\n%s", shownB, want)
	}

	// The same file a second time changes nothing.
	before = b.files(t)
	output = imports(t, out, step{pathQuestion, beds}, step{pathQuestion, notesB})
	contains(t, output, "Nothing to change")
	lacks(t, output, "Type yes", "differ")
	if b.files(t) != before {
		t.Error("the second import changed a file")
	}
}

func TestExportHasNoSecret(t *testing.T) {
	a := newGarden(t)
	orchard := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"orchard","plugins":[{"name":"trees","source":"./trees"}]}`,
		"trees/.claude-plugin/plugin.json": `{"name":"trees","userConfig":{` +
			`"greeting":{"type":"string"},"store":{"type":"directory"},"key":{"type":"string","sensitive":true},` +
			`"pin":{"type":"string","sensitive":true,"required":true}}}`,
		"trees/skills/graft/SKILL.md": skill("description: graft", "Text."),
	})
	yes(t, "source", "add", orchard)
	ctx := context.Background()
	values := secrets.Open(opened(t), "file")
	for binding, value := range map[secrets.Binding]string{
		{Server: "weather", Variable: "STORED"}:                                "planted-stored-value",
		{Source: orchard, Package: "trees", Variable: "key", Option: true}:     "planted-sensitive-option",
		{Source: a.repo, Package: "tools", Server: "", Variable: "SCRIPT_KEY"}: "planted-script-value",
	} {
		if err := values.Set(ctx, binding, value, ""); err != nil {
			t.Fatal(err)
		}
	}
	login := secrets.Binding{Server: "web", Origin: "https://web.example.invalid"}
	if err := values.SetLogin(ctx, login, "https://login.example.invalid", "planted-login"); err != nil {
		t.Fatal(err)
	}
	configure(t, a.beech, func(c *config.Config) {
		c.SecretStore = "file"
		c.Rules[0].Env = map[string]string{"ZONE": "planted-rule-value"}
		c.Profiles = []config.Profile{{Client: config.ClientClaude, Directory: "/planted-profile"}}
		c.Runtimes = map[string]config.Runtime{"jq": {Path: "/planted-runtime/jq", Version: "1.7", Minimum: "1.6"}}
		c.Options = map[string]config.Options{"trees@orchard": {Source: orchard, Values: map[string]string{
			"greeting": "hello", "store": filepath.Join(a.home, "garden"), "key": "planted-copy-of-the-sensitive-one",
		}}}
		own := func(name, declaration string) { c.OwnServers[name] = []byte(declaration) }
		own("feed", `{"command":"feed-mcp","env":{"FEED_TOKEN":"planted-env-value","HOME":"planted-home-value"},`+
			`"args":["--api-key","planted-arg-value","--token=planted-flag-value","ghp_plantedplantedplanted123456",`+
			`"-H","Authorization: Bearer planted-header-arg","--db","postgres://me:planted-password@db.example.invalid/x",`+
			`"--password","planted-word","${NAME:-planted-defaultplanted123456}",`+
			`"--header=Authorization: Bearer planted-after-flag","--env=API_KEY=planted-assigned",`+
			`"Server=db;Password=planted-in-parts","-u","me:planted-user"]}`)
		own("web", `{"type":"http","url":"https://web.example.invalid/mcp?key=planted-query-value",`+
			`"headers":{"Authorization":"Bearer planted-header-value","X-Garden":"planted-plain-header"},`+
			`"oauth":{"clientId":"garden","client_secret":"planted-client-secret"},"note":"planted-unread"}`)
		own("lane", `{"type":"http","url":"https://me:planted-url-password@lane.example.invalid/`+
			`ghp_plantedplantedplanted654321/mcp"}`)
		own("walk", `{"type":"http","url":"https://walk.example.invalid/mcp"}`)
		own("helper", `{"type":"http","url":"https://help.example.invalid/mcp",`+
			`"headersHelper":"print-headers --token planted-helper-value"}`)
		c.Programs["dig"] = config.Program{Source: a.repo, Package: "tools@garden",
			Command: []string{"rows", "--token", "planted-program-value"}}
		c.Projects[0].Pinned.Hooks[0].Command = "sh close.sh --token planted-hook-value"
	})

	file, notes := exports(t)
	lacks(t, file, "planted", "secret_store", "profiles", "SCRIPT_KEY", "STORED", `"helper": {"type"`, a.home)
	lacks(t, notes, "planted")
	contains(t, file, `"env_names": [`, `"ZONE"`, `${FEED_TOKEN}`, `${VALUE_HOME}`, `${API_KEY}`, `Bearer ${AUTHORIZATION}`,
		`?key=${KEY}`, `"greeting": "hello"`, `"store": "~/garden"`, `"jq": "1.6"`, `"clientId": "garden"`)
	contains(t, notes, "env FEED_TOKEN is ${FEED_TOKEN}", "header Authorization is ${AUTHORIZATION}",
		"the client secret of the login is gone", "the key note", "Not in the file: your server helper",
		"Not in the file: the program dig", "the option key of trees@orchard")

	b, beds, notesB := second(t)
	output := imports(t, saved(t, file),
		step{pathQuestion, beds}, step{pathQuestion, notesB}, step{lastQuestion, "yes"})
	lacks(t, output, "planted", "beech server login web")
	contains(t, output,
		"beech secret set feed FEED_TOKEN", "beech secret set web AUTHORIZATION", "beech secret set web KEY",
		"beech option set 'trees@orchard' key", "beech option set 'trees@orchard' pin",
		"missing values of the rule garden: ZONE", "--env 'ZONE=<value>'", "--required '"+frostHook+"'",
		"beech server login walk", "missing runtime jq: beech runtime set jq <path> --minimum 1.6")
	got := settings(t, b.beech)
	if len(got.Rules[0].Env) != 0 || got.Options["trees@orchard"].Values["store"] != filepath.Join(b.home, "garden") {
		t.Errorf("%+v %+v", got.Rules[0], got.Options)
	}
}

// handmade is a file with one source that is not there.
func handmade(more string) string {
	return `{"version":1,"sources":{"garden":{"source":"/nowhere/garden","commits":[{"source":"/nowhere/garden",` +
		`"commit":"` + strings.Repeat("a", 40) + `"}],"digest":"` + strings.Repeat("b", 64) + `"}}` + more + `}`
}

func TestImportRefusesForms(t *testing.T) {
	c := newComputer(t)
	// The file of these cases passes without the added part, so each refusal is of that part.
	output, err := converse(t, []string{"import", saved(t, handmade(""))}, step{pathQuestion, ""})
	if err != nil || !strings.Contains(output, "Nothing to change") {
		t.Fatalf("%v: %s", err, output)
	}
	bound := `"grants":{"a@garden":{"source":"/elsewhere","git":true}}`
	for name, test := range map[string]struct{ content, why string }{
		"no object":         {`[]`, "not a JSON object"},
		"unknown key":       {handmade(`,"later":1`), "later"},
		"unknown inner key": {handmade(`,"roles":{"a":{"write":true,"root":true}}`), "root"},
		"unknown version":   {strings.Replace(handmade(""), `"version":1`, `"version":2`, 1), `"version" is 2`},
		"double key":        {handmade(`,"roles":{"a":{"write":true},"a":{"write":false}}`), "duplicate"},
		"double top key":    {handmade(`,"version":1`), "duplicate"},
		"bad reference":     {handmade(`,"rules":[{"name":"a","global":true,"packages":["tools"]}]`), "tools"},
		"value of env":      {handmade(`,"rules":[{"name":"a","global":true,"env":{"A":"1"}}]`), "env_names"},
		"name of a rule":    {handmade(`,"rules":[{"name":"a/b","global":true}]`), "a/b"},
		"name of a role":    {handmade(`,"roles":{"a/b":{"write":true}}`), "a/b"},
		"name of a server":  {handmade(`,"own_servers":{"../x":{"command":"x"}}`), "cannot be the name"},
		"path up":           {handmade(`,"rules":[{"name":"a","directory":"~/../other"}]`), `has ".."`},
		"relative path":     {handmade(`,"rules":[{"name":"a","directory":"beds"}]`), "not absolute"},
		"path of a grant":   {handmade(`,"grants":{"a@garden":{"source":"/nowhere/garden","read":["~/../x"]}}`), `".."`},
		"another source":    {handmade("," + bound), "has no marketplace"},
		"marks of nothing":  {handmade(`,"read_only":{"server/none":{"read_only":["a"]}}`), "has no server"},
		"server key":        {handmade(`,"own_servers":{"x":{"command":"x","unread":1}}`), "does not read"},
		"server":            {handmade(`,"own_servers":{"x":{"type":"http"}}`), `"url"`},
		"ref":               {strings.Replace(handmade(""), `"digest"`, `"ref":"-x","digest"`, 1), "not a valid ref"},
		"address":           {strings.Replace(handmade(""), `"source":"/nowhere/garden","commits"`, `"source":"-x","commits"`, 1), "address"},
		"commit":            {strings.Replace(handmade(""), strings.Repeat("a", 40), "main", 1), "not a commit"},
		"digest":            {strings.Replace(handmade(""), strings.Repeat("b", 64), "b", 1), "not a digest"},
		"too large":         {handmade("") + strings.Repeat(" ", 10<<20), "larger than 10 MB"},
	} {
		output, err := converse(t, []string{"import", saved(t, test.content)})
		if err == nil || !strings.Contains(output, test.why) {
			t.Errorf("%s: %v: %.600s", name, err, output)
		}
		lacks(t, output, pathQuestion, "Type yes")
	}
	if there(c.beech) {
		t.Error("a refused file changed something")
	}
	if output, err := plain(t, "yes\n", "import", saved(t, handmade(""))); err == nil ||
		!strings.Contains(output, "needs an interactive terminal") {
		t.Errorf("%v: %s", err, output)
	}
}

func TestImportNamesEachChangeByHand(t *testing.T) {
	a := newGarden(t)
	orchard := testrepo.New(t, testrepo.Market("orchard"))
	yes(t, "source", "add", orchard)
	file, _ := exports(t)
	var added transfer.Source
	first := edited(t, file, func(f *transfer.File) {
		added = f.Sources["orchard"]
		delete(f.Sources, "orchard")
	})
	b, beds, notes := second(t)
	imports(t, first, step{pathQuestion, beds}, step{pathQuestion, notes}, step{lastQuestion, "yes"})

	changed := edited(t, file, func(f *transfer.File) {
		f.Sources["orchard"] = added
		source := f.Sources["garden"]
		source.Follow = true
		f.Sources["garden"] = source
		f.Grants["seeds@garden"] = config.Grant{Source: a.repo, Network: config.Network{All: true}}
		f.OwnServers["compost"] = []byte(`{"command":"compost-mcp"}`)
		marks := f.ReadOnly["seeds@garden/server/almanac"]
		marks.ReadOnly = append(marks.ReadOnly, "prune")
		f.ReadOnly["seeds@garden/server/almanac"] = marks
		f.Roles["helper"] = config.Role{Packages: []string{"seeds@garden"}, Write: true}
		f.Rules[0].Required = nil
		f.Rules[0].Sandbox = nil
		f.Rules[0].Off = []string{frostHook}
	})
	before := b.files(t)
	take := step{whichOne, "file"}
	output, err := converse(t, []string{"import", changed},
		step{pathQuestion, beds}, step{pathQuestion, notes}, take, take, take, take, step{lastQuestion, "no"})
	if err == nil || !strings.Contains(output, "not approved") {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output,
		"The grant seeds@garden, new", "the network: they can send away",
		"The server compost, new", "It starts: compost-mcp",
		"Marketplace orchard", "Package a@orchard",
		"The marketplace garden is followed: each person who can push",
		"these tools of it: prune, when",
		"Wider than here: it may write",
		"Turns off: "+frostHook,
		"Removes the required hook: "+frostHook,
		"No longer in the sandbox: seeds@garden",
		"The rule garden requires the hook "+frostHook+" here, and the file does not: a yes removes it.")
	if b.files(t) != before {
		t.Error("a no changed a file")
	}

	// What stays as here is said to stay.
	keep := step{whichOne, "here"}
	output, _ = converse(t, []string{"import", changed},
		step{pathQuestion, beds}, step{pathQuestion, notes}, keep, keep, keep, keep, step{lastQuestion, "no"})
	contains(t, output, "here, and the file does not: it stays.")
	lacks(t, output, "is followed", "Wider than here", "Turns off")
}

func TestImportSaysInWordsWhatChangesForARequiredHook(t *testing.T) {
	a := newGarden(t)
	yes(t, "rule", "set", "garden", "--dir", a.beds, "--package", "seeds@garden", "--required", frostHook,
		"--required-program", frostHook+"=sh", "--required-explicit", frostHook, "--sandbox", "seeds@garden")
	file, _ := exports(t)
	b, beds, notes := second(t)
	other := folder(t, filepath.Join(b.home, "other"))
	imports(t, saved(t, file), step{pathQuestion, beds}, step{pathQuestion, notes}, step{lastQuestion, "yes"})

	shown := refusedRule(t, file, beds, notes)
	output := shown(func(r *config.Rule) {
		r.Directory = "~/elsewhere"
		r.Required[0].Events = []config.HookEvent{{Event: "PreToolUse", Matcher: "Write"}}
		r.Required[0].Programs, r.Required[0].Answer = nil, ""
	}, step{pathQuestion, other})
	required := "The required hook " + frostHook + " now has "
	contains(t, output,
		"The required hooks of this rule now guard ~/other, and not ~/work/beds.",
		required+"the events PreToolUse Write, and not PreToolUse Bash.",
		required+"the needed programs none, and not sh.",
		required+"the answer none, and not explicit.")

	// A change of something else of the rule says nothing of the required hook.
	output = shown(func(r *config.Rule) { r.Sandbox = []string{"*"} })
	lacks(t, output, "now guard", "now has")
}

// refusedRule imports the file with a changed first rule, answers no, and returns what the terminal showed. first are
// the questions that come before those of the two folders.
func refusedRule(t *testing.T, file, beds, notes string) func(func(*config.Rule), ...step) string {
	return func(change func(*config.Rule), first ...step) string {
		t.Helper()
		changed := edited(t, file, func(f *transfer.File) { change(&f.Rules[0].Rule) })
		steps := append(first, step{pathQuestion, beds}, step{pathQuestion, notes}, step{whichOne, "file"},
			step{lastQuestion, "no"})
		output, err := converse(t, []string{"import", changed}, steps...)
		if err == nil || !strings.Contains(output, "not approved") {
			t.Fatalf("%v: %s", err, output)
		}
		return output
	}
}

func TestImportConflicts(t *testing.T) {
	a := newGarden(t)
	file, _ := exports(t)
	content := testrepo.Read(t, filepath.Join(a.repo, "plugins/tools/skills/compost/SKILL.md"))
	testrepo.Write(t, a.repo, map[string]string{"plugins/tools/skills/compost/SKILL.md": content + "More.\n"})
	testrepo.Commit(t, a.repo)
	wanted := saved(t, file)

	for _, answer := range []string{"file", "here", "no"} {
		b, beds, notes := second(t)
		// Another content of the source, and a rule of the same name.
		yes(t, "source", "add", a.repo)
		configure(t, b.beech, func(c *config.Config) {
			c.Rules = []config.Rule{{Name: "garden", Global: true, Packages: []string{"tools@garden"}}}
		})
		active, before := sourceOf(t, "garden").Active, b.files(t)
		steps := []step{{pathQuestion, beds}, {pathQuestion, notes}, {whichOne, answer}, {whichOne, answer},
			{lastQuestion, "yes"}}
		output, err := converse(t, []string{"import", wanted}, steps...)
		contains(t, output, "Not the same here and in the file: the marketplace garden.", "  here: {", "  file: {")
		if answer == "no" {
			if err == nil || !strings.Contains(output, "not approved") || b.files(t) != before {
				t.Errorf("stop: %v: %s", err, output)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v: %s", answer, err, output)
		}
		contains(t, output, "Not the same here and in the file: the rule garden.")
		source, rule := sourceOf(t, "garden"), settings(t, b.beech).Rules[0]
		switch answer {
		case "file":
			if source.Active == active || source.Previous != active || rule.Global {
				t.Errorf("file: %+v %+v", source, rule)
			}
		case "here":
			if source.Active != active || !rule.Global {
				t.Errorf("here: %+v %+v", source, rule)
			}
		}
	}
}

func TestImportStopsAtOtherContent(t *testing.T) {
	newGarden(t)
	file, _ := exports(t)
	b, beds, notes := second(t)
	paths := []step{{pathQuestion, beds}, {pathQuestion, notes}}
	for why, change := range map[string]func(*transfer.Source){
		"another digest": func(s *transfer.Source) { s.Digest = strings.Repeat("0", 64) },
		"has no commit " + strings.Repeat("0", 40): func(s *transfer.Source) { s.Commits[0].Commit = strings.Repeat("0", 40) },
	} {
		changed := edited(t, file, func(f *transfer.File) {
			source := f.Sources["garden"]
			change(&source)
			f.Sources["garden"] = source
		})
		output, err := converse(t, []string{"import", changed}, paths...)
		if err == nil || !strings.Contains(output, "the marketplace garden: ") || !strings.Contains(output, why) {
			t.Errorf("%s: %v: %s", why, err, output)
		}
		lacks(t, output, "Type yes")
		if there(b.beech, "state.json") || there(b.beech, "config.json") {
			t.Errorf("%s: something changed", why)
		}
	}
}

func TestImportReadsTheCommitsOfOtherRepositories(t *testing.T) {
	newComputer(t)
	far := testrepo.New(t, map[string]string{"skills/climb/SKILL.md": skill("description: climb", "First.")})
	market := testrepo.New(t, map[string]string{".claude-plugin/marketplace.json": `{"name":"m","plugins":[` +
		`{"name":"far","source":{"source":"url","url":"` + far + `"}}]}`})
	yes(t, "source", "add", market)
	file, _ := exports(t)
	exported := testrepo.Git(t, far, "", "rev-parse", "HEAD")
	testrepo.Write(t, far, map[string]string{"skills/climb/SKILL.md": skill("description: climb", "Second.")})
	testrepo.Commit(t, far)
	digest := sourceOf(t, "m").Active

	newComputer(t)
	imports(t, saved(t, file), step{lastQuestion, "yes"})
	snapshot, err := opened(t).Load("m")
	if err != nil || snapshot.Revision("far") != exported || snapshot.ID != digest {
		t.Errorf("%v: %s, want %s", err, snapshot.Revision("far"), exported)
	}
	// The snapshot says what the entry says, and not that it pins the commit.
	if origin := snapshot.Marketplace.Packages[0].Origin; origin.SHA != "" {
		t.Errorf("pinned: %+v", origin)
	}

	// A commit that is gone stops the import.
	remove(t, filepath.Join(far, ".git"))
	testrepo.Write(t, far, map[string]string{"skills/climb/SKILL.md": skill("description: climb", "Third.")})
	testrepo.Commit(t, far)
	c := newComputer(t)
	output, err := converse(t, []string{"import", saved(t, file)})
	if err == nil || !strings.Contains(output, "the marketplace m: ") || !strings.Contains(output, exported) ||
		there(c.beech, "state.json") {
		t.Errorf("%v: %s", err, output)
	}
}

func TestAFailedImportChangesNothing(t *testing.T) {
	newGarden(t)
	orchard := testrepo.New(t, testrepo.Market("orchard"))
	yes(t, "source", "add", orchard)
	file, _ := exports(t)
	wanted := saved(t, file)

	for _, had := range []bool{false, true} {
		b, beds, notes := second(t)
		if had {
			yes(t, "source", "add", orchard)
			yes(t, "rule", "set", "old", "--global")
		}
		// The links of the runtimes are written last, and cannot be made where a file is.
		testrepo.Write(t, b.beech, map[string]string{"runtimes": "in the way"})
		before := b.files(t)
		output, err := converse(t, []string{"import", wanted},
			step{pathQuestion, beds}, step{pathQuestion, notes}, step{lastQuestion, "yes"})
		if err == nil || !strings.Contains(output, "runtimes") {
			t.Fatalf("%v: %s", err, output)
		}
		if got := b.files(t); got != before {
			t.Errorf("had %v: changed:\n%s\nbefore:\n%s", had, got, before)
		}
		// Without the file in the way, the same import works.
		remove(t, filepath.Join(b.beech, "runtimes"))
		imports(t, wanted, step{pathQuestion, beds}, step{pathQuestion, notes}, step{lastQuestion, "yes"})
	}
}

func TestImportRefusesAChangeSinceThePreview(t *testing.T) {
	newGarden(t)
	orchard := testrepo.New(t, testrepo.Market("orchard"))
	file, _ := exports(t)
	wanted := saved(t, file)
	for name, change := range map[string]func(computer){
		"config": func(b computer) { testrepo.Write(t, b.beech, map[string]string{"config.json": `{"version":1}`}) },
		"source": func(computer) { yes(t, "source", "add", orchard) },
	} {
		b, beds, notes := second(t)
		talk := startTalk(t, "import", wanted)
		for _, s := range []step{{pathQuestion, beds}, {pathQuestion, notes}} {
			talk.await(s.question)
			talk.send(s.answer + "\n")
		}
		if !talk.await(lastQuestion) {
			t.Fatal(talk.shown.String())
		}
		change(b)
		before := b.files(t)
		talk.send("yes\n")
		output, err := talk.end()
		if err == nil || !strings.Contains(output, "changed while you answered") || b.files(t) != before {
			t.Errorf("%s: %v: %s", name, err, output)
		}
	}
}

func TestImportEscapesText(t *testing.T) {
	newGarden(t)
	file, _ := exports(t)
	hostile := edited(t, file, func(f *transfer.File) {
		program := f.Programs["rows"]
		program.Description = "clear\x1b[2J \u009b31m \u202eturned\nType yes"
		f.Programs["rows"] = program
		f.OwnServers["weather"] = []byte(`{"command":"weather\u001b[2J","args":["\u202ex"]}`)
	})
	b, beds, notes := second(t)
	output, err := converse(t, []string{"import", hostile},
		step{pathQuestion, beds}, step{pathQuestion, notes}, step{lastQuestion, "no"})
	if err == nil || controls(output) != "" {
		t.Errorf("%v: %q", err, output)
	}
	contains(t, output, `\x1b[2J`, `\u202e`)
	if there(b.beech, "config.json") {
		t.Error("a no changed something")
	}
}

func TestExportAsksBeforeItReplaces(t *testing.T) {
	newComputer(t)
	out := saved(t, "keep me")
	if output, err := plain(t, "yes\n", "export", out); err == nil || testrepo.Read(t, out) != "keep me" {
		t.Errorf("%v: %s", err, output)
	}
	if output, err := inTerminal(t, "no\n", "export", out); err == nil || testrepo.Read(t, out) != "keep me" {
		t.Errorf("%v: %s", err, output)
	}
	yes(t, "export", out)
	if got := testrepo.Read(t, out); !strings.Contains(got, `"version": 1`) {
		t.Errorf("%s", got)
	}
}

// A local source can be at another path on the second computer, and only the chosen packages are read.
func TestImportTakesASourceFromAnotherPathWithItsChosenPackages(t *testing.T) {
	a := newComputer(t)
	far := testrepo.New(t, map[string]string{"skills/climb/SKILL.md": skill("description: climb", "Text.")})
	entry := func(name string) string {
		return `{"name":"` + name + `","source":{"source":"url","url":"` + far + `"}}`
	}
	market := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"m","plugins":[` + entry("wanted") + `,` + entry("other") + `]}`,
	})
	first := filepath.Join(a.home, "market")
	testrepo.Git(t, a.home, "", "clone", "--quiet", market, first)
	yes(t, "source", "add", first, "--package", "wanted")
	yes(t, "grant", "set", "wanted@m", "--network", "all")
	file, _ := exports(t)
	contains(t, file, `"source": "~/market"`, `"chosen": [`)

	b := newComputer(t)
	second := filepath.Join(b.home, "elsewhere")
	testrepo.Git(t, b.home, "", "clone", "--quiet", market, second)
	second = resolved(t, second)
	output := imports(t, saved(t, file), step{pathQuestion, second}, step{lastQuestion, "yes"})
	contains(t, output, "~/market is not on this computer")
	lacks(t, output, "Package other@m, version")
	source, grant := sourceOf(t, "m"), settings(t, b.beech).Grants["wanted@m"]
	if source.Address != grant.Source || !strings.HasSuffix(source.Address, "/elsewhere") ||
		!slices.Equal(source.Chosen, []string{"wanted"}) {
		t.Errorf("%+v %+v", source, grant)
	}
}

// A mirrored home, and the sandbox and the grant of a project, go to the second computer with its paths.
func TestImportTakesMirroredHomesAndTheSandboxOfAProject(t *testing.T) {
	a := newGarden(t)
	yes(t, "rule", "set", "garden", "--dir", a.beds, "--package", "seeds@garden", "--required", frostHook,
		"--mirror-home", "seeds@garden=locks")
	yes(t, "project", "set", a.beds, "--hooks", "on", "--mirror-home=locks", "--sandbox", "--read", a.notes,
		"--write", "./out")
	file, _ := exports(t)
	lacks(t, file, a.home)
	contains(t, file, `"sandbox": true`, `"~/garden/notes"`, `"./out"`, `"locks"`)
	contains(t, imports(t, saved(t, file)), "Nothing to change")

	b, beds, notes := second(t)
	output := imports(t, saved(t, file), step{pathQuestion, beds}, step{pathQuestion, notes}, step{lastQuestion, "yes"})
	contains(t, output, "the grant of the project hooks of ~/garden/beds", "Beech runs these hooks in its sandbox",
		"In the sandbox", "read ~/work/notes", "Mirrored home: these hooks", "Mirrored home: the programs of seeds@garden")
	got := settings(t, b.beech)
	project := got.Projects[0]
	if !project.Sandbox || project.Grant == nil || project.Home == nil ||
		!slices.Equal(project.Grant.Read, []string{"~/work/notes"}) ||
		!slices.Equal(project.Grant.Write, []string{"./out"}) || !slices.Equal(project.Home.Link, []string{"locks"}) ||
		!slices.Equal(got.Rules[0].Home["seeds@garden"].Link, []string{"locks"}) {
		t.Errorf("%+v %+v %+v", project, project.Grant, got.Rules)
	}
	contains(t, imports(t, saved(t, file), step{pathQuestion, beds}, step{pathQuestion, notes}), "Nothing to change")

	// Another grant here is a conflict.
	yes(t, "project", "set", beds, "--hooks", "on", "--sandbox")
	output, err := converse(t, []string{"import", saved(t, file)}, step{pathQuestion, beds}, step{pathQuestion, notes},
		step{whichOne, "here"}, step{lastQuestion, "yes"})
	contains(t, output, "Not the same here and in the file: the project hooks of ~/work/beds")
	if kept := settings(t, b.beech).Projects[0]; kept.Grant != nil {
		t.Errorf("%v: %+v: %s", err, kept.Grant, output)
	}

	// A path that is left out goes from the grant, and one that cannot be granted stops the import.
	c, bedsC, _ := second(t)
	output = imports(t, saved(t, file), step{pathQuestion, bedsC}, step{pathQuestion, ""}, step{lastQuestion, "yes"})
	contains(t, output, "Left out: the path ~/garden/notes of the grant of the project hooks of ~/garden/beds")
	if left := settings(t, c.beech).Projects[0].Grant; len(left.Read) > 0 {
		t.Errorf("%+v", left)
	}
	d, bedsD, notesD := second(t)
	wide := edited(t, file, func(f *transfer.File) { f.Projects[0].Grant.Read = []string{"~/"} })
	before := d.files(t)
	output, err = converse(t, []string{"import", wide}, step{pathQuestion, bedsD}, step{pathQuestion, notesD})
	if err == nil || !strings.Contains(output, "cannot be granted") || d.files(t) != before {
		t.Errorf("%v: %s", err, output)
	}
}
