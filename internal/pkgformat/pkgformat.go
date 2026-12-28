// Package pkgformat reads a marketplace folder into plain data. It runs nothing and reads nothing outside the folder.
package pkgformat

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	marketplaceFile      = ".claude-plugin/marketplace.json"
	codexMarketplaceFile = ".agents/plugins/marketplace.json"
	manifestFile         = ".claude-plugin/plugin.json"
	codexManifest        = ".codex-plugin/plugin.json"
)

// KindServer is the kind of a component that declares an MCP server.
const KindServer = "mcp-server"

// KindLanguage is the kind of a component that declares a language server.
const KindLanguage = "lsp-server"

// The layouts of a package. Claude is empty, so that a stored snapshot does not change.
const (
	layoutClaude = ""
	layoutCodex  = "codex"
	// LayoutAgentPlugins is the layout of the Agent Plugins format.
	LayoutAgentPlugins = "agent-plugins"
)

// Marketplace is what one marketplace.json and its packages declare.
type Marketplace struct {
	Name        string      `json:"name"`
	Owner       string      `json:"owner,omitempty"`
	Description string      `json:"description,omitempty"`
	Packages    []Package   `json:"packages"`
	Unsupported []Component `json:"unsupported,omitempty"`
	// Loose means that the source has no manifest, and its skills are one package.
	Loose bool `json:"loose,omitzero"`
	// Renames are the former names of packages with the next one, or nothing for a package that is gone.
	Renames map[string]string `json:"renames,omitempty"`
}

// Package is one plugin entry of a marketplace.
type Package struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	// VersionFromCommit means that the package declares no version, and Version names the commit.
	VersionFromCommit bool   `json:"version_from_commit,omitzero"`
	Description       string `json:"description,omitempty"`
	Author            string `json:"author,omitempty"`
	License           string `json:"license,omitempty"`
	// Layout names the format of the package, when it is not the one of Claude Code.
	Layout string `json:"layout,omitempty"`
	// Dir is the package folder in the marketplace, "." for the root. It is empty with an Origin.
	Dir string `json:"dir,omitempty"`
	// Origin is set for a package that is in another repository.
	Origin *Origin `json:"origin,omitzero"`
	// Unavailable says why the package is not offered.
	Unavailable string `json:"unavailable,omitempty"`
	// NoCopy means that it is unavailable only because the snapshot of an older Beech has no copy of it.
	NoCopy bool `json:"-"`
	// NotChosen means that the other repository of the package was not read, because a person did not choose it.
	NotChosen    bool         `json:"not_chosen,omitzero"`
	Dependencies []Dependency `json:"dependencies,omitempty"`
	Items        []Item       `json:"items,omitempty"`
	// Components are declared by the package, but Beech does not run them yet.
	Components []Component `json:"components,omitempty"`
	// Approval is that of the snapshot. Without one, the package gets what the first releases could run.
	Approval Approval `json:"-"`
}

// Dependency names a package that must be on for another one to work.
type Dependency struct {
	Name        string `json:"name"`
	Marketplace string `json:"marketplace"`
	Version     string `json:"version,omitempty"`
}

// Item is a skill, a command or an agent. Paths are relative to the package folder.
type Item struct {
	Kind            string   `json:"kind"`
	Name            string   `json:"name"`
	Description     string   `json:"description,omitempty"`
	ArgumentHint    string   `json:"argument_hint,omitempty"`
	ArgumentNames   []string `json:"argument_names,omitempty"`
	UserInvocable   bool     `json:"user_invocable"`
	PersonOnly      bool     `json:"person_only"`
	AllowedTools    []string `json:"allowed_tools,omitzero"`
	DisallowedTools []string `json:"disallowed_tools,omitempty"`
	Model           string   `json:"model,omitempty"`
	// File has the text of the item. For an inline one it is the file that declares it, or nothing for the entry.
	File string `json:"file"`
	// Content is the text of an item that is declared inline, with its front matter.
	Content         string   `json:"content,omitempty"`
	SupportingFiles []string `json:"supporting_files,omitempty"`
	// Executables are the files of a skill that can run.
	Executables []string `json:"executables,omitempty"`
	InlineShell bool     `json:"inline_shell,omitempty"`
	// Settings are front matter values that only the client can apply, by their keys, such as "effort".
	Settings map[string]string `json:"settings,omitempty"`
	// Skills are those that an agent needs from its start.
	Skills []string `json:"skills,omitempty"`
	// Options are the userConfig keys that the text names.
	Options []string `json:"options,omitempty"`
	// Servers are the MCP servers that a TOML agent names. Beech does not start them.
	Servers []string `json:"servers,omitempty"`
	// Unsupported are the keys that Beech does not read.
	Unsupported []string `json:"unsupported,omitempty"`
	// Broken says why the item is not offered.
	Broken string `json:"broken,omitempty"`
}

// Component is a declaration that Beech lists for a person or a host and does not run.
type Component struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	// File is relative to the package folder. It is empty for a declaration in the marketplace entry.
	File        string         `json:"file,omitempty"`
	Digest      string         `json:"digest,omitempty"`
	Declaration jsontext.Value `json:"declaration,omitempty"`
	// Replaced means that the marketplace entry declares hooks of the same event, which count in place of this one.
	Replaced bool `json:"replaced,omitzero"`
	// Waits means that this Beech can run it, and the one with which a person approved the package could not.
	Waits bool `json:"-"`
}

type object = map[string]jsontext.Value

var validName = regexp.MustCompile(`^[A-Za-z0-9._+-]+$`)

// ValidName reports whether a name or a version is safe as one path element.
func ValidName(name string) bool {
	return validName.MatchString(name) && name != "." && name != ".."
}

// Parse reads the marketplace in dir. A name or version that is not safe fails the whole marketplace.
// fetch gets the packages of other repositories. Without it, they are not available.
func Parse(dir string, fetch Fetch) (Marketplace, error) { return ParseCopied(dir, fetch, nil) }

// keys reads the names of former packages, and lists the keys that Beech does not know.
func (m *Marketplace) keys(top object, listed *reader, file string) {
	for _, key := range sortedKeys(top) {
		switch key {
		case "name", "owner", "metadata", "plugins", "description", "version", "$schema", "interface":
			continue
		case "renames":
			renames, err := readRenames(top[key])
			if err == nil {
				m.Renames = renames
				continue
			}
		}
		m.Unsupported = append(m.Unsupported, listed.component("unknown-key", key, file, top[key]))
	}
}

// Local gives the folder to read a package of the marketplace from, or nothing for the folder dir in place.
type Local func(name, dir string) (folder string, err error)

// ParseCopied is Parse for packages that have a copy outside the marketplace folder.
func ParseCopied(dir string, fetch Fetch, local Local) (Marketplace, error) {
	var market Marketplace
	root, err := os.OpenRoot(dir)
	if err != nil {
		return market, fmt.Errorf("open marketplace folder: %w", err)
	}
	defer func() { _ = root.Close() }() // reason: the folder was only read

	file, top, unread, err := readMarketplace(root.FS())
	if err != nil {
		return market, err
	}
	market.Unsupported = unread
	listed := &reader{fsys: root.FS()}
	if market.Name, err = requiredName(top, "name"); err != nil {
		return market, fmt.Errorf("%s: %w", file, err)
	}
	metadata := object{}
	var entries []object
	err = errors.Join(
		field(top, "owner", func(v jsontext.Value) (err error) { market.Owner, err = person(v); return }),
		field(top, "metadata", into(&metadata)),
		field(top, "description", into(&market.Description)),
		field(top, "plugins", into(&entries)),
	)
	var pluginRoot string
	err = errors.Join(err,
		field(metadata, "pluginRoot", into(&pluginRoot)),
		field(metadata, "description", func(v jsontext.Value) error {
			if market.Description != "" {
				return nil
			}
			return json.Unmarshal(v, &market.Description)
		}),
	)
	if err != nil {
		return market, fmt.Errorf("%s: %w", file, err)
	}
	market.keys(top, listed, file)

	seen := map[string]bool{}
	for index, entry := range entries {
		name, err := requiredName(entry, "name")
		if err != nil {
			return market, fmt.Errorf("%s: plugins[%d]: %w", file, index, err)
		}
		// Package names become folder names, and some file systems ignore letter case.
		if seen[strings.ToLower(name)] {
			return market, fmt.Errorf("%s: two packages have the name %q", file, name)
		}
		seen[strings.ToLower(name)] = true
		pkg, err := parsePackage(root, dir, pluginRoot, market.Name, name, entry, fetch, local)
		if err != nil {
			return market, fmt.Errorf("package %q: %w", name, err)
		}
		market.Packages = append(market.Packages, pkg)
	}
	return market, nil
}

// readMarketplace reads the marketplace file that counts, and lists the other one as unread.
func readMarketplace(fsys fs.FS) (file string, top object, unread []Component, err error) {
	claude, err := exists(fsys, marketplaceFile)
	if err != nil {
		return "", nil, nil, err
	}
	codex, err := exists(fsys, codexMarketplaceFile)
	if err != nil {
		return "", nil, nil, err
	}
	file = marketplaceFile
	if !claude && !codex {
		if found, err := loose(fsys); err != nil || found {
			return "", nil, nil, cmp.Or(err, ErrLoose)
		}
	}
	switch {
	case codex && claude:
		listed := &reader{fsys: fsys}
		unread = []Component{listed.component("unread-file", codexMarketplaceFile, codexMarketplaceFile, nil)}
	case codex:
		file = codexMarketplaceFile
	}
	top, err = readObject(fsys, file)
	return file, top, unread, err
}

// unsafeError marks a name or version that must fail the whole marketplace, not only its package.
type unsafeError struct{ what, value string }

func (e unsafeError) Error() string {
	return fmt.Sprintf("%q is not a valid %s: use letters, digits, '.', '_', '+' and '-'", e.value, e.what)
}

func parsePackage(
	root *os.Root, dir, pluginRoot, market, name string, entry object, fetch Fetch, local Local,
) (Package, error) {
	pkg := Package{Name: name}
	strict := true
	var policy struct {
		Installation string `json:"installation"`
	}
	err := errors.Join(
		field(entry, "policy", into(&policy)),
		field(entry, "version", into(&pkg.Version)),
		field(entry, "description", into(&pkg.Description)),
		field(entry, "strict", into(&strict)),
	)
	if err == nil && pkg.Version != "" && !ValidName(pkg.Version) {
		return pkg, unsafeError{"version", pkg.Version}
	}
	if err != nil {
		pkg.Unavailable = "marketplace entry: " + err.Error()
		return pkg, nil
	}
	if policy.Installation == "NOT_AVAILABLE" {
		pkg.Unavailable = `the marketplace says "policy.installation": "NOT_AVAILABLE"`
		return pkg, nil
	}
	sub, err := packageRoot(root, dir, pluginRoot, entry["source"], fetch, local, &pkg)
	if err != nil {
		return pkg, err
	}
	if sub == nil {
		return pkg, nil
	}
	defer func() { _ = sub.Close() }() // reason: the folder was only read

	read := pkg
	err = readPackage(sub.FS(), market, entry, strict, &pkg)
	var unsafe unsafeError
	if errors.As(err, &unsafe) {
		return pkg, err
	}
	if err != nil {
		return Package{Name: name, Version: read.Version, Description: read.Description, Origin: read.Origin,
			Unavailable: err.Error()}, nil
	}
	return pkg, nil
}

// openOwn opens a package of the marketplace: its copy when it has one, and else its folder.
func openOwn(root *os.Root, pkg *Package, local Local) (sub *os.Root, err error) {
	var folder string
	if local != nil {
		if folder, err = local(pkg.Name, pkg.Dir); err != nil {
			return nil, err
		}
	}
	if folder != "" {
		sub, err = os.OpenRoot(folder)
	} else {
		sub, err = root.OpenRoot(pkg.Dir)
	}
	if err != nil {
		return nil, fmt.Errorf("open package folder: %w", err)
	}
	return sub, nil
}

// packageRoot opens the folder of a package. It gives none, and no error, when the package is not available.
func packageRoot(
	root *os.Root, dir, pluginRoot string, source jsontext.Value, fetch Fetch, local Local, pkg *Package,
) (_ *os.Root, err error) {
	unavailable := func(why error) (*os.Root, error) {
		// An answer of Git has more than one line.
		pkg.Unavailable = strings.Join(strings.Fields(why.Error()), " ")
		return nil, nil
	}
	if pkg.Origin, err = readOrigin(source); err != nil {
		return unavailable(err)
	}
	if pkg.Origin == nil {
		if pkg.Dir, err = packageDir(dir, pluginRoot, source); err != nil {
			return unavailable(err)
		}
		return openOwn(root, pkg, local)
	}
	if fetch == nil {
		return unavailable(errors.New("the package is in another repository, which was not read"))
	}
	folder, err := fetch(pkg.Name, pkg.Origin)
	if err != nil {
		return unavailable(err)
	}
	sub, err := os.OpenRoot(folder)
	if err != nil {
		return nil, fmt.Errorf("open package folder: %w", err)
	}
	return sub, nil
}

// packageDir returns the folder of a relative source, with links resolved inside the marketplace.
func packageDir(dir, pluginRoot string, raw jsontext.Value) (string, error) {
	source, err := sourcePath(raw)
	if err != nil {
		return "", err
	}
	rel := source
	switch {
	case source == "." || strings.HasPrefix(source, "./"):
	case pluginRoot != "" && source != "" && !strings.Contains(source, "/"):
		rel = pluginRoot + "/" + source
	default:
		return "", fmt.Errorf("source %q must start with \"./\"", source)
	}
	if strings.Contains(rel, `\`) || slices.Contains(strings.Split(rel, "/"), "..") || path.IsAbs(rel) {
		return "", fmt.Errorf("source %q leaves the marketplace", source)
	}
	base, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("resolve marketplace folder: %w", err)
	}
	real, err := filepath.EvalSymlinks(filepath.Join(base, filepath.FromSlash(path.Clean(rel))))
	if err != nil {
		return "", fmt.Errorf("source %q is not a folder in the marketplace", source)
	}
	inside, err := filepath.Rel(base, real)
	if err != nil || !filepath.IsLocal(inside) {
		return "", fmt.Errorf("source %q leaves the marketplace", source)
	}
	if info, err := os.Stat(real); err != nil || !info.IsDir() {
		return "", fmt.Errorf("source %q is not a folder in the marketplace", source)
	}
	return filepath.ToSlash(inside), nil
}

// sourcePath reads a source that names a folder of the marketplace, as a text or as an object of Codex.
func sourcePath(raw jsontext.Value) (string, error) {
	var source string
	if json.Unmarshal(raw, &source) == nil {
		return source, nil
	}
	var other struct {
		Source string `json:"source"`
		Path   string `json:"path"`
	}
	if err := json.Unmarshal(raw, &other); err != nil || other.Source == "" {
		return "", errors.New("the source is missing or has an unknown form")
	}
	if other.Source != "local" {
		return "", fmt.Errorf("source kind %q is not supported yet", other.Source)
	}
	return other.Path, nil
}

func readObject(fsys fs.FS, file string) (object, error) {
	data, err := fs.ReadFile(fsys, file)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", file, err)
	}
	var value object
	if err := json.Unmarshal(data, &value); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if value == nil {
		return nil, fmt.Errorf("%s: not a JSON object", file)
	}
	return value, nil
}

func field(from object, key string, decode func(jsontext.Value) error) error {
	raw, ok := from[key]
	if !ok {
		return nil
	}
	if err := decode(raw); err != nil {
		return fmt.Errorf("%q: %w", key, err)
	}
	return nil
}

func into(target any) func(jsontext.Value) error {
	return func(raw jsontext.Value) error { return json.Unmarshal(raw, target) }
}

func requiredName(from object, key string) (string, error) {
	var name string
	if err := field(from, key, into(&name)); err != nil {
		return "", err
	}
	if !ValidName(name) {
		return "", unsafeError{"name", name}
	}
	return name, nil
}

func person(raw jsontext.Value) (string, error) {
	var name string
	if json.Unmarshal(raw, &name) == nil {
		return name, nil
	}
	var value struct {
		Name string `json:"name"`
	}
	err := json.Unmarshal(raw, &value)
	return value.Name, err
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// compact gives a declaration one form, so that a parsed and a stored marketplace are equal.
func compact(raw jsontext.Value) jsontext.Value {
	value := raw.Clone()
	if err := value.Compact(); err != nil {
		return raw // reason: it was already decoded, so this cannot happen
	}
	return value
}
