package pkgformat

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"path"
	"strings"
)

const (
	hooksFile         = "hooks/hooks.json"
	claudeServersFile = ".mcp.json"
)

// readFile reads a JSON file that declares components. A broken one is listed, and the package stays usable.
func (r *reader) readFile(file string) (object, bool) {
	value, err := readObject(r.fsys, file)
	if err != nil {
		r.broken("broken-file", file, file, err)
		return nil, false
	}
	return value, true
}

// hooks adds one component for each matcher group. In the layout of Claude Code the default file and the
// declared ones all count. In the others a declaration replaces the default file.
func (r *reader) hooks() error {
	// The root file of the Agent Plugins format has its own rules, so it is never read as a file of Claude Code.
	portable := r.pkg.Layout == LayoutAgentPlugins && r.spec != version10
	read := map[string]bool{rootHooksFile: portable}
	fromFile := func(file string) {
		if read[file] {
			return
		}
		read[file] = true
		if top, ok := r.readFile(file); ok {
			r.hookObject(file, top)
		}
	}
	if r.isFile(hooksFile) && (r.pkg.Layout == layoutClaude || !r.has("hooks")) {
		fromFile(hooksFile)
	}
	for _, from := range r.declared("hooks") {
		if from.value.Kind() == '{' {
			r.inlineHooks(from)
		} else if file, ok := r.path(from); ok {
			fromFile(file)
		}
	}
	switch {
	case portable:
		r.portableHooks()
	case !read[rootHooksFile] && r.isFile(rootHooksFile):
		r.unread(rootHooksFile)
	}
	r.replaceHooks()
	return nil
}

// replaceHooks marks the hooks of the package for each event that the marketplace entry declares itself. Claude Code
// uses only those of the entry then.
func (r *reader) replaceHooks() {
	if r.pkg.Layout != layoutClaude {
		return
	}
	inEntry := map[string]bool{}
	for _, component := range r.pkg.Components {
		if component.Kind == "hook" && component.File == "" {
			inEntry[component.event()] = true
		}
	}
	for i, component := range r.pkg.Components {
		if component.Kind == "hook" && component.File != "" && inEntry[component.event()] {
			r.pkg.Components[i].Replaced = true
		}
	}
}

// event is that of a hook component, which is named "<Event>" or "<Event> <matcher>".
func (c Component) event() string {
	event, _, _ := strings.Cut(c.Name, " ")
	return event
}

// inlineHooks reads a declaration of events, which can be wrapped as a hooks file is.
func (r *reader) inlineHooks(from declared) {
	if top, err := asObject(from.value); err == nil && top["hooks"].Kind() == '{' {
		r.hookObject(from.file, top)
		return
	}
	r.events(from.file, from.value)
}

func (r *reader) hookObject(file string, top object) {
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
	if r.pkg.Layout == LayoutAgentPlugins {
		r.portableServers()
	} else {
		r.serverKind("mcpServers", claudeServersFile, "mcpServers")
	}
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

// openAI lists the settings that only Codex and ChatGPT read.
func (r *reader) openAI() {
	for _, from := range r.declared("apps") {
		if _, ok := text(from.value); !ok {
			r.add(r.component("app", "apps", from.file, from.value))
		} else if file, ok := r.path(from); ok {
			r.add(r.component("app", "apps", file, nil))
		}
	}
	for _, from := range r.declared("onboardingSkill") {
		r.add(r.component("onboarding-skill", "onboardingSkill", from.file, from.value))
	}
}

// others adds the components that have no own reader, from the manifest and from their default places.
func (r *reader) others() error {
	if r.pkg.Layout != layoutClaude {
		r.openAI()
	}
	for _, from := range r.declared("userConfig") {
		var options object
		if err := json.Unmarshal(from.value, &options); err != nil {
			r.add(r.component(KindOption, "userConfig", from.file, from.value))
			continue
		}
		for _, name := range sortedKeys(options) {
			r.add(r.component(KindOption, name, from.file, options[name]))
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
