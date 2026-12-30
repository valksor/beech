// Package config reads and writes config.json, the choices of the person who uses Beech.
package config

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/secrets"
	"github.com/valksor/beech/internal/store"
)

const (
	configFile = "config.json"
	validFile  = "config.valid.json"
	version    = 1
)

// Config is the content of config.json.
type Config struct {
	Version int             `json:"version"`
	Rules   []Rule          `json:"rules,omitzero"`
	Roles   map[string]Role `json:"roles,omitzero"`
	// Runtimes are the programs that packages need, by name.
	Runtimes map[string]Runtime `json:"runtimes,omitzero"`
	// Profiles are the client profiles that were connected.
	Profiles []Profile `json:"profiles,omitzero"`
	// SecretStore is "file" for plain values in credentials.json, also on a system with a keychain.
	SecretStore string `json:"secret_store,omitzero"`
	// Servers holds what a person approved about an MCP server, by its reference.
	Servers map[string]Server `json:"servers,omitzero"`
	// OwnServers are the MCP servers that a person added: name to declaration, as an entry of a .mcp.json.
	OwnServers map[string]jsontext.Value `json:"own_servers,omitzero"`
	// Programs are the programs of packages that a person declared as read-only, by name.
	Programs map[string]Program `json:"programs,omitzero"`
	// Grants are what a person approved for the sandboxed programs of a package, by "<package>@<marketplace>".
	Grants map[string]Grant `json:"grants,omitzero"`
	// Options are the userConfig values that are no secret, by "<package>@<marketplace>".
	Options map[string]Options `json:"options,omitzero"`
	// Projects are the choices about the hooks of projects themselves.
	Projects []Project `json:"projects,omitzero"`
}

// Program is a program of a package that an agent can run without write access.
type Program struct {
	// Source is the address of the marketplace. Another source with the same name gets nothing of this.
	Source string `json:"source"`
	// Package is "<package>@<marketplace>".
	Package string `json:"package"`
	// Command is the program and its fixed arguments.
	Command []string `json:"command"`
	// Arguments lets an agent add more behind them.
	Arguments   bool   `json:"arguments,omitzero"`
	Description string `json:"description,omitzero"`
}

// Ref is the reference that rules and roles use for the program of that name.
func (p Program) Ref(name string) string { return p.Package + "/" + KindProgram + "/" + name }

// Server is what a person approved about one MCP server.
type Server struct {
	// Source is the address of the marketplace. Another source with the same name gets nothing of this. It is empty
	// for a server that a person added.
	Source string `json:"source,omitzero"`
	// ReadOnly are the tools whose read-only mark counts, while the server still sets it.
	ReadOnly []string `json:"read_only,omitzero"`
}

// Rule turns packages and items on in a directory tree, or everywhere.
type Rule struct {
	Name      string   `json:"name"`
	Directory string   `json:"directory,omitzero"`
	Global    bool     `json:"global,omitzero"`
	Packages  []string `json:"packages,omitzero"`
	Items     []string `json:"items,omitzero"`
	Off       []string `json:"off,omitzero"`
	// Env are values that are no secret, for the programs of what this rule names.
	Env map[string]string `json:"env,omitzero"`
	// Required are hooks that block when they cannot run.
	Required []Required `json:"required,omitzero"`
	// Sandbox are the packages whose programs run in the sandbox, or "*" for all that the rule turns on.
	Sandbox []string `json:"sandbox,omitzero"`
	// Home turns on a mirrored home for the programs of a package, by "<package>@<marketplace>".
	Home map[string]Mirror `json:"home,omitzero"`
}

// Role limits what a caller gets from what the rules turn on.
type Role struct {
	All      bool     `json:"all,omitzero"`
	Packages []string `json:"packages,omitzero"`
	Items    []string `json:"items,omitzero"`
	Write    bool     `json:"write"`
}

// The kinds of references that are no items: an MCP server of a package, a declared program of it, and a hook.
const (
	KindServer  = "server"
	KindProgram = "program"
	KindHook    = "hook"
)

// Ref names a package, "<package>@<marketplace>", one item, server, declared program or hook of it,
// ".../<kind>/<name>", or a server that a person added, "server/<name>". The name of a hook is "<Event>:<file>" for
// one event, or "<file>".
type Ref struct{ Package, Marketplace, Kind, Name string }

// Own reports whether the reference names a server that a person added.
func (r Ref) Own() bool { return r.Package == "" }

// PackageRef is the reference without the item.
func (r Ref) PackageRef() string { return r.Package + "@" + r.Marketplace }

// ParseRef reads a reference. Kind and Name are empty for a package.
func ParseRef(text string) (Ref, error) {
	var ref Ref
	if name, ok := strings.CutPrefix(text, store.OwnRef("")); ok {
		ref.Kind, ref.Name = KindServer, name
		if err := store.CheckOwnName(name); err != nil {
			return ref, fmt.Errorf("%q: %w", text, err)
		}
		return ref, nil
	}
	head, rest, isItem := strings.Cut(text, "/")
	var found bool
	ref.Package, ref.Marketplace, found = strings.Cut(head, "@")
	valid := found && pkgformat.ValidName(ref.Package) && pkgformat.ValidName(ref.Marketplace)
	if isItem {
		ref.Kind, ref.Name, _ = strings.Cut(rest, "/")
		switch ref.Kind {
		case "skill", "command", "agent":
			for part := range strings.SplitSeq(ref.Name, ":") {
				valid = valid && pkgformat.ValidName(part)
			}
		case KindServer:
			valid = valid && pkgformat.ValidName(ref.Name)
		case KindProgram:
			valid = valid && store.CheckProgramName(ref.Name) == nil
		case KindHook:
			valid = valid && validHookName(ref.Name)
		default:
			valid = false
		}
	}
	if !valid {
		return ref, fmt.Errorf("%q is not <package>@<marketplace>, <package>@<marketplace>/<kind>/<name> or server/<name>",
			text)
	}
	return ref, nil
}

// Validate checks what the JSON types cannot say.
func (c Config) Validate() error {
	if c.Version != version {
		return fmt.Errorf("\"version\" is %d, and this Beech reads %d", c.Version, version)
	}
	if c.SecretStore != "" && c.SecretStore != "file" {
		return fmt.Errorf("\"secret_store\": %q is not \"file\"", c.SecretStore)
	}
	seen := map[string]bool{}
	for i, rule := range c.Rules {
		key := fmt.Sprintf("rules[%d]", i)
		switch {
		case !pkgformat.ValidName(rule.Name) || seen[rule.Name]:
			return fmt.Errorf("%q: %q is not a valid or unique rule name", key+".name", rule.Name)
		case (rule.Directory != "") == rule.Global:
			return fmt.Errorf("%q: a rule has exactly one of \"directory\" and \"global\": true", key)
		case !rule.Global && !filepath.IsAbs(rule.Directory):
			return fmt.Errorf("%q: %q is not an absolute path", key+".directory", rule.Directory)
		}
		seen[rule.Name] = true
		if err := errors.Join(
			checkRefs(key+".packages", rule.Packages, false, true),
			checkRefs(key+".items", rule.Items, true, false),
			checkRefs(key+".off", rule.Off, true, true),
			checkEnv(key+".env", rule.Env),
			checkRequired(key, rule),
			checkSandbox(key+".sandbox", rule.Sandbox),
			checkMirrors(key+".home", rule.Home),
		); err != nil {
			return err
		}
	}
	for name, role := range c.Roles {
		key := "roles." + name
		if _, err := scope.Role(&name, nil); err != nil {
			return fmt.Errorf("%q: %w", key, err)
		}
		if role.All && len(role.Packages)+len(role.Items) > 0 {
			return fmt.Errorf("%q: a role has either \"all\": true or lists", key)
		}
		if err := errors.Join(
			checkRefs(key+".packages", role.Packages, false, true),
			checkRefs(key+".items", role.Items, true, false),
			checkNoHooks(key+".items", role.Items),
		); err != nil {
			return err
		}
	}
	if err := checkOwnServers(c.OwnServers); err != nil {
		return err
	}
	if err := checkServers(c.Servers); err != nil {
		return err
	}
	if err := checkPrograms(c.Programs); err != nil {
		return err
	}
	if err := checkGrants(c.Grants); err != nil {
		return err
	}
	if err := checkOptions(c.Options); err != nil {
		return err
	}
	if err := checkProjects(c.Projects); err != nil {
		return err
	}
	if err := checkProfiles(c.Profiles); err != nil {
		return err
	}
	return checkRuntimes(c.Runtimes)
}

// Approved are the tools of a server of that source whose read-only mark counts.
func (c Config) Approved(ref, source string) []string {
	if found := c.Servers[ref]; found.Source == source {
		return found.ReadOnly
	}
	return nil
}

// A declaration with bad content is listed as broken, so only what cannot be a declaration is refused here.
func checkOwnServers(declared map[string]jsontext.Value) error {
	seen := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(declared)) {
		key := "own_servers." + name
		if err := store.CheckOwnName(name); err != nil {
			return fmt.Errorf("%q: %w", key, err)
		}
		if other, ok := seen[strings.ToLower(name)]; ok {
			return fmt.Errorf("%q: %q has the same name in other letter case", key, other)
		}
		if declared[name].Kind() != '{' {
			return fmt.Errorf("%q: the declaration is not an object", key)
		}
		seen[strings.ToLower(name)] = name
	}
	return nil
}

func checkPrograms(programs map[string]Program) error {
	seen := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(programs)) {
		key, program := "programs."+name, programs[name]
		if err := store.CheckProgramName(name); err != nil {
			return fmt.Errorf("%q: %w", key, err)
		}
		if other, ok := seen[strings.ToLower(name)]; ok {
			return fmt.Errorf("%q: %q has the same name in other letter case", key, other)
		}
		seen[strings.ToLower(name)] = name
		if program.Source == "" {
			return fmt.Errorf("%q is missing", key+".source")
		}
		if ref, err := ParseRef(program.Package); err != nil || ref.Own() || ref.Kind != "" {
			return fmt.Errorf("%q: %q is not <package>@<marketplace>", key+".package", program.Package)
		}
		if len(program.Command) == 0 || program.Command[0] == "" {
			return fmt.Errorf("%q has no program", key+".command")
		}
	}
	return nil
}

func checkEnv(key string, env map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(env)) {
		if err := secrets.CheckName(name); err != nil {
			return fmt.Errorf("%q: %w", key, err)
		}
	}
	return nil
}

// Declaration is the declaration of a server that a person added, in the form that does not depend on its layout.
func (c Config) Declaration(name string) (jsontext.Value, error) {
	declaration := c.OwnServers[name].Clone()
	if err := declaration.Canonicalize(); err != nil {
		return nil, fmt.Errorf("read the declaration of %q: %w", name, err)
	}
	return declaration, nil
}

func checkServers(servers map[string]Server) error {
	for _, text := range slices.Sorted(maps.Keys(servers)) {
		key := "servers." + text
		ref, err := ParseRef(text)
		switch {
		case err != nil || ref.Kind != KindServer:
			return fmt.Errorf("%q: %q is not <package>@<marketplace>/server/<name> or server/<name>", key, text)
		case !ref.Own() && servers[text].Source == "":
			return fmt.Errorf("%q is missing", key+".source")
		case ref.Own() && servers[text].Source != "":
			return fmt.Errorf("%q: a server that a person added has no source", key+".source")
		}
		seen := map[string]bool{}
		for _, tool := range servers[text].ReadOnly {
			if tool == "" || seen[tool] {
				return fmt.Errorf("%q: %q is not a unique tool name", key+".read_only", tool)
			}
			seen[tool] = true
		}
	}
	return nil
}

func checkRefs(key string, refs []string, items, packages bool) error {
	for _, text := range refs {
		ref, err := ParseRef(text)
		switch {
		case err != nil:
			return fmt.Errorf("%q: %w", key, err)
		case ref.Kind != "" && !items:
			return fmt.Errorf("%q: %q names an item, not a package", key, text)
		case ref.Kind == "" && !packages:
			return fmt.Errorf("%q: %q names a package, not an item", key, text)
		}
	}
	return nil
}

func checkNoHooks(key string, refs []string) error {
	for _, text := range refs {
		if ref, err := ParseRef(text); err == nil && ref.Kind == KindHook {
			return fmt.Errorf("%q: %q names a hook. Roles do not filter hooks, so only a rule can name one", key, text)
		}
	}
	return nil
}

func parse(file string, data []byte) (Config, error) {
	var read Config
	if err := store.DecodeJSON(file, data, &read); err != nil {
		return Config{}, err
	}
	if err := read.Validate(); err != nil {
		return Config{}, fmt.Errorf("%s: %w", file, err)
	}
	return read, nil
}

// Read reads config.json and refuses a broken one. The bytes are nil when there is no file.
func Read(dir string) (Config, []byte, error) {
	data, err := store.ReadConfig(dir)
	return readConfig(dir, data, err)
}

func readConfig(dir string, data []byte, err error) (Config, []byte, error) {
	file := filepath.Join(dir, configFile)
	if errors.Is(err, fs.ErrNotExist) {
		valid := filepath.Join(dir, validFile)
		// A file that has gone must not turn required hooks off, and a new one must not drop its rules unseen.
		if _, err := os.Stat(valid); err == nil {
			return Config{}, nil, fmt.Errorf("%s is missing: copy %s to it, or remove both to start without rules", file, valid)
		}
		return Config{Version: version}, nil, nil
	}
	if err != nil {
		return Config{}, nil, fmt.Errorf("read %s: %w", file, err)
	}
	read, err := parse(file, data)
	return read, data, err
}

// Load returns the configuration that applies. With an error, it is the last valid copy, or an empty one.
func Load(dir string) (Config, error) {
	read, data, err := Read(dir)
	return effective(dir, read, data, err, true)
}

func effective(dir string, read Config, data []byte, err error, cache bool) (Config, error) {
	if err != nil {
		return lastValid(dir, err)
	}
	valid := filepath.Join(dir, validFile)
	if cache && data != nil {
		if kept, _ := os.ReadFile(valid); !bytes.Equal(data, kept) {
			// reason: a read-only sandbox cannot keep the copy, and the configuration applies without it
			_ = store.WriteFile(valid, data)
		}
	}
	return read, nil
}

func lastValid(dir string, err error) (Config, error) {
	valid := filepath.Join(dir, validFile)
	kept, keptErr := os.ReadFile(valid)
	if keptErr == nil {
		if copied, copyErr := parse(valid, kept); copyErr == nil {
			return copied, fmt.Errorf("%w: Beech uses the last valid copy", err)
		}
	}
	return Config{}, fmt.Errorf("%w: there is no valid copy, so nothing is offered", err)
}

// Write replaces config.json, if it still has the bytes that Read returned, and the runtime links with it.
func Write(ctx context.Context, home store.Store, before []byte, next Config) (err error) {
	if err := next.writable(home.Dir()); err != nil {
		return err
	}
	unlock, err := home.Lock(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()

	if err := unchanged(home.Dir(), before); err != nil {
		return err
	}
	return put(home.Dir(), next)
}

func (c Config) writable(home string) error {
	if err := c.Validate(); err != nil {
		return err
	}
	for name, runtime := range c.Runtimes {
		if filepath.Dir(runtime.Path) == RuntimeDir(home) {
			return fmt.Errorf("the runtime %q cannot point into %s", name, RuntimeDir(home))
		}
	}
	return nil
}

func unchanged(dir string, before []byte) error {
	_, now, err := Read(dir)
	if err == nil && !bytes.Equal(now, before) {
		err = errors.New("config.json changed while you answered: nothing changed")
	}
	return err
}

func put(dir string, next Config) error {
	if err := store.WriteJSON(filepath.Join(dir, configFile), next); err != nil {
		return err
	}
	if err := writeLinks(dir, next.Runtimes); err != nil {
		return err
	}
	// The copy must not stay older than a change of the CLI.
	_, err := Load(dir)
	return err
}
