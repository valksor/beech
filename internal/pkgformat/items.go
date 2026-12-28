package pkgformat

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

const skillFile = "SKILL.md"

func (r *reader) skills() error {
	var dirs []string
	// Claude Code loads only the listed skills when the entry at the marketplace root lists them.
	_, listedByEntry := r.sources[len(r.sources)-1].data["skills"]
	if r.isDir("skills") && (r.pkg.Dir != "." || !listedByEntry) {
		dirs = append(dirs, "skills")
	}
	for _, from := range r.declared("skills") {
		dir, ok := r.path(from)
		switch {
		case !ok:
		case r.isDir(dir):
			dirs = append(dirs, dir)
		default:
			r.add(r.component("bad-path", dir, from.file, nil))
		}
	}
	if !r.isDir("skills") && !r.has("skills") && r.isFile(skillFile) {
		dirs = append(dirs, ".")
	}
	for _, dir := range dirs {
		if r.isFile(path.Join(dir, skillFile)) {
			name := path.Base(dir)
			if dir == "." {
				name = r.pkg.Name
			}
			if err := r.skill(dir, name); err != nil {
				return err
			}
			continue
		}
		entries, err := fs.ReadDir(r.fsys, dir)
		if err != nil {
			return fmt.Errorf("read skills folder %q: %w", dir, err)
		}
		for _, entry := range entries {
			sub := path.Join(dir, entry.Name())
			if r.isFile(path.Join(sub, skillFile)) {
				if err := r.skill(sub, entry.Name()); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (r *reader) skill(dir, name string) error {
	file := path.Join(dir, skillFile)
	if r.listed("skill", file) {
		return nil
	}
	var supporting, executables []string
	err := r.walk(dir, func(other string, _ bool) {
		if strings.HasPrefix(other, ".claude-plugin/") || strings.HasPrefix(other, ".codex-plugin/") {
			return
		}
		if info, err := fs.Stat(r.fsys, other); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
			executables = append(executables, other)
		}
		if other != file {
			supporting = append(supporting, other)
		}
	})
	if err != nil {
		return err
	}
	item := Item{Kind: "skill", File: file, SupportingFiles: supporting, Executables: executables}
	r.item(item, nil, func(meta map[string]any) string {
		if own, ok := meta["name"].(string); ok && own != "" {
			return own
		}
		return name
	})
	return nil
}

func (r *reader) commands() error {
	if !r.has("commands") {
		if !r.isDir("commands") {
			return nil
		}
		return r.commandFolder("commands")
	}
	for _, from := range r.declared("commands") {
		var named object
		if from.value.Kind() == '{' && json.Unmarshal(from.value, &named) == nil {
			for _, name := range sortedKeys(named) {
				r.mappedCommand(name, from.file, named[name])
			}
			continue
		}
		target, ok := r.path(from)
		switch {
		case !ok:
		case r.isDir(target):
			if err := r.commandFolder(target); err != nil {
				return err
			}
		case path.Ext(target) == ".md":
			r.command(target, strings.TrimSuffix(path.Base(target), ".md"))
		default:
			r.add(r.component("bad-path", target, from.file, nil))
		}
	}
	return nil
}

// commandFolder names a command in a subfolder as Claude Code does: "folder:file".
func (r *reader) commandFolder(dir string) error {
	return r.walk(dir, func(file string, folderLink bool) {
		switch {
		case folderLink:
			r.add(Component{Kind: "folder-link", Name: file, File: file})
		case path.Ext(file) == ".md":
			relative := strings.TrimPrefix(file, dir+"/")
			r.command(file, strings.ReplaceAll(strings.TrimSuffix(relative, ".md"), "/", ":"))
		}
	})
}

func (r *reader) command(file, name string) {
	if !r.listed("command", file) {
		r.item(Item{Kind: "command", File: file}, nil, func(map[string]any) string { return name })
	}
}

func (r *reader) agents() error {
	if r.has("agents") {
		// A listed file gets no folder names.
		for _, from := range r.declared("agents") {
			target, ok := r.path(from)
			switch {
			case !ok:
			case r.isFile(target) && isAgentFile(target):
				r.agent(target, "")
			default:
				r.add(r.component("bad-path", target, from.file, nil))
			}
		}
		return nil
	}
	if !r.isDir("agents") {
		return nil
	}
	return r.walk("agents", func(file string, folderLink bool) {
		switch {
		case folderLink:
			r.add(Component{Kind: "folder-link", Name: file, File: file})
		case isAgentFile(file):
			folders := strings.TrimPrefix(path.Dir(file), "agents")
			r.agent(file, strings.TrimPrefix(folders, "/"))
		}
	})
}

func (r *reader) agent(file, folders string) {
	if r.listed("agent", file) {
		return
	}
	r.item(Item{Kind: "agent", File: file}, nil, func(meta map[string]any) string {
		name := strings.TrimSuffix(path.Base(file), path.Ext(file))
		if own, ok := meta["name"].(string); ok && own != "" {
			name = own
		}
		if folders != "" {
			name = strings.ReplaceAll(folders, "/", ":") + ":" + name
		}
		return name
	})
}

func (r *reader) listed(kind, file string) bool {
	return slices.ContainsFunc(r.pkg.Items, func(i Item) bool { return i.Kind == kind && i.File == file })
}

// item reads the text of an item and adds it. replaced are front matter values that the declaration sets. A broken
// item is listed with the reason.
func (r *reader) item(item Item, replaced map[string]any, name func(map[string]any) string) {
	data := []byte(item.Content)
	var err error
	if item.Content == "" {
		data, err = fs.ReadFile(r.fsys, item.File)
	}
	var meta map[string]any
	var body string
	switch {
	case err != nil:
	case path.Ext(item.File) == ".toml":
		meta, body, err = r.tomlAgent(&item, data)
	default:
		meta, body, err = frontMatter(string(data))
	}
	if len(replaced) > 0 {
		if meta == nil {
			meta = map[string]any{}
		}
		maps.Copy(meta, replaced)
	}
	item.Name = name(meta)
	if err == nil {
		err = r.describe(&item, meta, body)
	}
	if err == nil {
		err = r.checkName(item)
	}
	if err != nil {
		// A broken item gets no other values, so that nothing can offer it by mistake.
		item = Item{Kind: item.Kind, Name: item.Name, File: item.File, Executables: item.Executables, Broken: err.Error()}
	}
	r.pkg.Items = append(r.pkg.Items, item)
}

func (r *reader) checkName(item Item) error {
	for part := range strings.SplitSeq(item.Name, ":") {
		if !ValidName(part) {
			return unsafeError{"name", item.Name}
		}
	}
	// Skills and commands are started by the same name, and agents are not.
	for _, other := range r.pkg.Items {
		if other.Broken == "" && other.Name == item.Name && (other.Kind == "agent") == (item.Kind == "agent") {
			return fmt.Errorf("the %s %q has the same name", other.Kind, other.File)
		}
	}
	return nil
}

func (r *reader) describe(item *Item, meta map[string]any, body string) error {
	item.UserInvocable = true
	allowed, disallowed := "allowed-tools", "disallowed-tools"
	if item.Kind == "agent" {
		allowed, disallowed = "tools", "disallowedTools"
	}
	var hooks jsontext.Value
	var whenToUse string
	for _, key := range sortedKeys(meta) {
		value := meta[key]
		var err error
		switch key {
		case "name":
		case "description":
			item.Description, err = scalar(value)
		case "argument-hint":
			// YAML reads "[file]" as a list.
			if list, ok := value.([]any); ok {
				var words []string
				words, err = strs(list)
				item.ArgumentHint = "[" + strings.Join(words, ", ") + "]"
			} else {
				item.ArgumentHint, err = scalar(value)
			}
		case "arguments":
			item.ArgumentNames, err = names(value)
		case "user-invocable":
			item.UserInvocable, err = boolean(value)
		case "disable-model-invocation":
			item.PersonOnly, err = boolean(value)
		case allowed:
			// An empty list is not the same as none: it gives no tool.
			item.AllowedTools, err = names(value)
			item.AllowedTools = append([]string{}, item.AllowedTools...)
		case disallowed:
			item.DisallowedTools, err = names(value)
		case "model":
			item.Model, err = scalar(value)
		case "when_to_use":
			whenToUse = item.whenToUse(value)
		case "hooks":
			item.Unsupported = append(item.Unsupported, key)
			hooks, err = json.Marshal(value, json.Deterministic(true))
		default:
			item.setting(key, value)
		}
		if err != nil {
			return fmt.Errorf("front matter %q: %w", key, err)
		}
	}
	item.Description = cmp.Or(item.Description, firstLine(body))
	if whenToUse != "" {
		item.Description = strings.TrimPrefix(item.Description+" - "+whenToUse, " - ")
	}
	item.InlineShell = inlineShell.MatchString(body)
	item.Options = OptionReferences(body)
	if hooks != nil {
		r.add(r.component("hook", item.Kind+" "+item.Name, item.File, hooks))
	}
	return nil
}

func firstLine(body string) string {
	for line := range strings.SplitSeq(body, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// whenToUse is the text that Claude Code adds to the description of a skill or command. An agent has none.
func (i *Item) whenToUse(value any) string {
	text, err := scalar(value)
	if i.Kind == "agent" || err != nil {
		i.Unsupported = append(i.Unsupported, "when_to_use")
		return ""
	}
	return text
}

// The front matter keys that only the client can apply, each with the form of its value.
var (
	number        = regexp.MustCompile(`^[1-9][0-9]*$`)
	word          = regexp.MustCompile(`^\S+$`)
	flag          = regexp.MustCompile(`^(true|false)$`)
	agentSettings = map[string]*regexp.Regexp{"maxTurns": number, "isolation": word, "effort": word, "background": flag}
	otherSettings = map[string]*regexp.Regexp{"context": word, "agent": word, "effort": word}
)

// setting keeps a value that only the client can apply. A key or a value that nobody knows is listed as unsupported,
// and breaks no item, because it has no effect in Beech.
func (i *Item) setting(key string, value any) {
	if key == "skills" && i.Kind == "agent" {
		if list, err := names(value); err == nil && len(list) > 0 {
			i.Skills = list
			return
		}
	}
	form := otherSettings[key]
	if i.Kind == "agent" {
		form = agentSettings[key]
	}
	text, err := scalar(value)
	if form == nil || err != nil || !form.MatchString(text) {
		i.Unsupported = append(i.Unsupported, key)
		return
	}
	if i.Settings == nil {
		i.Settings = map[string]string{}
	}
	i.Settings[key] = text
}

var (
	inlineShell = regexp.MustCompile("(?m)(^|[ \t])!`[^`\n]+`|^[ \t]*```!")
	simpleLine  = regexp.MustCompile(`^([A-Za-z0-9_-]+):(?:[ \t]+(.*))?$`)
)

func frontMatter(text string) (map[string]any, string, error) {
	// Git calls such a file binary, so the diff of an update would not show its text.
	if strings.ContainsRune(text, 0) {
		return nil, "", errors.New("the text has a NUL byte")
	}
	text = strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r\n", "\n")
	// Claude Code allows spaces after the dashes.
	isFence := func(line string) bool { return strings.TrimRight(line, " \t") == "---" }
	lines := strings.Split(text, "\n")
	if !isFence(lines[0]) {
		return nil, text, nil
	}
	end := slices.IndexFunc(lines[1:], isFence)
	if end < 0 {
		return nil, "", errors.New("the front matter has no closing line")
	}
	head, body := strings.Join(lines[1:end+1], "\n"), strings.Join(lines[end+2:], "\n")
	var meta map[string]any
	yamlErr := yaml.Unmarshal([]byte(head), &meta)
	if yamlErr == nil {
		return meta, body, nil
	}
	// Real packages have values with a colon, which YAML refuses.
	meta = map[string]any{}
	for line := range strings.SplitSeq(head, "\n") {
		line = strings.TrimRight(line, " \t")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		match := simpleLine.FindStringSubmatch(line)
		if match == nil {
			return nil, "", fmt.Errorf("the front matter is not valid YAML: %w", yamlErr)
		}
		if _, ok := meta[match[1]]; ok {
			return nil, "", fmt.Errorf("the front matter sets %q twice", match[1])
		}
		value := match[2]
		if len(value) > 1 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		meta[match[1]] = value
	}
	return meta, body, nil
}

// Body is what an agent reads of an item: the text without its front matter, or the instructions of a TOML agent.
// text is the content of the file of the item, or its inline content.
func Body(item Item, text string) (string, error) {
	if item.Content == "" && path.Ext(item.File) == ".toml" {
		_, instructions, err := readTOML(text)
		return instructions, err
	}
	_, body, err := frontMatter(text)
	return body, err
}

func scalar(value any) (string, error) {
	switch value.(type) {
	case nil:
		return "", nil
	case []any, map[string]any, map[any]any:
		return "", errors.New("must be one value")
	}
	return fmt.Sprint(value), nil
}

// boolean refuses an unclear value, because a person-only mark must not be lost.
func boolean(value any) (bool, error) {
	text, err := scalar(value)
	if err == nil {
		switch strings.ToLower(text) {
		case "true", "yes", "on", "1":
			return true, nil
		case "false", "no", "off", "0":
			return false, nil
		}
	}
	return false, errors.New("must be true or false")
}

func strs(list []any) ([]string, error) {
	var result []string
	for _, value := range list {
		text, err := scalar(value)
		if err != nil {
			return nil, err
		}
		result = append(result, text)
	}
	return result, nil
}

// names reads a list, or a text with names that spaces or commas separate, as in "Read, Bash(git add *)".
func names(value any) ([]string, error) {
	if list, ok := value.([]any); ok {
		return strs(list)
	}
	text, err := scalar(value)
	if err != nil {
		return nil, err
	}
	depth := 0
	return strings.FieldsFunc(text, func(c rune) bool {
		switch c {
		case '(':
			depth++
		case ')':
			depth--
		}
		return depth <= 0 && (c == ',' || c == ' ' || c == '\t' || c == '\n')
	}), nil
}
