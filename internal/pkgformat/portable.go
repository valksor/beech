package pkgformat

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unicode"
)

// The Agent Plugins format, https://agent-plugins.org, in the versions 1.0.0 and 1.1.0.
const (
	portableFile    = "plugin.json"
	serversFile     = "mcp.json"
	rootHooksFile   = "hooks.json"
	schemaPrefix    = "https://agent-plugins.org/schemas/"
	version10       = "1.0.0"
	version11       = "1.1.0"
	openAINamespace = "com.openai"
)

var (
	openAIKeys     = []string{"hooks", "apps", "onboardingSkill", "interface"}
	portableEvents = []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop"}
	portableName   = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,62}[a-z0-9])?$`)
	headerName     = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")
)

// portable reads the manifest of an Agent Plugins package and returns the manifests that stay unread.
// It leaves only the OpenAI settings as a source, because nothing else can declare a component here.
func (r *reader) portable(manifest, entry object, market string, others []string) ([]string, error) {
	namespaces, err := r.portableManifest(manifest)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", portableFile, err)
	}
	metadata := object{}
	for _, key := range []string{"name", "version", "description", "author", "license"} {
		if value, ok := manifest[key]; ok {
			metadata[key] = value
		}
	}
	r.sources = []source{{portableFile, metadata}, {"", entry}}
	if err := r.readSources(market); err != nil {
		return nil, err
	}
	settings, others := r.openAISettings(namespaces, others)
	r.sources = []source{settings}
	return others, nil
}

// portableManifest checks the manifest, sets the version of the format and returns the extension namespaces.
func (r *reader) portableManifest(manifest object) (object, error) {
	var err error
	if r.spec, err = specVersion(manifest["$schema"]); err != nil {
		return nil, err
	}
	rules := map[string]rule{
		"$schema": isText, "name": isPortableName, "version": isText, "description": isText,
		"author":   closed("", map[string]rule{"name": isText, "email": isText, "url": isText}),
		"homepage": isText, "repository": isText, "license": isText, "keywords": listOf(isText),
	}
	if r.spec == version11 {
		rules["displayName"], rules["privacyPolicyUrl"], rules["termsOfServiceUrl"] = isText, isText, isText
	}
	if _, ok := manifest["name"]; !ok {
		return nil, errors.New(`"name" is missing`)
	}
	namespaces := object{}
	for _, key := range sortedKeys(manifest) {
		check, permitted := rules[key]
		switch {
		case key == "extensions":
			value, err := asObject(manifest[key])
			switch {
			case err == nil:
				namespaces = value
			case r.spec == version10:
				r.add(r.component("ignored-key", key, portableFile, manifest[key]))
			default:
				return nil, fmt.Errorf("%q: %w", key, err)
			}
		case !permitted:
			r.add(r.component("unknown-key", key, portableFile, manifest[key]))
		default:
			if err := check(manifest[key]); err != nil {
				return nil, fmt.Errorf("%q: %w", key, err)
			}
		}
	}
	return namespaces, nil
}

func specVersion(schema jsontext.Value) (string, error) {
	address, _ := text(schema)
	version, file, _ := strings.Cut(strings.TrimPrefix(address, schemaPrefix), "/")
	if version != version10 && version != version11 {
		return "", fmt.Errorf("the Agent Plugins version %q is not supported", version)
	}
	if file != "plugin.schema.json" {
		return "", fmt.Errorf(`"$schema": %q is not the schema of a manifest`, address)
	}
	return version, nil
}

// openAISettings takes the settings of Codex from the manifest, or from the overlay when the manifest has none.
// The two are never merged.
func (r *reader) openAISettings(namespaces object, others []string) (source, []string) {
	settings := source{portableFile, object{}}
	inline, err := asObject(namespaces[openAINamespace])
	for _, name := range sortedKeys(namespaces) {
		if name != openAINamespace || err != nil {
			r.add(r.component("extension", name, portableFile, namespaces[name]))
		}
	}
	if err == nil {
		for _, key := range sortedKeys(inline) {
			if slices.Contains(openAIKeys, key) {
				settings.data[key] = inline[key]
			} else {
				r.add(r.component("unknown-key", key, portableFile, inline[key]))
			}
		}
		return settings, others
	}
	if !slices.Contains(others, codexManifest) {
		return settings, others
	}
	others = slices.DeleteFunc(others, func(file string) bool { return file == codexManifest })
	overlay, ok := r.readFile(codexManifest)
	if !ok {
		return settings, others
	}
	settings.file = codexManifest
	for _, key := range sortedKeys(overlay) {
		switch {
		case slices.Contains(openAIKeys, key):
			settings.data[key] = overlay[key]
		case slices.Contains([]string{"name", "version", "description", "author", "license"}, key),
			slices.Contains(describing, key):
		case isComponentKey(key) || key == "dependencies":
			r.add(r.component("ignored-key", key, codexManifest, overlay[key]))
		default:
			r.add(r.component("unknown-key", key, codexManifest, overlay[key]))
		}
	}
	return settings, others
}

// portableContent reads a component file, which has only "$schema" and one object. A bad file is listed.
func (r *reader) portableContent(file, key string) (object, bool) {
	if found, err := exists(r.fsys, file); err != nil {
		r.broken("broken-file", file, file, err)
		return nil, false
	} else if !found {
		return nil, false
	}
	top, ok := r.readFile(file)
	if !ok {
		return nil, false
	}
	want := schemaPrefix + r.spec + "/" + strings.TrimSuffix(file, ".json") + ".schema.json"
	var content object
	err := checkKeys(top, "$schema", map[string]rule{
		"$schema": func(raw jsontext.Value) error {
			if got, _ := text(raw); got != want {
				return fmt.Errorf("must be %q, the version of the manifest", want)
			}
			return nil
		},
		key: func(raw jsontext.Value) (err error) { content, err = asObject(raw); return },
	})
	if err == nil && content == nil {
		err = fmt.Errorf("%q is missing", key)
	}
	if err != nil {
		r.broken("broken-file", file, file, err)
		return nil, false
	}
	return content, true
}

// portableServers adds the MCP servers. Each one is checked alone, so that a bad one does not stop the others.
func (r *reader) portableServers() {
	if r.isFile(claudeServersFile) {
		r.unread(claudeServersFile)
	}
	servers, ok := r.portableContent(serversFile, "mcpServers")
	if !ok {
		return
	}
	for _, name := range sortedKeys(servers) {
		if err := r.checkServer(servers[name]); err != nil {
			r.broken("broken-server", name, serversFile, err)
			continue
		}
		r.add(r.component("mcp-server", name, serversFile, servers[name]))
	}
}

func (r *reader) checkServer(raw jsontext.Value) error {
	server, err := asObject(raw)
	if err != nil {
		return err
	}
	var required string
	rules := map[string]rule{"type": isText}
	switch kind, _ := text(server["type"]); kind {
	case "stdio":
		required = "command"
		rules["command"], rules["args"], rules["env"], rules["cwd"] = r.checkCommand, listOf(isText), checkEnv, r.checkDir
	case "streamable-http", "sse":
		required = "url"
		rules["url"], rules["headers"] = checkURL, checkHeaders
	default:
		return errors.New(`"type" must be "stdio", "streamable-http" or "sse"`)
	}
	// Only 1.1.0 defines this key for a server, but the examples of Codex use it with 1.0.0.
	rules["extensions"] = objectOf(isObject)
	return checkKeys(server, required, rules)
}

// portableHooks lists each handler as its own kind, because its input and answer differ from the hooks of Claude.
func (r *reader) portableHooks() {
	events, ok := r.portableContent(rootHooksFile, "hooks")
	if !ok {
		return
	}
	handler := closed("command", map[string]rule{
		"command": r.checkCommand, "args": listOf(isText), "extensions": objectOf(isObject),
	})
	for _, event := range sortedKeys(events) {
		var handlers []jsontext.Value
		switch {
		case !slices.Contains(portableEvents, event):
			r.broken("broken-hook", event, rootHooksFile, errors.New("the event is not known"))
		case events[event].Kind() != '[' || json.Unmarshal(events[event], &handlers) != nil || len(handlers) == 0:
			r.broken("broken-hook", event, rootHooksFile, errors.New("the value is not a list with entries"))
		default:
			for _, declaration := range handlers {
				if err := handler(declaration); err != nil {
					r.broken("broken-hook", event, rootHooksFile, err)
					continue
				}
				r.add(r.component("portable-hook", event, rootHooksFile, declaration))
			}
		}
	}
}

// checkCommand accepts one program: a name that is looked up, or a file of the package.
func (r *reader) checkCommand(raw jsontext.Value) error {
	command, _ := text(raw)
	switch {
	case strings.HasPrefix(command, "./"):
		return r.checkInside(command)
	case command == "" || command == "." || command == ".." ||
		strings.ContainsFunc(command, func(c rune) bool { return c == '/' || c == '\\' || unicode.IsSpace(c) }):
		return errors.New(`must be the name of a program, or a path that starts with "./"`)
	}
	return nil
}

func (r *reader) checkDir(raw jsontext.Value) error {
	dir, _ := text(raw)
	if rest, ok := strings.CutPrefix(dir, "${PLUGIN_ROOT}"); ok && (rest == "" || rest[0] == '/') {
		return r.checkInside("." + rest)
	}
	if rest, ok := strings.CutPrefix(dir, "${PLUGIN_DATA}"); ok && (rest == "" || rest[0] == '/') {
		return checkParts(rest) // reason: the data folder has no content yet that could be checked
	}
	if strings.HasPrefix(dir, "./") {
		return r.checkInside(dir)
	}
	return errors.New(`must start with "./", "${PLUGIN_ROOT}" or "${PLUGIN_DATA}"`)
}

// checkInside refuses a path that leaves the package. The path need not exist.
func (r *reader) checkInside(name string) error {
	if err := checkParts(name); err != nil {
		return err
	}
	if _, err := exists(r.fsys, path.Clean("./"+name)); err != nil {
		return fmt.Errorf("the path %q cannot be used: %w", name, err)
	}
	return nil
}

// checkParts refuses each "..", also one that would stay inside, as for the other declared paths.
func checkParts(name string) error {
	if strings.Contains(name, `\`) || slices.Contains(strings.Split(name, "/"), "..") {
		return fmt.Errorf("the path %q can leave its folder", name)
	}
	return nil
}

// exists reports whether a file is there. A parent that is a file holds no file either.
func exists(fsys fs.FS, name string) (bool, error) {
	_, err := fs.Stat(fsys, name)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return false, nil
	}
	return false, fmt.Errorf("find %s: %w", name, err)
}

// rule says why a value is not permitted.
type rule func(jsontext.Value) error

// text reads a JSON string. A null is none, although it decodes into one.
func text(raw jsontext.Value) (string, bool) {
	var value string
	if raw.Kind() != '"' || json.Unmarshal(raw, &value) != nil {
		return "", false
	}
	return value, true
}

func isText(raw jsontext.Value) error {
	if _, ok := text(raw); !ok {
		return errors.New("must be a text")
	}
	return nil
}

func asObject(raw jsontext.Value) (object, error) {
	var value object
	if raw.Kind() != '{' || json.Unmarshal(raw, &value) != nil {
		return nil, errors.New("must be an object")
	}
	return value, nil
}

func isObject(raw jsontext.Value) error {
	_, err := asObject(raw)
	return err
}

func listOf(item rule) rule {
	return func(raw jsontext.Value) error {
		var list []jsontext.Value
		if raw.Kind() != '[' || json.Unmarshal(raw, &list) != nil {
			return errors.New("must be a list")
		}
		for index, value := range list {
			if err := item(value); err != nil {
				return fmt.Errorf("entry %d: %w", index, err)
			}
		}
		return nil
	}
}

func objectOf(item rule) rule {
	return func(raw jsontext.Value) error {
		value, err := asObject(raw)
		if err != nil {
			return err
		}
		for _, key := range sortedKeys(value) {
			if err := item(value[key]); err != nil {
				return fmt.Errorf("%q: %w", key, err)
			}
		}
		return nil
	}
}

// checkKeys accepts an object that has the required key, when one is named, and only keys with a rule.
func checkKeys(value object, required string, rules map[string]rule) error {
	if _, ok := value[required]; required != "" && !ok {
		return fmt.Errorf("%q is missing", required)
	}
	for _, key := range sortedKeys(value) {
		check, ok := rules[key]
		if !ok {
			return fmt.Errorf("%q is not a permitted key", key)
		}
		if err := check(value[key]); err != nil {
			return fmt.Errorf("%q: %w", key, err)
		}
	}
	return nil
}

func closed(required string, rules map[string]rule) rule {
	return func(raw jsontext.Value) error {
		value, err := asObject(raw)
		if err != nil {
			return err
		}
		return checkKeys(value, required, rules)
	}
}

func isPortableName(raw jsontext.Value) error {
	name, _ := text(raw)
	if !portableName.MatchString(name) || strings.Contains(name, "--") || strings.Contains(name, "..") {
		return fmt.Errorf("%q is not a plugin name: use 1 to 64 of a-z, 0-9, '-' and '.', "+
			"with a letter or digit at both ends, and without \"--\" and \"..\"", name)
	}
	return nil
}

func checkEnv(raw jsontext.Value) error {
	if err := objectOf(isText)(raw); err != nil {
		return err
	}
	value, err := asObject(raw)
	for _, reserved := range []string{"PLUGIN_ROOT", "PLUGIN_DATA"} {
		if _, ok := value[reserved]; ok {
			return fmt.Errorf("%q is set by the client and not by a package", reserved)
		}
	}
	return err
}

func checkURL(raw jsontext.Value) error {
	value, _ := text(raw)
	return CheckURL(value)
}

// CheckURL accepts the address of a server. Its reason does not repeat it, because an address can hold a password.
func CheckURL(value string) error {
	address, err := url.Parse(value)
	if err == nil && address.User == nil && !strings.Contains(value, "#") {
		host := address.Hostname()
		ip := net.ParseIP(host)
		if host != "" && (address.Scheme == "https" ||
			address.Scheme == "http" && (host == "localhost" || ip != nil && ip.IsLoopback())) {
			return nil
		}
	}
	return errors.New("must be an absolute https URL, or an http URL of this computer, " +
		"without a user name and a fragment")
}

func checkHeaders(raw jsontext.Value) error {
	headers, err := asObject(raw)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, name := range sortedKeys(headers) {
		value, ok := text(headers[name])
		switch {
		case !headerName.MatchString(name):
			return fmt.Errorf("%q is not a header name", name)
		case !ok || strings.ContainsFunc(value, func(c rune) bool { return c != '\t' && unicode.IsControl(c) }):
			return fmt.Errorf("the header %q has no valid value", name)
		case seen[strings.ToLower(name)]:
			return fmt.Errorf("the header %q is there twice", name)
		}
		seen[strings.ToLower(name)] = true
	}
	return nil
}
