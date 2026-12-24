package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/testrepo"
)

// isolate is testrepo.Isolate, also without the values of the shell that connect reads.
func isolate(t *testing.T) (beech, home string) {
	t.Helper()
	beech = testrepo.Isolate(t)
	noRole(t)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if err := os.Unsetenv("CLAUDE_CONFIG_DIR"); err != nil {
		t.Fatal(err)
	}
	return beech, os.Getenv("HOME")
}

func folder(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func profileID(client, dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return client + "-" + hex.EncodeToString(sum[:])[:8]
}

// between returns the part of the output from the first start up to the next end.
func between(t *testing.T, output, start, end string) string {
	t.Helper()
	from := strings.Index(output, start)
	if from < 0 {
		t.Fatalf("no %q:\n%s", start, output)
	}
	length := strings.Index(output[from:], end)
	if length < 0 {
		t.Fatalf("no %q after %q:\n%s", end, start, output)
	}
	return output[from : from+length+len(end)]
}

type printedEntry struct {
	Command string            `json:"command" toml:"command"`
	Args    []string          `json:"args" toml:"args"`
	EnvVars []string          `json:"env_vars" toml:"env_vars"`
	Env     map[string]string `json:"env" toml:"env"`
}

func printedClaude(t *testing.T, output string) (printedEntry, string) {
	t.Helper()
	text := between(t, output, "\n{\n", "\n}\n")
	var document struct {
		Servers map[string]printedEntry `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(text), &document, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("%v:\n%s", err, text)
	}
	if len(document.Servers) != 1 {
		t.Fatalf("one entry:\n%s", text)
	}
	return document.Servers["beech"], text
}

func printedCodex(t *testing.T, output string) (printedEntry, string) {
	t.Helper()
	text := between(t, output, "[mcp_servers.beech]\n", "\n\n")
	var document struct {
		Servers map[string]printedEntry `toml:"mcp_servers"`
	}
	read, err := toml.Decode(text, &document)
	if err != nil || len(read.Undecoded()) > 0 || len(document.Servers) != 1 {
		t.Fatalf("%v %v:\n%s", err, read.Undecoded(), text)
	}
	return document.Servers["beech"], text
}

// runPrinted runs a printed command with a fake claude, and returns CLAUDE_CONFIG_DIR and the arguments it got.
func runPrinted(t *testing.T, output string) (folder string, args []string) {
	t.Helper()
	command := strings.TrimSuffix(between(t, output, "Run this command:\n", "\nIf the profile"), "\nIf the profile")
	command = strings.TrimSpace(strings.TrimPrefix(command, "Run this command:\n"))
	dir := t.TempDir()
	testrepo.Write(t, dir, map[string]string{
		"claude": "#!/bin/sh\nprintf '%s\\0' \"${CLAUDE_CONFIG_DIR-unset}\" \"$@\" > \"$GOT\"\n",
		"script": command + "\n",
	})
	if err := os.Chmod(filepath.Join(dir, "claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	run := exec.Command("/bin/sh", filepath.Join(dir, "script"))
	run.Env = append(os.Environ(), "PATH="+dir+":/usr/bin:/bin", "GOT="+filepath.Join(dir, "got"))
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s: %s", err, out, command)
	}
	words := strings.Split(strings.TrimSuffix(testrepo.Read(t, filepath.Join(dir, "got")), "\x00"), "\x00")
	return words[0], words[1:]
}

func TestConnectPrintsTheEntry(t *testing.T) {
	for _, test := range []struct {
		name, client, folder string // no folder is the default profile
		role                 string
		runTool, beechHome   bool
		direct               bool
		odd                  bool // BEECH_HOME, the profile and the program have a space and a quote
	}{
		{name: "claude default", client: "claude-code"},
		{name: "claude other, role and tool", client: "claude-code", folder: "work", role: "limited", runTool: true},
		{name: "claude home", client: "claude-code", role: "default", beechHome: true},
		{name: "claude direct tools", client: "claude-code", role: "limited", runTool: true, direct: true},
		{name: "claude odd paths", client: "claude-code", folder: "it's a \"work\" $HOME", beechHome: true, odd: true},
		{name: "codex default", client: "codex"},
		{name: "codex other, role and tool", client: "codex", folder: "work", role: "limited", runTool: true},
		{name: "codex home", client: "codex", beechHome: true},
		{name: "codex direct tools", client: "codex", direct: true},
		{name: "codex odd paths", client: "codex", folder: "it's a \"work\" \\ $HOME", beechHome: true, odd: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			beech, home := isolate(t)
			program := filepath.Clean(command(t).Path)
			if test.odd {
				data, err := os.ReadFile(program)
				if err != nil {
					t.Fatal(err)
				}
				program = filepath.Join(folder(t, filepath.Join(testrepo.Dir(t), "o'dd \"bin\" dir")), "beech")
				if err := os.WriteFile(program, data, 0o700); err != nil {
					t.Fatal(err)
				}
				beech = filepath.Join(home, "be'e ch")
				t.Setenv("BEECH_HOME", beech)
			}
			if !test.beechHome {
				if err := os.Unsetenv("BEECH_HOME"); err != nil {
					t.Fatal(err)
				}
				beech = filepath.Join(home, ".beech")
			}
			testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"roles":{"limited":{}}}`})

			args := []string{"connect", test.client}
			dir := filepath.Join(home, map[string]string{"claude-code": ".claude", "codex": ".codex"}[test.client])
			if test.folder != "" {
				dir = filepath.Join(home, test.folder)
				args = append(args, "--profile", dir)
			}
			folder(t, dir)
			id := profileID(test.client, dir)
			want := printedEntry{Command: program, Args: []string{"mcp", "--profile", id}}
			if test.role != "" {
				args = append(args, "--role", test.role)
				want.Args = append(want.Args, "--role", test.role)
			}
			if test.runTool {
				args = append(args, "--run-tool")
				want.Args = append(want.Args, "--run-tool")
			}
			if test.direct {
				args = append(args, "--tools", "direct")
				want.Args = append(want.Args, "--tools", "direct")
			} else {
				// The default form is in no entry, also when it is named.
				args = append(args, "--tools=search")
			}
			if test.beechHome {
				want.Env = map[string]string{"BEECH_HOME": beech}
			}

			run := command(t, args...)
			run.Path, run.Args[0] = program, program
			// The test has no terminal, so the entry is printed and nothing is remembered.
			printed, err := run.CombinedOutput()
			output := string(printed)
			if err == nil || !strings.Contains(output, "needs an interactive terminal") {
				t.Fatalf("%v: %s", err, output)
			}
			if got := testrepo.Read(t, filepath.Join(beech, "config.json")); strings.Contains(got, "profiles") {
				t.Errorf("remembered: %s", got)
			}
			if says := strings.Contains(output, "a role from BEECH_ROLE of the host is used"); says != (test.role == "") {
				t.Errorf("the role sentence: %v:\n%s", says, output)
			}

			var got printedEntry
			file := filepath.Join(dir, "config.toml")
			if test.client == "codex" {
				got, _ = printedCodex(t, output)
				if want.EnvVars = []string{"BEECH_SESSION"}; test.role == "" {
					want.EnvVars = []string{"BEECH_ROLE", "BEECH_SESSION"}
				}
				if strings.Contains(output, "Run this command") {
					t.Errorf("codex has no command:\n%s", output)
				}
			} else {
				got, _ = printedClaude(t, output)
				file = filepath.Join(dir, ".claude.json")
				claudeFolder := dir
				if test.folder == "" {
					file, claudeFolder = filepath.Join(home, ".claude.json"), "unset"
				}
				gotFolder, words := runPrinted(t, output)
				wantWords := []string{"mcp", "add"}
				if test.beechHome {
					wantWords = append(wantWords, "--env", "BEECH_HOME="+beech)
				}
				wantWords = append(append(wantWords, "--scope", "user", "beech", "--", program), want.Args...)
				if gotFolder != claudeFolder || !slices.Equal(words, wantWords) {
					t.Errorf("%q %q, want %q %q", gotFolder, words, claudeFolder, wantWords)
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%+v, want %+v", got, want)
			}
			if !strings.Contains(output, "Add the entry to "+escape(file)+".") {
				t.Errorf("no target %s:\n%s", file, output)
			}
		})
	}
}

func TestConnectWarnsOfClaudeConfigDir(t *testing.T) {
	_, home := isolate(t)
	other := folder(t, filepath.Join(home, "work"))
	folder(t, filepath.Join(home, ".claude"))
	const warning = "Your shell has CLAUDE_CONFIG_DIR"
	for _, test := range []struct {
		set  bool
		args []string
		want bool
	}{
		{true, []string{"connect", "claude-code"}, true},
		{false, []string{"connect", "claude-code"}, false},
		{true, []string{"connect", "claude-code", "--profile", other}, false},
	} {
		if test.set {
			t.Setenv("CLAUDE_CONFIG_DIR", other)
		} else if err := os.Unsetenv("CLAUDE_CONFIG_DIR"); err != nil {
			t.Fatal(err)
		}
		output, _ := plain(t, "", test.args...)
		if strings.Contains(output, warning) != test.want {
			t.Errorf("%v %v:\n%s", test.set, test.args, output)
		}
	}
}

func TestConnectRefuses(t *testing.T) {
	beech, home := isolate(t)
	dir := folder(t, filepath.Join(home, "work"))
	testrepo.Write(t, home, map[string]string{"file": ""})
	folder(t, filepath.Join(home, ".claude"))
	const roles = `{"version":1,"roles":{"limited":{}}}`
	testrepo.Write(t, beech, map[string]string{"config.json": roles})
	for _, args := range [][]string{
		{"connect"}, {"connect", "other", "--profile", dir}, {"connect", "claude-code", "codex"},
		{"connect", "claude-code", "--profile", filepath.Join(home, "absent")},
		{"connect", "claude-code", "--profile", filepath.Join(home, "file")},
		{"connect", "codex"}, // the default folder does not exist
		{"connect", "claude-code", "--profile", ""}, {"connect", "claude-code", "--profile="},
		{"connect", "claude-code", "--role", ""}, {"connect", "claude-code", "--role", "other"},
		{"connect", "claude-code", "--mcp-from-host", "--role", "limited"},
		{"connect", "claude-code", "--mcp-from-host", "--role", "default"},
		{"connect", "claude-code", "--mcp-from-host", "--run-tool"},
		{"connect", "claude-code", "--mcp-from-host", "--tools", "direct"},
		{"connect", "claude-code", "--tools", "other"}, {"connect", "claude-code", "--tools", ""},
		{"mcp", "--tools", "other"}, {"mcp", "--tools"},
		{"disconnect"}, {"disconnect", "other"}, {"disconnect", "claude-code", "--profile", ""},
		{"disconnect", "claude-code", "--role", "limited"},
	} {
		output, err := inTerminal(t, "yes\n", args...)
		if err == nil || strings.Contains(output, "Type yes") || strings.Contains(output, "mcpServers") ||
			strings.Contains(output, "[mcp_servers") {
			t.Errorf("%q: %v: %s", args, err, output)
		}
	}
	// A relative BEECH_HOME would put another store into the entry.
	t.Setenv("BEECH_HOME", "relative")
	output, err := plain(t, "", "connect", "claude-code")
	if err == nil || strings.Contains(output, "mcpServers") {
		t.Errorf("%v: %s", err, output)
	}
	if got := testrepo.Read(t, filepath.Join(beech, "config.json")); got != roles {
		t.Errorf("changed: %s", got)
	}
}

func TestConnectAndDisconnect(t *testing.T) {
	beech, home := isolate(t)
	one := folder(t, filepath.Join(home, "one"))
	two := folder(t, filepath.Join(home, "two"))
	file := filepath.Join(beech, "config.json")

	output, err := inTerminal(t, "no\n", "connect", "codex", "--profile", one)
	if err == nil || !strings.Contains(output, "[mcp_servers.beech]") || !strings.Contains(output, "not approved") {
		t.Fatalf("%v: %s", err, output)
	}
	if got := testrepo.Read(t, file); got != "" {
		t.Fatalf("remembered: %s", got)
	}

	add := func(args ...string) string {
		t.Helper()
		output, err := inTerminal(t, "yes\n", append([]string{"connect"}, args...)...)
		if err != nil {
			t.Fatalf("%v: %v: %s", args, err, output)
		}
		return output
	}
	// A relative folder and a slash at the end name the same profile.
	add("codex", "--profile", one+string(filepath.Separator))
	add("claude-code", "--profile", one)
	add("codex", "--profile", two)
	want := []config.Profile{
		{Client: "codex", Directory: one}, {Client: "claude-code", Directory: one}, {Client: "codex", Directory: two},
	}
	if got := settings(t, beech).Profiles; !slices.Equal(got, want) {
		t.Fatalf("%+v", got)
	}
	ids := map[string]bool{}
	for _, profile := range want {
		ids[profile.ID()] = true
		if profile.ID() != profileID(profile.Client, profile.Directory) {
			t.Errorf("%s of %+v", profile.ID(), profile)
		}
	}
	if len(ids) != 3 {
		t.Errorf("%v", ids)
	}

	// The second time replaces only this profile, and shows the old form.
	output = add("codex", "--profile", one, "--run-tool")
	if !strings.Contains(output, fmt.Sprintf(`old: {"client":"codex","directory":%q}`, one)) {
		t.Errorf("%s", output)
	}
	want[0].RunTool = true
	if got := settings(t, beech).Profiles; !slices.Equal(got, want) {
		t.Fatalf("%+v", got)
	}

	before := testrepo.Read(t, file)
	output, err = inTerminal(t, "yes\n", "disconnect", "codex")
	if err == nil || !strings.Contains(output, "is remembered") || testrepo.Read(t, file) != before {
		t.Errorf("an unknown profile: %v: %s", err, output)
	}
	output, err = plain(t, "yes\n", "disconnect", "codex", "--profile", one)
	if err == nil || !strings.Contains(output, "needs an interactive terminal") || testrepo.Read(t, file) != before {
		t.Errorf("%v: %s", err, output)
	}
	output, err = inTerminal(t, "no\n", "disconnect", "codex", "--profile", one)
	if err == nil || strings.Contains(output, "Delete the table") || testrepo.Read(t, file) != before {
		t.Errorf("%v: %s", err, output)
	}

	// The folder of a client can be gone when its profile is forgotten.
	if err := os.Remove(two); err != nil {
		t.Fatal(err)
	}
	output, err = inTerminal(t, "yes\n", "disconnect", "codex", "--profile", two)
	if err != nil || !strings.Contains(output, `Now remove the entry "beech" from `+filepath.Join(two, "config.toml")) ||
		!strings.Contains(output, "Delete the table [mcp_servers.beech]") {
		t.Errorf("%v: %s", err, output)
	}
	output, err = inTerminal(t, "yes\n", "disconnect", "claude-code", "--profile", one)
	if err != nil || !strings.Contains(output, "from "+filepath.Join(one, ".claude.json")) ||
		!strings.Contains(output, "CLAUDE_CONFIG_DIR="+one+" claude mcp remove --scope user beech") {
		t.Errorf("%v: %s", err, output)
	}
	if got := settings(t, beech).Profiles; !slices.Equal(got, want[:1]) {
		t.Fatalf("%+v", got)
	}

	// The same path gets the same ID again.
	output = add("claude-code", "--profile", one)
	if !strings.Contains(output, profileID("claude-code", one)) {
		t.Errorf("%s", output)
	}

	output = add("claude-code", "--profile", one, "--mcp-from-host")
	if strings.Contains(output, "mcpServers") || !strings.Contains(output, "A host gives this profile the entry") {
		t.Errorf("%s", output)
	}
	if got := settings(t, beech).Profiles[1]; got != (config.Profile{
		Client: "claude-code", Directory: one, MCPFromHost: true,
	}) {
		t.Errorf("%+v", got)
	}
	output, err = inTerminal(t, "yes\n", "disconnect", "claude-code", "--profile", one)
	if err != nil || !strings.Contains(output, "comes from a host") || strings.Contains(output, "mcp remove") {
		t.Errorf("%v: %s", err, output)
	}
}

// connected makes one profile and returns the file that holds its entry.
func connected(t *testing.T, beech, client, dir string, profile config.Profile) string {
	t.Helper()
	profile.Client, profile.Directory = client, dir
	data, err := json.Marshal(config.Config{Version: 1, Profiles: []config.Profile{profile}})
	if err != nil {
		t.Fatal(err)
	}
	testrepo.Write(t, beech, map[string]string{"config.json": string(data)})
	if client == "codex" {
		return filepath.Join(dir, "config.toml")
	}
	return filepath.Join(dir, ".claude.json")
}

// clientFile writes the entries, each under its name, in the form of the client.
func clientFile(t *testing.T, file string, entries map[string]map[string]any) {
	t.Helper()
	var data []byte
	var err error
	if strings.HasSuffix(file, ".toml") {
		data, err = toml.Marshal(map[string]any{"model": "m", "mcp_servers": entries})
	} else {
		data, err = json.Marshal(map[string]any{"numStartups": 3, "mcpServers": entries})
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// profiles returns the list of "beech show", and checks that neither form of the answer changes the client file.
func profiles(t *testing.T, file string, secrets ...string) []connect.State {
	t.Helper()
	before := testrepo.Read(t, file)
	asJSON, err := plain(t, "", "show", "--json")
	if err != nil {
		t.Fatalf("%v: %s", err, asJSON)
	}
	text, err := plain(t, "", "show")
	if err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	for _, secret := range secrets {
		if strings.Contains(asJSON+text, secret) {
			t.Errorf("the output has %q:\n%s\n%s", secret, asJSON, text)
		}
	}
	if testrepo.Read(t, file) != before {
		t.Error("show changed the file of the client")
	}
	var got shown
	if err := json.Unmarshal([]byte(asJSON), &got); err != nil {
		t.Fatalf("%v: %s", err, asJSON)
	}
	for _, state := range got.Profiles {
		if line := fmt.Sprintf("(%s): %s", state.ID, state.Status); !strings.Contains(text, line) {
			t.Errorf("no %q:\n%s", line, text)
		}
	}
	return got.Profiles
}

func TestShowProfiles(t *testing.T) {
	program := filepath.Clean(command(t).Path)
	name := filepath.Base(program)
	for _, client := range []string{"claude-code", "codex"} {
		t.Run(client, func(t *testing.T) {
			beech, home := isolate(t)
			dir := folder(t, filepath.Join(home, "work"))
			file := connected(t, beech, client, dir, config.Profile{Role: "limited", RunTool: true})
			id := profileID(client, dir)
			expected := []string{"mcp", "--profile", id, "--role", "limited", "--run-tool"}
			entry := func(command string, args ...string) map[string]any {
				return map[string]any{
					"command": command, "args": args,
					"env": map[string]any{"BEECH_HOME": beech}, "env_vars": []string{"OTHER", "BEECH_ROLE", "BEECH_SESSION"},
				}
			}
			with := func(key string, value any) map[string]any {
				result := entry(program, "mcp", "--profile", id)
				result[key] = value
				return result
			}
			off := entry(program, expected...)
			off["enabled"] = false
			on := entry(program, expected...)
			on["enabled"] = true

			one := func(value map[string]any) map[string]map[string]any {
				return map[string]map[string]any{"mine": value}
			}
			for _, test := range []struct {
				name           string
				entries        map[string]map[string]any
				status, detail string
			}{
				{"the expected entry", one(entry(program, expected...)), "present", ""},
				{"turned on", one(on), "present", ""},
				{"another order", one(entry(program, "mcp", "--run-tool", "--role=limited", "--profile", id)), "present", ""},
				{"next to another program", map[string]map[string]any{
					"mine": entry(program, expected...), "other": entry("/usr/bin/other", expected...),
					"tool": entry(program, "run"), "remote": {"url": "https://example.invalid/mcp"},
				}, "present", ""},
				{"no entry", map[string]map[string]any{}, "missing", "no user-level entry"},
				{"only another program", one(entry("/usr/bin/other", expected...)), "missing", "no user-level entry"},
				{"not the MCP server", one(entry(program, "run")), "missing", "no user-level entry"},
				{"another program path", one(entry("/elsewhere/"+name, expected...)), "different", "the program path"},
				{"a name on PATH", one(entry(name, expected...)), "different", "the program path"},
				{"another ID", one(entry(program, "mcp", "--profile", "x", "--role", "limited", "--run-tool")),
					"different", "the profile ID"},
				{"no ID", one(entry(program, "mcp", "--role", "limited", "--run-tool")), "different", "the profile ID"},
				{"another role", one(entry(program, "mcp", "--profile", id, "--role", "full", "--run-tool")),
					"different", "the role"},
				{"no role", one(entry(program, "mcp", "--profile", id, "--run-tool")), "different", "the role"},
				{"no run tool", one(entry(program, "mcp", "--profile", id, "--role", "limited")),
					"different", "the run-tool option"},
				{"an unknown option", one(entry(program, append(slices.Clone(expected), "--other")...)),
					"different", "the arguments"},
				{"one more word", one(entry(program, append(slices.Clone(expected), "extra")...)),
					"different", "the arguments"},
				{"a number", one(map[string]any{"command": program, "args": []any{"mcp", 1}}), "different", "the arguments"},
				{"turned off", one(off), "different", "it is turned off"},
				{"two entries", map[string]map[string]any{
					"a": entry(program, expected...), "b": entry(program, "mcp"),
				}, "different", "2 entries"},
			} {
				clientFile(t, file, test.entries)
				got := profiles(t, file)
				if len(got) != 1 || got[0].Status != test.status || !strings.Contains(got[0].Detail, test.detail) ||
					got[0].Client != client || got[0].Folder != dir || got[0].ID != id || got[0].File != file ||
					got[0].LastStart != nil {
					t.Errorf("%s: %+v", test.name, got)
				}
				if test.status == "present" && got[0].Detail != "" {
					t.Errorf("%s: %q", test.name, got[0].Detail)
				}
			}

			// Without a role and the tool, an entry that has them differs, also an empty role.
			connected(t, beech, client, dir, config.Profile{})
			for args, want := range map[*[]string]string{
				{"mcp", "--profile", id}:               "present",
				{"mcp", "--profile", id, "--role", ""}: "different",
				{"mcp", "--profile", id, "--run-tool"}: "different",
			} {
				clientFile(t, file, one(entry(program, *args...)))
				if got := profiles(t, file); len(got) != 1 || got[0].Status != want {
					t.Errorf("%q: %+v", *args, got)
				}
			}

			// The form of the tools differs in each direction, and the default one can be named.
			for _, test := range []struct {
				tools  string
				args   []string
				detail string
			}{
				{"direct", []string{"--tools", "direct"}, ""},
				{"direct", nil, "the tools option"},
				{"direct", []string{"--tools=search"}, "the tools option"},
				{"direct", []string{"--tools", "other"}, "the arguments"},
				{"", []string{"--tools=search"}, ""},
				{"", []string{"--tools", "direct"}, "the tools option"},
			} {
				connected(t, beech, client, dir, config.Profile{Tools: test.tools})
				want, status := "", "present"
				if test.detail != "" {
					want, status = "the entry differs in: "+test.detail, "different"
				}
				clientFile(t, file, one(entry(program, append([]string{"mcp", "--profile", id}, test.args...)...)))
				if got := profiles(t, file); len(got) != 1 || got[0].Status != status || got[0].Detail != want {
					t.Errorf("%q %q: %+v", test.tools, test.args, got)
				}
			}
			connected(t, beech, client, dir, config.Profile{})

			// The home and the role of a host reach Beech only through these keys.
			roleLost := map[string]string{"claude-code": "", "codex": "BEECH_ROLE in env_vars"}[client]
			sessionLost := map[string]string{"claude-code": "", "codex": "BEECH_SESSION in env_vars"}[client]
			for _, test := range []struct {
				value  map[string]any
				detail string
			}{
				{with("env", map[string]any{"BEECH_HOME": beech, "OTHER": "x"}), ""},
				{with("env", map[string]any{}), "BEECH_HOME in env"},
				{with("env", map[string]any{"BEECH_HOME": "/elsewhere"}), "BEECH_HOME in env"},
				{with("env", map[string]any{"BEECH_HOME": beech, "BEECH_ROLE": "limited"}), "BEECH_ROLE in env"},
				{with("env_vars", []string{"OTHER", "BEECH_SESSION"}), roleLost},
				{with("env_vars", []string{"OTHER", "BEECH_ROLE"}), sessionLost},
			} {
				want, status := "", "present"
				if test.detail != "" {
					want, status = "the entry differs in: "+test.detail, "different"
				}
				clientFile(t, file, one(test.value))
				if got := profiles(t, file); len(got) != 1 || got[0].Status != status || got[0].Detail != want {
					t.Errorf("%v: %+v, want %q", test.value, got, want)
				}
			}

			connected(t, beech, client, dir, config.Profile{MCPFromHost: true})
			if got := profiles(t, file); len(got) != 1 || got[0].Status != "host" {
				t.Errorf("%+v", got)
			}

			connected(t, beech, client, dir, config.Profile{})
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
			if got := profiles(t, file); len(got) != 1 || got[0].Status != "missing" ||
				got[0].Detail != "the file does not exist" {
				t.Errorf("%+v", got)
			}
			if err := os.Mkdir(file, 0o700); err != nil {
				t.Fatal(err)
			}
			asJSON, err := plain(t, "", "show", "--json")
			var got shown
			if err != nil || json.Unmarshal([]byte(asJSON), &got) != nil || got.Profiles[0].Status != "unreadable" {
				t.Errorf("a folder: %v: %s", err, asJSON)
			}
		})
	}
}

// The printed entry is the one that show expects, and the default profile of Claude Code has its file outside.
func TestShowFindsThePrintedEntry(t *testing.T) {
	beech, home := isolate(t)
	claude := folder(t, filepath.Join(home, ".claude"))
	codex := folder(t, filepath.Join(home, ".codex"))
	for _, client := range []string{"claude-code", "codex"} {
		output, err := inTerminal(t, "yes\n", "connect", client, "--run-tool", "--tools", "direct")
		if err != nil {
			t.Fatalf("%v: %s", err, output)
		}
		output = strings.ReplaceAll(output, "\r\n", "\n")
		if client == "codex" {
			_, text := printedCodex(t, output)
			testrepo.Write(t, codex, map[string]string{"config.toml": "[mcp_servers.other]\ncommand = \"x\"\n\n" + text})
		} else {
			_, text := printedClaude(t, output)
			testrepo.Write(t, home, map[string]string{".claude.json": text})
		}
	}
	got := profiles(t, filepath.Join(home, ".claude.json"))
	if len(got) != 2 || got[0].Status != "present" || got[1].Status != "present" ||
		got[0].File != claude+".json" || got[1].File != filepath.Join(codex, "config.toml") {
		t.Errorf("%+v", got)
	}

	// An entry inside the default folder, or one of a project, is not the entry of the profile.
	data := testrepo.Read(t, filepath.Join(home, ".claude.json"))
	testrepo.Write(t, claude, map[string]string{".claude.json": data})
	var document map[string]any
	if err := json.Unmarshal([]byte(data), &document); err != nil {
		t.Fatal(err)
	}
	project, err := json.Marshal(map[string]any{"projects": map[string]any{home: document}})
	if err != nil {
		t.Fatal(err)
	}
	testrepo.Write(t, home, map[string]string{".claude.json": string(project)})
	if got := profiles(t, filepath.Join(home, ".claude.json")); got[0].Status != "missing" {
		t.Errorf("%+v", got)
	}
	if got := settings(t, beech).Profiles; len(got) != 2 || got[0].Tools != "direct" || got[1].Tools != "direct" {
		t.Errorf("show changed the profiles, or they have no tools: %+v", got)
	}
}

func TestShowPrintsNoTextOfAClientFile(t *testing.T) {
	const secret = "s3cr3t-garden-token"
	for client, files := range map[string]map[string]string{
		"claude-code": {
			"other entry": `{"mcpServers":{"SECRET":{"command":"SECRET","args":["SECRET"],"env":{"K":"SECRET"}}}}`,
			"own entry":   `{"mcpServers":{"beech":{"command":"/x/NAME","args":["mcp","--role","SECRET","SECRET"],"env":{"SECRET":"SECRET"}}}}`,
			"bad flag":    `{"mcpServers":{"beech":{"command":"/x/NAME","args":["mcp","--SECRET"]}}}`,
			"syntax":      `{"mcpServers":{"a":{"env":{"K":"SECRET" SECRET}}}}`,
			"bare word":   `{"SECRET":SECRET}`,
			"cut":         `{"mcpServers":{"a":{"env":{"SECRET":"SECRET`,
			"not a table": `{"mcpServers":"SECRET"}`,
			"an array":    `["SECRET"]`,
		},
		"codex": {
			"other entry": "[mcp_servers.SECRET]\ncommand = \"SECRET\"\n[mcp_servers.SECRET.env]\nK = \"SECRET\"\n",
			"own entry":   "[mcp_servers.beech]\ncommand = \"/x/NAME\"\nargs = [\"mcp\", \"SECRET\"]\nenv = {SECRET = \"SECRET\"}\n",
			"syntax":      "[mcp_servers.a.env]\nK = \"SECRET\" SECRET\n",
			"bare word":   "K = SECRET\n",
			"twice":       "SECRET = 1\nSECRET = 2\n",
			"not a table": "mcp_servers = \"SECRET\"\n",
		},
	} {
		beech, home := isolate(t)
		dir := folder(t, filepath.Join(home, "work"))
		file := connected(t, beech, client, dir, config.Profile{})
		for name, content := range files {
			content = strings.NewReplacer("SECRET", secret, "NAME", filepath.Base(command(t).Path)).Replace(content)
			if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			want := map[string]string{"other entry": "missing", "own entry": "different", "bad flag": "different"}[name]
			if want == "" {
				want = "unreadable"
			}
			if got := profiles(t, file, secret); len(got) != 1 || got[0].Status != want {
				t.Errorf("%s, %s: %+v", client, name, got)
			}
		}
		// The commands that change a profile read no client file.
		before := testrepo.Read(t, file)
		for _, args := range [][]string{{"connect", client, "--profile", dir}, {"disconnect", client, "--profile", dir}} {
			output, err := inTerminal(t, "yes\n", args...)
			if err != nil || strings.Contains(output, secret) || testrepo.Read(t, file) != before {
				t.Errorf("%v: %v: %s", args, err, output)
			}
		}
	}
}

// session starts "beech mcp" with an SDK client, lists its tools and ends it. Beech has ended after it.
func session(t *testing.T, dir string, args ...string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	run := command(t, append([]string{"mcp"}, args...)...)
	run.Dir = dir
	t.Cleanup(func() {
		if run.Process != nil {
			_ = run.Process.Kill() // reason: it has mostly ended
		}
	})
	client := mcp.NewClient(&mcp.Implementation{Name: "garden-client", Version: "7.1"}, nil)
	connected, err := client.Connect(ctx, &mcp.CommandTransport{Command: run}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tools, err := connected.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := connected.Close(); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func TestMCPRecordsTheLastStart(t *testing.T) {
	beech, home := isolate(t)
	dir := folder(t, filepath.Join(home, "work"))
	id := profileID("codex", dir)
	seen := filepath.Join(beech, "seen", id+".json")
	file := connected(t, beech, "codex", dir, config.Profile{})
	serves := func(names []string) {
		t.Helper()
		if !slices.Contains(names, "load") || !slices.Contains(names, "search") {
			t.Errorf("the server does not work: %v", names)
		}
	}
	nothing := func(why string) {
		t.Helper()
		if _, err := os.Lstat(filepath.Join(beech, "seen")); !os.IsNotExist(err) {
			t.Errorf("%s: %v", why, err)
		}
		if _, err := os.Lstat(filepath.Join(beech, "x.json")); !os.IsNotExist(err) {
			t.Errorf("%s: %v", why, err)
		}
	}

	for _, args := range [][]string{
		nil, {"--profile", profileID("codex", home)}, {"--profile", "../x"}, {"--profile", ""},
	} {
		serves(session(t, dir, args...))
		nothing(fmt.Sprintf("%q", args))
	}
	valid := testrepo.Read(t, filepath.Join(beech, "config.json"))
	testrepo.Write(t, beech, map[string]string{"config.json": "{", "config.valid.json": valid})
	serves(session(t, dir, "--profile", id))
	nothing("a broken config.json")
	testrepo.Write(t, beech, map[string]string{"config.json": valid})

	if err := os.Chmod(beech, 0o500); err != nil {
		t.Fatal(err)
	}
	serves(session(t, dir, "--profile", id))
	nothing("a read-only home")
	if err := os.Chmod(beech, 0o700); err != nil {
		t.Fatal(err)
	}

	before := time.Now()
	serves(session(t, dir, "--profile", id))
	after := time.Now()
	got := profiles(t, file)
	if len(got) != 1 || got[0].LastStart == nil {
		t.Fatalf("%+v", got)
	}
	start := *got[0].LastStart
	if start.Client != "garden-client" || start.Version != "7.1" || start.Time.Before(before) || start.Time.After(after) {
		t.Errorf("%+v, between %s and %s", start, before, after)
	}
	text, err := plain(t, "", "show")
	if err != nil || !strings.Contains(text, "garden-client 7.1") {
		t.Errorf("%v: %s", err, text)
	}

	// A client with the older handshake is seen too.
	p := startMCP(t, dir, "--profile", id)
	for _, message := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18",` +
			`"capabilities":{},"clientInfo":{"name":"older","version":"2"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
	} {
		if _, err := p.input.Write([]byte(message + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.lines.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	if err := p.input.Close(); err != nil {
		t.Fatal(err)
	}
	if err := p.wait(); err != nil {
		t.Fatal(err)
	}
	if record := testrepo.Read(t, seen); !strings.Contains(record, `"older"`) {
		t.Errorf("%s", record)
	}

	// A broken record is a problem of show, and no profile is lost.
	testrepo.Write(t, beech, map[string]string{"seen/" + id + ".json": "{"})
	text, err = plain(t, "", "show")
	if err != nil || !strings.Contains(text, "problem: "+seen) || !strings.Contains(text, "last start: never seen") {
		t.Errorf("%v: %s", err, text)
	}
}
