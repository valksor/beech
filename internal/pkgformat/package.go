package pkgformat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
)

// reader collects one package. sources are the manifest, when it exists, and then the marketplace entry.
// In the Agent Plugins layout they become the OpenAI settings after the metadata is read.
type reader struct {
	fsys    fs.FS
	pkg     *Package
	sources []source
	// spec is the Agent Plugins version of the manifest.
	spec string
}

type source struct {
	file string // empty for the marketplace entry
	data object
}

type declared struct {
	file  string
	value jsontext.Value
}

var componentKinds = map[string]string{
	"hooks": "hook", "mcpServers": "mcp-server", "lspServers": "lsp-server", "userConfig": "user-config",
	"channels": "channel", "outputStyles": "output-style", "workflows": "workflow", "themes": "theme",
	"monitors": "monitor", "experimental": "experimental", "types": "module",
}

var entryOnly = []string{
	"source", "strict", "category", "tags", "relevance", "headers", "headersHelper", "policy", "interface",
}

var describing = []string{
	"$schema", "displayName", "homepage", "repository", "keywords", "metadata", "icon", "documentationUrl",
	"supportUrl", "privacyPolicyUrl", "termsOfServiceUrl", "defaultEnabled", "engines", "network",
}

// conflicting are the keys that an entry with "strict": false cannot have when the package has a plugin.json.
var conflicting = []string{"commands", "agents", "skills", "hooks", "outputStyles", "themes"}

func conflict(entry object) error {
	for _, key := range conflicting {
		if _, ok := entry[key]; ok {
			return fmt.Errorf("the marketplace entry has \"strict\": false and %q, and the package has a plugin.json: "+
				"Claude Code refuses both together", key)
		}
	}
	return nil
}

func readPackage(fsys fs.FS, market string, entry object, strict bool, pkg *Package) error {
	r := &reader{fsys: fsys, pkg: pkg}
	manifest, others, err := r.manifest()
	if err != nil {
		return err
	}
	if !strict && manifest.file == manifestFile {
		if err := conflict(entry); err != nil {
			return err
		}
	}
	if pkg.Layout == LayoutAgentPlugins {
		others, err = r.portable(manifest.data, entry, market, others)
	} else {
		if manifest.file != "" {
			r.sources = append(r.sources, manifest)
		}
		r.sources = append(r.sources, source{"", entry})
		err = r.readSources(market)
	}
	if err != nil {
		return err
	}
	for _, file := range others {
		r.unread(file)
	}
	for _, step := range []func() error{r.skills, r.commands, r.agents, r.hooks, r.servers, r.others} {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// manifest chooses the file that describes the package, and sets the layout. It also returns the other ones.
// Claude is first, because it declares the most kinds.
func (r *reader) manifest() (chosen source, others []string, err error) {
	for _, file := range []string{manifestFile, portableFile, codexManifest} {
		found, err := exists(r.fsys, file)
		if err != nil {
			return chosen, nil, err
		}
		if !found {
			continue
		}
		if chosen.file != "" {
			others = append(others, file)
			continue
		}
		data, err := readObject(r.fsys, file)
		if file == portableFile {
			// Other tools use this name too, so only the schema says that the file is of this format.
			if schema, ok := text(data["$schema"]); err != nil || !ok || !strings.HasPrefix(schema, schemaPrefix) {
				others = append(others, file)
				continue
			}
		}
		if err != nil {
			return chosen, nil, err
		}
		chosen = source{file, data}
	}
	switch chosen.file {
	case portableFile:
		r.pkg.Layout = LayoutAgentPlugins
	case codexManifest:
		r.pkg.Layout = layoutCodex
	}
	return chosen, others, nil
}

func (r *reader) readSources(market string) error {
	for _, from := range r.sources {
		if err := r.metadata(from, market); err != nil {
			return fmt.Errorf("%s: %w", from.label(), err)
		}
	}
	r.unknownKeys()
	return nil
}

func (s source) label() string {
	if s.file == "" {
		return "marketplace entry"
	}
	return s.file
}

// metadata reads the manifest first. Its version wins, and the entry wins for what a person reads.
func (r *reader) metadata(from source, market string) error {
	isEntry := from.file == ""
	var name, version, description, license, author string
	var dependencies []jsontext.Value
	err := errors.Join(
		field(from.data, "name", into(&name)),
		field(from.data, "version", into(&version)),
		field(from.data, "description", into(&description)),
		field(from.data, "license", into(&license)),
		field(from.data, "author", func(v jsontext.Value) (err error) { author, err = person(v); return }),
		field(from.data, "dependencies", into(&dependencies)),
	)
	if err != nil {
		return err
	}
	if name != "" && !ValidName(name) {
		return unsafeError{"name", name}
	}
	if version != "" && !ValidName(version) {
		return unsafeError{"version", version}
	}
	if name != "" && name != r.pkg.Name {
		r.add(Component{Kind: "other-name", Name: name, File: from.file})
	}
	// The entry version is already set, and the manifest version wins.
	if !isEntry && version != "" {
		r.pkg.Version = version
	}
	if description != "" {
		r.pkg.Description = description
	}
	if license != "" {
		r.pkg.License = license
	}
	if author != "" {
		r.pkg.Author = author
	}
	for _, raw := range dependencies {
		dependency, err := parseDependency(raw, market)
		if err != nil {
			return fmt.Errorf("\"dependencies\": %w", err)
		}
		if !slices.Contains(r.pkg.Dependencies, dependency) {
			r.pkg.Dependencies = append(r.pkg.Dependencies, dependency)
		}
	}
	return nil
}

func parseDependency(raw jsontext.Value, market string) (Dependency, error) {
	var value Dependency
	var text string
	if json.Unmarshal(raw, &text) == nil {
		value.Name, value.Marketplace, _ = strings.Cut(text, "@")
	} else if err := json.Unmarshal(raw, &value); err != nil {
		return value, err
	}
	if value.Marketplace == "" {
		value.Marketplace = market
	}
	if !ValidName(value.Name) || !ValidName(value.Marketplace) {
		return value, fmt.Errorf("%q is not a package name", value.Name+"@"+value.Marketplace)
	}
	return value, nil
}

func (r *reader) unknownKeys() {
	for _, from := range r.sources {
		isEntry := from.file == ""
		for _, key := range sortedKeys(from.data) {
			switch {
			case isEntry && r.pkg.Layout == LayoutAgentPlugins && isComponentKey(key):
				r.add(r.component("ignored-key", key, from.file, from.data[key]))
			case slices.Contains([]string{"name", "version", "description", "author", "license", "dependencies",
				"skills", "commands", "agents"}, key):
			case r.pkg.Layout == layoutCodex && slices.Contains(openAIKeys, key):
			case isEntry && slices.Contains(entryOnly, key), slices.Contains(describing, key):
			case isEntry && r.ignoredInEntry(key):
				r.add(r.component("ignored-key", key, from.file, from.data[key]))
			case componentKinds[key] != "":
			default:
				r.add(r.component("unknown-key", key, from.file, from.data[key]))
			}
		}
	}
}

// isComponentKey is true for the keys with which a manifest or an entry of Claude Code declares components.
func isComponentKey(key string) bool {
	return componentKinds[key] != "" || slices.Contains([]string{"skills", "commands", "agents"}, key)
}

// ignoredInEntry is true for the keys that Claude Code reads from the entry only without a plugin.json.
func (r *reader) ignoredInEntry(key string) bool {
	return len(r.sources) > 1 && slices.Contains([]string{"mcpServers", "lspServers", "userConfig", "channels"}, key)
}

func (r *reader) add(component Component) {
	r.pkg.Components = append(r.pkg.Components, component)
}

// unread lists a file that another client could read, so that a person knows that Beech did not.
func (r *reader) unread(file string) { r.add(r.component("unread-file", file, file, nil)) }

// broken lists a declaration that is refused, with the reason instead of its text.
func (r *reader) broken(kind, name, file string, reason error) {
	component := r.component(kind, name, file, nil)
	component.Declaration, _ = json.Marshal(reason.Error()) // reason: a text always encodes
	r.add(component)
}

// component describes a declaration. The digest is of its file, so that a host can check what it reads.
func (r *reader) component(kind, name, file string, declaration jsontext.Value) Component {
	result := Component{Kind: kind, Name: name, File: file}
	if declaration != nil {
		result.Declaration = compact(declaration)
	}
	data := []byte(result.Declaration)
	if file != "" {
		content, err := fs.ReadFile(r.fsys, file)
		if err != nil {
			return result // reason: the store refuses a link that cannot be read, and no digest is the report
		}
		data = content
	}
	sum := sha256.Sum256(data)
	result.Digest = hex.EncodeToString(sum[:])
	return result
}

// has reports whether a source sets a component key. An empty list also replaces a default folder.
func (r *reader) has(key string) bool {
	return slices.ContainsFunc(r.sources, func(s source) bool { _, ok := s.data[key]; return ok })
}

func (r *reader) declared(key string) []declared {
	var result []declared
	for _, from := range r.sources {
		raw, ok := from.data[key]
		if !ok || (from.file == "" && r.ignoredInEntry(key)) {
			continue
		}
		var list []jsontext.Value
		if raw.Kind() != '[' || json.Unmarshal(raw, &list) != nil {
			list = []jsontext.Value{raw}
		}
		for _, value := range list {
			result = append(result, declared{from.file, value})
		}
	}
	return result
}

// inside cleans a relative path of something that the package has.
func (r *reader) inside(text string) (string, bool) {
	clean := path.Clean(text)
	relative := text == "." || strings.HasPrefix(text, "./")
	if !relative || strings.Contains(text, `\`) || slices.Contains(strings.Split(text, "/"), "..") {
		return "", false
	}
	_, err := fs.Stat(r.fsys, clean)
	return clean, err == nil
}

// path checks a declared path. It reports a bad one as a component and returns false.
func (r *reader) path(from declared) (string, bool) {
	var text string
	if json.Unmarshal(from.value, &text) == nil {
		if clean, ok := r.inside(text); ok {
			return clean, true
		}
	}
	r.add(r.component("bad-path", string(compact(from.value)), from.file, nil))
	return "", false
}

func (r *reader) isDir(name string) bool {
	info, err := fs.Stat(r.fsys, name)
	return err == nil && info.IsDir()
}

func (r *reader) isFile(name string) bool {
	info, err := fs.Stat(r.fsys, name)
	return err == nil && info.Mode().IsRegular()
}

// walk visits each file below dir. It does not follow a link to a folder, because links can form loops.
func (r *reader) walk(dir string, visit func(file string, folderLink bool)) error {
	entries, err := fs.ReadDir(r.fsys, dir)
	if err != nil {
		return fmt.Errorf("read folder %q: %w", dir, err)
	}
	for _, entry := range entries {
		name := path.Join(dir, entry.Name())
		if entry.IsDir() {
			if err := r.walk(name, visit); err != nil {
				return err
			}
			continue
		}
		visit(name, entry.Type()&fs.ModeSymlink != 0 && r.isDir(name))
	}
	return nil
}
