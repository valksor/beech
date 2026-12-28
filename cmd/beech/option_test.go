package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/testrepo"
)

const secretOption = "s3cret-garden-token"

// optionMarket is a package with options that a skill, a server, two hooks and a program use.
func optionMarket(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	testrepo.Write(t, repo, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"beds","source":"./beds"}]}`,
		"beds/.claude-plugin/plugin.json": `{"name":"beds","userConfig":{
			"zone":{"type":"string","title":"Zone","description":"Where the bed is","required":true},
			"region":{"type":"string","default":"north"},
			"count":{"type":"number"},
			"token":{"type":"string","sensitive":true,"required":true}}}`,
		"beds/skills/plan/SKILL.md": "---\ndescription: plans\n---\nZone ${user_config.zone}, region " +
			"${user_config.region}, count [${user_config.count}], token ${user_config.token}, other ${user_config.other}.\n",
		"beds/skills/plain/SKILL.md": "---\ndescription: needs nothing\n---\nText.\n",
		"beds/.mcp.json": `{"mcpServers":{"probe":{"command":"${CLAUDE_PLUGIN_ROOT}/record.sh",` +
			`"args":["server","${user_config.zone}","${user_config.token}"]},` +
			// Nothing listens on port 1, so only the helper runs.
			`"web":{"type":"http","url":"http://127.0.0.1:1/mcp","headersHelper":"echo \"helper [$CLAUDE_PLUGIN_OPTION_ZONE]` +
			` [$CLAUDE_PLUGIN_OPTION_TOKEN]\" >> \"$HOME/seen\"; printf '{}'"}}}`,
		"beds/hooks/hooks.json": `{"hooks":{
			"PreToolUse":[{"hooks":[{"type":"command","command":"${CLAUDE_PLUGIN_ROOT}/record.sh",
				"args":["hook","${user_config.zone}","${user_config.token}"]}]}],
			"PostToolUse":[{"hooks":[{"type":"command","command":"echo ${user_config.zone}"}]}]}}`,
		"beds/record.sh": "#!/bin/sh\n" + `echo "$1 [$2] [$3] [$CLAUDE_PLUGIN_OPTION_ZONE] [$CLAUDE_PLUGIN_OPTION_REGION] ` +
			`[$CLAUDE_PLUGIN_OPTION_TOKEN] [${CLAUDE_PLUGIN_OPTION_COUNT-unset}]" >> "$HOME/seen"` + "\n",
	})
	if err := os.Chmod(filepath.Join(repo, "beds", "record.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	testrepo.Commit(t, repo)
	return repo
}

// entered answers the question of "option set" with a value.
func entered(t *testing.T, key, value string) (string, error) {
	t.Helper()
	talk := startTalk(t, "option", "set", "beds", key)
	if talk.await("Value") && talk.await(": ") {
		talk.send(value + "\n")
	}
	return talk.end()
}

func TestOptions(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	dir := testrepo.Dir(t)
	repo := optionMarket(t)
	testrepo.Write(t, beech, map[string]string{"config.json": fmt.Sprintf(`{"version":1,"secret_store":"file",`+
		`"rules":[{"name":"beds","directory":%q,"packages":["beds@garden"],`+
		`"required":[{"hook":"beds@garden/hook/PreToolUse:record.sh","events":[{"event":"PreToolUse"}]}]}]}`, dir)})
	t.Chdir(dir)
	seen := filepath.Join(os.Getenv("HOME"), "seen")
	output := yes(t, "source", "add", repo)
	contains(t, output, "option zone (string, required): Zone: Where the bed is", "option region (string, default north)",
		"option token (string, required, sensitive)", `"${user_config.*}" in a command of a shell is not supported`,
		"it needs the option zone, which has no value: run: beech option set beds@garden zone",
		"it needs the option token")
	lacks(t, output, "not supported: user-config")

	shown := func(args ...string) string {
		t.Helper()
		output, err := plain(t, "", args...)
		if err != nil {
			t.Fatalf("%v: %v: %s", args, err, output)
		}
		return output
	}
	fire := func() string {
		t.Helper()
		run := command(t, "hook", "claude-code")
		run.Stdin = strings.NewReader(hookEvent(dir))
		output, err := run.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, output)
		}
		return string(output)
	}

	// Without the required values, what needs them is off, and the required hook blocks.
	contains(t, shown("show"), "beds:plain", "beech option set beds@garden zone")
	contains(t, fire(), `"permissionDecision":"deny"`)
	if got := testrepo.Read(t, seen); got != "" {
		t.Errorf("a hook ran: %q", got)
	}
	contains(t, shown("option", "list"), "beds@garden zone: missing: run: beech option set beds@garden zone",
		"beds@garden region: default, value north", "beds@garden count: not set",
		"beds@garden token: missing (sensitive)")

	for key, value := range map[string]string{"count": "many", "zone": "", "nothing": "x"} {
		if output, err := entered(t, key, value); err == nil {
			t.Errorf("%s=%q: %s", key, value, output)
		}
	}
	for key, value := range map[string]string{"zone": "shade", "count": "3", "token": secretOption} {
		output, err := entered(t, key, value)
		if err != nil {
			t.Fatalf("%s: %v: %s", key, err, output)
		}
		if key == "token" {
			lacks(t, output, secretOption)
		}
	}
	if strings.Contains(testrepo.Read(t, filepath.Join(beech, "config.json")), secretOption) {
		t.Error("the sensitive value is in config.json")
	}
	list := shown("option", "list", "--json")
	contains(t, list, `"value": "shade"`, `"state": "set"`)
	for name, text := range map[string]string{
		"option list": list, "show": shown("show", "--json"), "source show": shown("source", "show", "garden", "--json"),
		"secret list": shown("secret", "list"),
	} {
		if strings.Contains(text, secretOption) {
			t.Errorf("the sensitive value is in %s: %s", name, text)
		}
	}

	if got := fire(); strings.Contains(got, "deny") {
		t.Errorf("%s", got)
	}
	values := "[shade] [north] [" + secretOption + "] [3]"
	contains(t, testrepo.Read(t, seen), "hook [shade] ["+secretOption+"] "+values)
	pkg, err := catalog.Resolve(catalog.Caller{Dir: dir, Role: scope.DefaultRole}).Package("beds@garden")
	if err != nil {
		t.Fatal(err)
	}
	if _, stderr, err := beechIn(t, dir, "run", "beds", "--", filepath.Join(pkg.Root, "record.sh"), "script"); err != nil {
		t.Fatalf("%v: %s", err, stderr)
	}
	contains(t, testrepo.Read(t, seen), "script [] [] "+values)
	// The program is not an MCP server, so the check fails after it ran.
	output, err = plain(t, "", "server", "check", "beds:probe")
	if err == nil {
		t.Errorf("%s", output)
	}
	lacks(t, output, secretOption)
	contains(t, testrepo.Read(t, seen), "server [shade] ["+secretOption+"] "+values)
	output, err = plain(t, "", "server", "check", "beds:web")
	if err == nil {
		t.Errorf("%s", output)
	}
	lacks(t, output, secretOption)
	contains(t, testrepo.Read(t, seen), "helper [shade] ["+secretOption+"]")

	// A value of the store of the programs is not an option, and is not removed as one.
	if output, err := inTerminal(t, "yes\n", "secret", "remove", "beds", "--scripts", "token"); err == nil {
		t.Errorf("%s", output)
	}
	output = yes(t, "option", "remove", "beds", "count")
	contains(t, output, "Removed the value of the option count.")

	output = yes(t, "package", "remove", "beds@garden")
	contains(t, output, "the option values of beds@garden", "stored value token for beds, option")
	contains(t, shown("option", "list"), "beds@garden zone: missing", "beds@garden token: missing")
	stored := testrepo.Read(t, filepath.Join(beech, "config.json")) +
		testrepo.Read(t, filepath.Join(beech, "credentials.json"))
	lacks(t, stored, "shade", secretOption)
}

func TestOptionsOfAnotherSourceWithTheSameName(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"secret_store":"file"}`})
	install(t, optionMarket(t))
	for key, value := range map[string]string{"zone": "shade", "token": secretOption} {
		if output, err := entered(t, key, value); err != nil {
			t.Fatalf("%v: %s", err, output)
		}
	}
	// The values stay as they were written, as after a source that was removed by hand.
	kept := testrepo.Read(t, filepath.Join(beech, "config.json"))
	credentials := testrepo.Read(t, filepath.Join(beech, "credentials.json"))
	output := yes(t, "source", "remove", "garden")
	contains(t, output, "the option values of beds@garden", "stored value token for beds, option")
	lacks(t, testrepo.Read(t, filepath.Join(beech, "config.json"))+
		testrepo.Read(t, filepath.Join(beech, "credentials.json")), "shade", secretOption)

	testrepo.Write(t, beech, map[string]string{"config.json": kept, "credentials.json": credentials})
	install(t, optionMarket(t))
	list, err := plain(t, "", "option", "list")
	if err != nil {
		t.Fatalf("%v: %s", err, list)
	}
	contains(t, list, "beds@garden zone: missing", "beds@garden token: missing", "beds@garden zone: not used")
	lacks(t, list, "value shade")
}

func TestOptionWithSeveralValues(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	dir := testrepo.Dir(t)
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"beds","source":"./beds"}]}`,
		"beds/.claude-plugin/plugin.json": `{"name":"beds","userConfig":{` +
			`"zones":{"type":"string","multiple":true,"required":true},"tone":{"type":"string","options":["warm","cold"]},` +
			`"count":{"type":"number","min":1,"max":3}}}`,
		"beds/skills/plan/SKILL.md": skill("description: plans", "Zones [${user_config.zones}]."),
	})
	testrepo.Write(t, beech, map[string]string{"config.json": fmt.Sprintf(`{"version":1,"rules":[{"name":"beds",`+
		`"directory":%q,"packages":["beds@garden"]}]}`, dir)})
	t.Chdir(dir)
	contains(t, yes(t, "source", "add", repo), "option zones (string, required, several values)",
		"option tone (string, one of: warm, cold)", "option count (number, at least 1, at most 3)")
	for key, value := range map[string]string{"zones": ",", "tone": "hot", "count": "4"} {
		if output, err := entered(t, key, value); err == nil {
			t.Errorf("%s must be refused: %s", key, output)
		}
	}
	output, err := entered(t, "zones", "north, south")
	if err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "Write a comma between the values, or a JSON array if a value has a comma.")
	if output, err = plain(t, "", "load", "beds:plan"); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	contains(t, output, "Zones [north,south].")
}
