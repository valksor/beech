// Package connect says what a client profile needs to reach Beech, and what it has now.
// It reads the files of a client and never writes them.
package connect

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/session"
	"github.com/valksor/beech/internal/store"
)

// name is the name of the entry in a client.
const name = "beech"

// DefaultDir is the configuration folder of a client without another choice. It refuses an unknown client.
func DefaultDir(client string) (string, error) {
	var folder string
	switch client {
	case config.ClientClaude:
		folder = ".claude"
	case config.ClientCodex:
		folder = ".codex"
	case config.ClientOpenCode:
		folder = filepath.Join(".config", "opencode")
	default:
		return "", fmt.Errorf("%q is not a client that Beech knows: use %s, or %s for the entry of any other client",
			client, strings.Join(config.Clients(), ", "), ClientOther)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the home folder: %w", err)
	}
	return filepath.Join(home, folder), nil
}

// file is the file of the client that holds the user-level entries of the profile.
func file(profile config.Profile) (string, error) {
	switch profile.Client {
	case config.ClientCodex:
		return filepath.Join(profile.Directory, "config.toml"), nil
	case config.ClientOpenCode:
		return openCodeFile(profile), nil
	}
	standard, err := DefaultDir(profile.Client)
	if err != nil {
		return "", err
	}
	// Claude Code keeps this file of its default profile next to the folder.
	if profile.Directory == standard {
		return standard + ".json", nil
	}
	return filepath.Join(profile.Directory, ".claude.json"), nil
}

func program() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("find the Beech program: %w", err)
	}
	return filepath.Clean(path), nil
}

type entry struct {
	Command string   `json:"command" toml:"command"`
	Args    []string `json:"args" toml:"args"`
	// Codex does not pass its environment on.
	EnvVars []string          `json:"-" toml:"env_vars,omitempty"`
	Env     map[string]string `json:"env,omitempty" toml:"-"`
}

// Setup is what a person does in a client.
type Setup struct {
	// File is the file of the client with the entry.
	File string
	// Entry is the entry in the form of that file.
	Entry string
	// Add and Remove are shell commands. Only Claude Code has them.
	Add, Remove string
}

// arguments are those of the entry of a profile.
func arguments(profile config.Profile) []string {
	args := []string{"mcp"}
	if profile.Client != ClientOther {
		args = append(args, "--profile", profile.ID())
	}
	if profile.Role != "" {
		args = append(args, "--role", profile.Role)
	}
	if profile.RunTool {
		args = append(args, "--run-tool")
	}
	if profile.Tools != "" {
		args = append(args, "--tools", profile.Tools)
	}
	return args
}

// passedOn are the values of its environment that the entry of Codex must pass on: the role of a host, unless the
// profile has one, and the session of a host.
func passedOn(profile config.Profile) []string {
	if profile.Role != "" {
		return []string{session.Env}
	}
	return []string{scope.RoleEnv, session.Env}
}

// newEntry starts Beech for a profile. It names the home folder only when that is not the default one.
func newEntry(profile config.Profile) (entry, error) {
	next := entry{Args: arguments(profile)}
	var err error
	if next.Command, err = program(); err != nil {
		return entry{}, err
	}
	if _, ok := os.LookupEnv(store.HomeEnv); ok {
		home, err := store.Open()
		if err != nil {
			return entry{}, err
		}
		next.Env = map[string]string{store.HomeEnv: home.Dir()}
	}
	return next, nil
}

// Prepare builds the entry of a profile.
func Prepare(profile config.Profile) (Setup, error) {
	var setup Setup
	var err error
	if setup.File, err = file(profile); err != nil {
		return Setup{}, err
	}
	next, err := newEntry(profile)
	if err != nil {
		return Setup{}, err
	}
	switch profile.Client {
	case config.ClientCodex:
		next.EnvVars = passedOn(profile)
		setup.Entry, err = tomlTable(next)
		return setup, err
	case config.ClientOpenCode:
		setup.Entry, err = openCodeEntry(next)
		return setup, err
	}
	if setup.Entry, err = printed(map[string]any{"mcpServers": map[string]entry{name: next}}); err != nil {
		return Setup{}, err
	}

	words := []string{"claude", "mcp", "add"}
	// Claude Code reads the word after --env as one more value, so --scope must come between it and the name.
	if home := next.Env[store.HomeEnv]; home != "" {
		words = append(words, "--env", catalog.ShellWord(store.HomeEnv+"="+home))
	}
	words = append(words, "--scope", "user", name, "--", catalog.ShellWord(next.Command))
	for _, arg := range next.Args {
		words = append(words, catalog.ShellWord(arg))
	}
	prefix := ""
	standard, err := DefaultDir(profile.Client)
	if err != nil {
		return Setup{}, err
	}
	if profile.Directory != standard {
		prefix = "CLAUDE_CONFIG_DIR=" + catalog.ShellWord(profile.Directory) + " "
	}
	setup.Add = prefix + strings.Join(words, " ")
	setup.Remove = prefix + "claude mcp remove --scope user " + name
	return setup, nil
}

// tomlTable writes only the tables of this entry, because a file can already have the table of all entries.
func tomlTable(next entry) (string, error) {
	var out bytes.Buffer
	encoder := toml.NewEncoder(&out)
	out.WriteString("[mcp_servers." + name + "]\n")
	if err := encoder.Encode(next); err != nil {
		return "", fmt.Errorf("encode the entry: %w", err)
	}
	if len(next.Env) > 0 {
		out.WriteString("[mcp_servers." + name + ".env]\n")
		if err := encoder.Encode(next.Env); err != nil {
			return "", fmt.Errorf("encode the entry: %w", err)
		}
	}
	return strings.TrimRight(out.String(), "\n"), nil
}

// The status of the entry of a profile.
const (
	Present    = "present"
	Different  = "different"
	Missing    = "missing"
	Host       = "host"
	Unreadable = "unreadable"
)

// check compares the file of the client with the profile. The detail never has text of that file.
func check(profile config.Profile, path string) (status, detail string, err error) {
	if profile.MCPFromHost {
		return Host, "the entry comes from a host", nil
	}
	own, err := program()
	if err != nil {
		return "", "", err
	}
	var entries map[string]any
	if profile.Client == config.ClientOpenCode {
		entries, err = openCodeServers(profile)
	} else {
		entries, err = servers(profile.Client, path)
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Missing, "the file does not exist", nil
	case err != nil:
		return Unreadable, err.Error(), nil
	}
	var found []map[string]any
	for _, value := range entries {
		// A value of another type leaves these empty, and then it is no entry of Beech.
		server, _ := value.(map[string]any)
		command, _ := server["command"].(string)
		args, _ := server["args"].([]any)
		if filepath.Base(command) == filepath.Base(own) && len(args) > 0 && args[0] == "mcp" {
			found = append(found, server)
		}
	}
	switch len(found) {
	case 0:
		return Missing, "no user-level entry starts this Beech program with mcp", nil
	case 1:
	default:
		return Different, fmt.Sprintf("%d entries start Beech, and there must be one", len(found)), nil
	}
	if differs := differences(found[0], profile, own); len(differs) > 0 {
		return Different, "the entry differs in: " + strings.Join(differs, ", "), nil
	}
	return Present, "", nil
}

// servers reads the entries of a client file. An error has no text of the file, because it can hold secrets.
func servers(client, path string) (map[string]any, error) {
	document, key, err := clientDocument(client, path, false)
	if err != nil {
		return nil, err
	}
	found, ok := document[key].(map[string]any)
	if !ok && document[key] != nil {
		return nil, fmt.Errorf("%q in the file is not a table", key)
	}
	return found, nil
}

func clientDocument(client, path string, strict bool) (map[string]any, string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("the file cannot be read: %w", err)
	}
	key, form := "mcpServers", "JSON"
	var document map[string]any
	if client == config.ClientCodex {
		key, form = "mcp_servers", "TOML"
		err = toml.Unmarshal(data, &document)
	} else {
		// Claude Code itself accepts both, so they must not make its file unreadable here.
		err = json.Unmarshal(data, &document, jsontext.AllowDuplicateNames(!strict), jsontext.AllowInvalidUTF8(!strict))
	}
	if err != nil {
		// The error of the parser quotes the file, so it is dropped.
		if strict && errors.Is(err, jsontext.ErrDuplicateName) {
			return nil, "", errDuplicateMembers
		}
		return nil, "", errors.New("the file is not valid " + form)
	}
	return document, key, nil
}

// differences names what an entry of Beech does not have as the profile says.
func differences(server map[string]any, profile config.Profile, own string) []string {
	var differs []string
	if command, _ := server["command"].(string); command != own {
		differs = append(differs, "the program path")
	}
	if enabled, ok := server["enabled"].(bool); ok && !enabled {
		differs = append(differs, "it is turned off")
	}
	if server[codeMode] == true {
		differs = append(differs, "codemode, which hides the tools of Beech")
	}

	env, _ := server["env"].(map[string]any)
	home, homeSet := os.LookupEnv(store.HomeEnv)
	if value, ok := env[store.HomeEnv]; ok != homeSet || (ok && value != home) {
		differs = append(differs, store.HomeEnv+" in env")
	}
	// The entry wins over the host, so a role there would hide the one of the host.
	if _, ok := env[scope.RoleEnv]; ok {
		differs = append(differs, scope.RoleEnv+" in env")
	}
	// Without them, the role and the session of a host do not arrive.
	if passed, _ := server["env_vars"].([]any); profile.Client == config.ClientCodex {
		for _, variable := range passedOn(profile) {
			if !slices.Contains(passed, any(variable)) {
				differs = append(differs, variable+" in env_vars")
			}
		}
	}

	flags := flag.NewFlagSet("mcp", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	id := flags.String("profile", "", "")
	runTool := flags.Bool("run-tool", false, "")
	tools := config.ToolsFlag(flags)
	var role *string
	flags.Func("role", "", func(value string) error {
		role = &value
		return nil
	})
	var args []string
	list, _ := server["args"].([]any)
	for _, value := range list[1:] {
		text, ok := value.(string)
		if !ok {
			return append(differs, "the arguments")
		}
		args = append(args, text)
	}
	if err := flags.Parse(args); err != nil || flags.NArg() > 0 {
		return append(differs, "the arguments")
	}
	if *id != profile.ID() {
		differs = append(differs, "the profile ID")
	}
	if (role == nil) != (profile.Role == "") || (role != nil && *role != profile.Role) {
		differs = append(differs, "the role")
	}
	if *runTool != profile.RunTool {
		differs = append(differs, "the run-tool option")
	}
	if *tools != profile.Tools {
		differs = append(differs, "the tools option")
	}
	return differs
}
