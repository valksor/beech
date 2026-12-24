// Package config reads and writes config.json, the choices of the person who uses Beech.
package config

import (
	"bytes"
	"context"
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
}

// Server is what a person approved about one MCP server.
type Server struct {
	// Source is the address of the marketplace. Another source with the same name gets nothing of this.
	Source string `json:"source"`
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
}

// Role limits what a caller gets from what the rules turn on.
type Role struct {
	All      bool     `json:"all,omitzero"`
	Packages []string `json:"packages,omitzero"`
	Items    []string `json:"items,omitzero"`
	Write    bool     `json:"write"`
}

// KindServer is the kind of a reference to an MCP server of a package.
const KindServer = "server"

// Ref names a package, "<package>@<marketplace>", or one item or server of it, ".../<kind>/<name>".
type Ref struct{ Package, Marketplace, Kind, Name string }

// PackageRef is the reference without the item.
func (r Ref) PackageRef() string { return r.Package + "@" + r.Marketplace }

// ParseRef reads a reference. Kind and Name are empty for a package.
func ParseRef(text string) (Ref, error) {
	var ref Ref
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
		default:
			valid = false
		}
	}
	if !valid {
		return ref, fmt.Errorf("%q is not <package>@<marketplace> or <package>@<marketplace>/<kind>/<name>", text)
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
		); err != nil {
			return err
		}
	}
	if err := checkServers(c.Servers); err != nil {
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

func checkServers(servers map[string]Server) error {
	for _, text := range slices.Sorted(maps.Keys(servers)) {
		key := "servers." + text
		if ref, err := ParseRef(text); err != nil || ref.Kind != KindServer {
			return fmt.Errorf("%q: %q is not <package>@<marketplace>/server/<name>", key, text)
		}
		if servers[text].Source == "" {
			return fmt.Errorf("%q is missing", key+".source")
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
	file := filepath.Join(dir, configFile)
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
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
	valid := filepath.Join(dir, validFile)
	kept, keptErr := os.ReadFile(valid)
	if err == nil {
		if data != nil && !bytes.Equal(data, kept) {
			// reason: a read-only sandbox cannot keep the copy, and the configuration applies without it
			_ = store.WriteFile(valid, data)
		}
		return read, nil
	}
	if keptErr == nil {
		if copied, copyErr := parse(valid, kept); copyErr == nil {
			return copied, fmt.Errorf("%w: Beech uses the last valid copy", err)
		}
	}
	return Config{}, fmt.Errorf("%w: there is no valid copy, so nothing is offered", err)
}

// Write replaces config.json, if it still has the bytes that Read returned, and the runtime links with it.
func Write(ctx context.Context, home store.Store, before []byte, next Config) (err error) {
	if err := next.Validate(); err != nil {
		return err
	}
	for name, runtime := range next.Runtimes {
		if filepath.Dir(runtime.Path) == RuntimeDir(home.Dir()) {
			return fmt.Errorf("the runtime %q cannot point into %s", name, RuntimeDir(home.Dir()))
		}
	}
	unlock, err := home.Lock(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()

	_, now, err := Read(home.Dir())
	if err != nil {
		return err
	}
	if !bytes.Equal(now, before) {
		return errors.New("config.json changed while you answered: nothing changed")
	}
	if err := store.WriteJSON(filepath.Join(home.Dir(), configFile), next); err != nil {
		return err
	}
	if err := writeLinks(home.Dir(), next.Runtimes); err != nil {
		return err
	}
	// The copy must not stay older than a change of the CLI.
	_, err = Load(home.Dir())
	return err
}
