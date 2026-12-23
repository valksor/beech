package pkgformat

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"path"
	"strings"
)

const hooksFile = "hooks/hooks.json"

// readFile reads a JSON file that declares components. A broken one is listed, and the package stays usable.
func (r *reader) readFile(file string) (object, bool) {
	value, err := readObject(r.fsys, file)
	if err != nil {
		component := r.component("broken-file", file, file, nil)
		component.Declaration, _ = json.Marshal(err.Error()) // reason: a text always encodes
		r.add(component)
		return nil, false
	}
	return value, true
}

// hooks adds one component for each matcher group. The default file and the declared ones all count.
func (r *reader) hooks() error {
	read := map[string]bool{}
	fromFile := func(file string) {
		if read[file] {
			return
		}
		read[file] = true
		top, ok := r.readFile(file)
		if !ok {
			return
		}
		for _, key := range sortedKeys(top) {
			switch key {
			case "description":
			case "hooks":
				r.events(file, top[key])
			default:
				r.add(r.component("unknown-key", key, file, top[key]))
			}
		}
	}
	if r.isFile(hooksFile) {
		fromFile(hooksFile)
	}
	for _, from := range r.declared("hooks") {
		if from.value.Kind() == '{' {
			r.events(from.file, from.value)
		} else if file, ok := r.path(from); ok {
			fromFile(file)
		}
	}
	return nil
}

func (r *reader) events(file string, raw jsontext.Value) {
	var events object
	if err := json.Unmarshal(raw, &events); err != nil {
		r.add(r.component("hook", "hooks", file, raw))
		return
	}
	for _, event := range sortedKeys(events) {
		var groups []jsontext.Value
		if err := json.Unmarshal(events[event], &groups); err != nil {
			r.add(r.component("hook", event, file, events[event]))
			continue
		}
		for _, group := range groups {
			var value struct {
				Matcher string `json:"matcher"`
			}
			name := event
			if json.Unmarshal(group, &value) == nil && value.Matcher != "" {
				name += " " + value.Matcher
			}
			r.add(r.component("hook", name, file, group))
		}
	}
}

// servers adds the MCP and LSP servers. A later declaration of a name replaces an earlier one.
func (r *reader) servers() error {
	r.serverKind("mcpServers", ".mcp.json", "mcpServers")
	r.serverKind("lspServers", ".lsp.json", "")
	return nil
}

func (r *reader) serverKind(key, defaultFile, wrapper string) {
	kind := componentKinds[key]
	byName := map[string]Component{}
	take := func(file string, servers object) {
		if inner, ok := servers[wrapper]; ok && wrapper != "" {
			var unwrapped object
			if json.Unmarshal(inner, &unwrapped) == nil {
				servers = unwrapped
			}
		}
		for name, declaration := range servers {
			byName[name] = r.component(kind, name, file, declaration)
		}
	}
	if r.isFile(defaultFile) {
		if servers, ok := r.readFile(defaultFile); ok {
			take(defaultFile, servers)
		}
	}
	for _, from := range r.declared(key) {
		var inline object
		if from.value.Kind() == '{' && json.Unmarshal(from.value, &inline) == nil {
			take(from.file, inline)
			continue
		}
		var text string
		if json.Unmarshal(from.value, &text) == nil &&
			(strings.Contains(text, "://") || path.Ext(text) == ".mcpb" || path.Ext(text) == ".dxt") {
			r.add(r.component("mcp-bundle", text, from.file, nil))
			continue
		}
		if file, ok := r.path(from); ok {
			if servers, ok := r.readFile(file); ok {
				take(file, servers)
			}
		}
	}
	for _, name := range sortedKeys(byName) {
		r.add(byName[name])
	}
}

// others adds the components that have no own reader, from the manifest and from their default places.
func (r *reader) others() error {
	for _, from := range r.declared("userConfig") {
		var options object
		if err := json.Unmarshal(from.value, &options); err != nil {
			r.add(r.component("user-config", "userConfig", from.file, from.value))
			continue
		}
		for _, name := range sortedKeys(options) {
			r.add(r.component("user-config", name, from.file, options[name]))
		}
	}
	for _, key := range []string{"channels", "outputStyles", "workflows", "themes", "monitors", "experimental", "types"} {
		for _, from := range r.declared(key) {
			r.add(r.component(componentKinds[key], key, from.file, from.value))
		}
	}
	for _, file := range []string{"monitors/monitors.json", "settings.json"} {
		if r.isFile(file) {
			kind := "monitor"
			if file == "settings.json" {
				kind = "settings"
			}
			r.add(r.component(kind, file, file, nil))
		}
	}
	folders := []struct{ dir, kind string }{
		{"bin", "program"}, {"output-styles", "output-style"}, {"themes", "theme"}, {"workflows", "workflow"},
	}
	for _, folder := range folders {
		if !r.isDir(folder.dir) {
			continue
		}
		err := r.walk(folder.dir, func(file string, _ bool) {
			r.add(r.component(folder.kind, strings.TrimPrefix(file, folder.dir+"/"), file, nil))
		})
		if err != nil {
			return err
		}
	}
	return nil
}
