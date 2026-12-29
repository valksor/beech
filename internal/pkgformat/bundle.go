package pkgformat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

const (
	// KindBundle is the kind of an MCP bundle that gives no server. Its declaration is the reason, once Beech tried.
	KindBundle = "mcp-bundle"
	// BundlesFolder is where the store puts the files of the MCP bundles in the copy of a package.
	BundlesFolder = ".beech-bundles"
	// BundleManifest is the file that each bundle has.
	BundleManifest = "manifest.json"

	bundles = "MCP bundles"
)

// BundleFolder is the folder of a bundle in the copy of its package. name is how the package names the bundle.
func BundleFolder(name string) string {
	sum := sha256.Sum256([]byte(name))
	return BundlesFolder + "/" + hex.EncodeToString(sum[:8])
}

// isBundle reports whether a text of "mcpServers" names a bundle and not a file with declarations.
func isBundle(text string) bool {
	return strings.Contains(text, "://") || path.Ext(text) == ".mcpb" || path.Ext(text) == ".dxt"
}

// BundleProblem is the declaration of a bundle that gives no server.
func BundleProblem(why error) jsontext.Value {
	result, _ := json.Marshal(strings.Join(strings.Fields(why.Error()), " ")) // reason: a text always encodes
	return result
}

// UntriedBundle reports whether the component is a bundle that Beech did not try to open for this snapshot.
func (c Component) UntriedBundle() bool { return c.Kind == KindBundle && c.Declaration == nil }

type bundleManifest struct {
	Name   string `json:"name"`
	Server struct {
		Type   string        `json:"type"`
		Config *bundleConfig `json:"mcp_config"`
	} `json:"server"`
	Options       object `json:"user_config"`
	Compatibility struct {
		Platforms []string `json:"platforms"`
	} `json:"compatibility"`
}

type bundleConfig struct {
	Command   string                  `json:"command"`
	Args      []string                `json:"args"`
	Env       map[string]string       `json:"env"`
	Overrides map[string]bundleConfig `json:"platform_overrides"`
}

// bundle reads the server of an unpacked bundle, and adds its options. Without the files, it lists the bundle.
func (r *reader) bundle(name, file string) (server Component, ok bool) {
	at := BundleFolder(name) + "/" + BundleManifest
	if !r.isFile(at) {
		r.add(r.component(KindBundle, name, file, nil))
		return server, false
	}
	server, options, err := r.openBundle(BundleFolder(name), at)
	if err != nil {
		component := r.component(KindBundle, name, file, nil)
		component.Declaration = BundleProblem(err)
		r.add(component)
		return server, false
	}
	for _, option := range options {
		r.add(option)
	}
	return server, true
}

// openBundle gives the server of a bundle as a package of Claude Code would declare it, and its options.
func (r *reader) openBundle(folder, file string) (server Component, options []Component, err error) {
	top, err := readObject(r.fsys, file)
	if err != nil {
		return server, nil, err
	}
	var manifest bundleManifest
	for key, target := range map[string]any{
		"name": &manifest.Name, "server": &manifest.Server, "user_config": &manifest.Options,
		"compatibility": &manifest.Compatibility,
	} {
		if err := field(top, key, into(target)); err != nil {
			return server, nil, fmt.Errorf("the manifest of the bundle: %w", err)
		}
	}
	platform := bundlePlatform()
	switch {
	case !ValidName(manifest.Name):
		return server, nil, fmt.Errorf("the bundle has the name %q, which no server can have", manifest.Name)
	case len(manifest.Compatibility.Platforms) > 0 && !slices.Contains(manifest.Compatibility.Platforms, platform):
		return server, nil, fmt.Errorf("the bundle is only for %s", strings.Join(manifest.Compatibility.Platforms, ", "))
	case manifest.Server.Config == nil:
		return server, nil, fmt.Errorf("the bundle has no \"mcp_config\", which Beech needs for the type %q",
			manifest.Server.Type)
	}
	config := manifest.Server.Config.on(platform)
	if config.Command == "" {
		return server, nil, errors.New("the bundle names no command")
	}

	// Two bundles of a package can use the same key, so each option has the server in front of it.
	option := func(key string) string {
		key = optionText.ReplaceAllString(manifest.Name+"__"+key, "_")
		if key[0] >= '0' && key[0] <= '9' {
			return "_" + key // reason: no option starts with a digit, and a bundle can
		}
		return key
	}
	fill := bundleFiller(folder, option)
	declaration := map[string]any{"type": "stdio", "command": fill(config.Command)}
	args := make([]string, len(config.Args))
	for i, arg := range config.Args {
		args[i] = fill(arg)
	}
	declaration["args"] = args
	env := map[string]string{}
	for key, value := range config.Env {
		env[key] = fill(value)
	}
	if len(env) > 0 {
		declaration["env"] = env
	}
	data, err := json.Marshal(declaration, json.Deterministic(true))
	if err != nil {
		return server, nil, fmt.Errorf("encode the server of the bundle: %w", err)
	}
	for _, key := range sortedKeys(manifest.Options) {
		options = append(options, r.component(KindOption, option(key), file, filledDefault(manifest.Options[key], fill)))
	}
	return r.component(KindServer, manifest.Name, file, data), options, nil
}

// filledDefault has the folders in the default of an option of a bundle, which can be "${HOME}/Documents".
func filledDefault(declaration jsontext.Value, fill func(string) string) jsontext.Value {
	var keys map[string]any
	if json.Unmarshal(declaration, &keys) != nil {
		return declaration // reason: it is listed as one that cannot be read
	}
	switch value := keys["default"].(type) {
	case string:
		keys["default"] = fill(value)
	case []any:
		for i, one := range value {
			if text, ok := one.(string); ok {
				value[i] = fill(text)
			}
		}
	default:
		return declaration
	}
	data, err := json.Marshal(keys, json.Deterministic(true))
	if err != nil {
		return declaration // reason: what was just read can be encoded
	}
	return data
}

var (
	optionText     = regexp.MustCompile(`[^A-Za-z0-9_]`)
	bundleVariable = regexp.MustCompile(`\$\{([^{}]*)\}`)
)

// bundleFiller writes the variables of a bundle as those of a package.
func bundleFiller(folder string, option func(key string) string) func(string) string {
	// reason: without a home folder, the variable stays, and Beech asks for its value
	home, _ := os.UserHomeDir()
	below := func(name string) string {
		if home == "" {
			return "${HOME}" + name
		}
		return home + name
	}
	return func(text string) string {
		return bundleVariable.ReplaceAllStringFunc(text, func(found string) string {
			switch name := found[2 : len(found)-1]; name {
			case "__dirname":
				return "${CLAUDE_PLUGIN_ROOT}/" + folder
			case "/", "pathSeparator":
				return "/"
			case "HOME":
				return below("")
			case "DESKTOP":
				return below("/Desktop")
			case "DOCUMENTS":
				return below("/Documents")
			case "DOWNLOADS":
				return below("/Downloads")
			default:
				if key, ok := strings.CutPrefix(name, "user_config."); ok {
					return "${user_config." + option(key) + "}"
				}
			}
			return found
		})
	}
}

// bundlePlatform is the name of this system in a bundle.
func bundlePlatform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// on gives the configuration for a platform.
func (c bundleConfig) on(platform string) bundleConfig {
	over := c.Overrides[platform]
	if over.Command != "" {
		c.Command = over.Command
	}
	if over.Args != nil {
		c.Args = over.Args
	}
	env := map[string]string{}
	for _, from := range []map[string]string{c.Env, over.Env} {
		for key, value := range from {
			env[key] = value
		}
	}
	c.Env = env
	return c
}

// BundleProgram is the file of an unpacked bundle that has to be executable, or nothing. An archive can lose the mark.
func BundleProgram(manifest []byte) string {
	var value struct {
		Server struct {
			Type  string `json:"type"`
			Entry string `json:"entry_point"`
		} `json:"server"`
	}
	// reason: a manifest that cannot be read is listed with the reason when the package is read
	if json.Unmarshal(manifest, &value) != nil || value.Server.Type != "binary" {
		return ""
	}
	// It must not name a file of another package.
	if entry := path.Clean(value.Server.Entry); filepath.IsLocal(entry) {
		return entry
	}
	return ""
}
