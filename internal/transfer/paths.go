package transfer

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/valksor/beech/internal/config"
)

const homeMark = "~/"

// home is the home folder, as it is named and with its links resolved.
type home []string

func homeFolder() home {
	dir, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(dir) || filepath.Clean(dir) == "/" {
		return nil // reason: then each path stays as it is
	}
	result := home{filepath.Clean(dir)}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != result[0] {
		result = append(result, resolved)
	}
	return result
}

// short writes a path below the home folder with "~/".
func (h home) short(path string) string {
	for _, dir := range h {
		if path == dir {
			return homeMark
		}
		if rest, ok := strings.CutPrefix(path, dir+"/"); ok {
			return homeMark + rest
		}
	}
	return path
}

// long is the reverse of short.
func (h home) long(path string) string {
	rest, ok := strings.CutPrefix(path, homeMark)
	if !ok || len(h) == 0 {
		return path
	}
	return filepath.Join(h[0], rest)
}

// Local is a path of a file as this computer has it.
func Local(path string) string { return homeFolder().long(path) }

// Portable is a path of this computer as a file has it.
func Portable(path string) string { return homeFolder().short(path) }

// word changes a path that is a whole argument, or the value of "--name=".
func word(text string, change func(string) string) string {
	if name, value, ok := strings.Cut(text, "="); ok && strings.HasPrefix(name, "-") {
		return name + "=" + change(value)
	}
	return change(text)
}

// declarationPaths changes the paths of the declaration of a server that a person added.
func declarationPaths(declaration jsontext.Value, change func(string) string) jsontext.Value {
	var keys map[string]jsontext.Value
	if json.Unmarshal(declaration, &keys) != nil {
		return declaration // reason: the checks of a declaration say what is wrong with it
	}
	for _, key := range []string{"command", "cwd"} {
		var text string
		if json.Unmarshal(keys[key], &text) == nil {
			keys[key] = encoded(change(text), keys[key])
		}
	}
	var args []string
	if json.Unmarshal(keys["args"], &args) == nil {
		for i := range args {
			args[i] = word(args[i], change)
		}
		keys["args"] = encoded(args, keys["args"])
	}
	return encoded(keys, declaration)
}

// encoded gives the canonical form of a value, and old when there is none.
func encoded(value any, old jsontext.Value) jsontext.Value {
	data, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		return old // reason: what was just decoded can be encoded
	}
	result := jsontext.Value(data)
	if result.Canonicalize() != nil {
		return old
	}
	return result
}

// local is a copy of the file with the paths of this computer.
func (f File) local(h home) File {
	f.Rules = slices.Clone(f.Rules)
	for i := range f.Rules {
		f.Rules[i].Directory = h.long(f.Rules[i].Directory)
	}
	f.Projects = slices.Clone(f.Projects)
	for i := range f.Projects {
		f.Projects[i].Directory = h.long(f.Projects[i].Directory)
	}
	f.OwnServers = maps.Clone(f.OwnServers)
	for name, declaration := range f.OwnServers {
		f.OwnServers[name] = declarationPaths(declaration, h.long)
	}
	f.Programs = maps.Clone(f.Programs)
	for name, program := range f.Programs {
		program.Source = h.long(program.Source)
		program.Command = slices.Clone(program.Command)
		for i := range program.Command {
			program.Command[i] = word(program.Command[i], h.long)
		}
		f.Programs[name] = program
	}
	// "~/" is a form of a grant, so its paths stay.
	f.Grants = maps.Clone(f.Grants)
	for key, grant := range f.Grants {
		grant.Source = h.long(grant.Source)
		f.Grants[key] = grant
	}
	f.Options = maps.Clone(f.Options)
	for key, options := range f.Options {
		options.Source = h.long(options.Source)
		f.Options[key] = options
	}
	f.ReadOnly = maps.Clone(f.ReadOnly)
	for key, marks := range f.ReadOnly {
		marks.Source = h.long(marks.Source)
		f.ReadOnly[key] = marks
	}
	return f
}

// checkPath refuses a path that leads elsewhere than it looks.
func checkPath(key, path string) error {
	switch {
	case strings.ContainsFunc(path, unicode.IsControl):
		return fmt.Errorf("%q: the path %q has a control character", key, path)
	case slices.Contains(strings.Split(path, "/"), ".."):
		return fmt.Errorf("%q: the path %q has \"..\"", key, path)
	case !filepath.IsAbs(path) && !strings.HasPrefix(path, homeMark):
		return fmt.Errorf("%q: the path %q is not absolute and does not start with %q", key, path, homeMark)
	}
	return nil
}

func (f File) checkPaths() error {
	for _, rule := range f.Rules {
		if !rule.Global {
			if err := checkPath("rules."+rule.Name+".directory", rule.Directory); err != nil {
				return err
			}
		}
	}
	for _, project := range f.Projects {
		if err := checkPath("projects.directory", project.Directory); err != nil {
			return err
		}
	}
	for key, grant := range f.Grants {
		if err := checkGrantPaths("grants."+key, grant); err != nil {
			return err
		}
	}
	for _, project := range f.Projects {
		if project.Grant == nil {
			continue
		}
		if err := checkGrantPaths("projects.grant", *project.Grant); err != nil {
			return err
		}
	}
	for name, source := range f.Sources {
		if strings.HasPrefix(source.Address, "/") || strings.HasPrefix(source.Address, homeMark) {
			if err := checkPath("sources."+name+".source", source.Address); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkGrantPaths(key string, grant config.Grant) error {
	for _, path := range slices.Concat(grant.Read, grant.Write) {
		if err := config.CheckGrantPath(path); err != nil {
			return fmt.Errorf("%q: %w", key, err)
		}
		if slices.Contains(strings.Split(path, "/"), "..") {
			return fmt.Errorf("%q: the path %q has \"..\"", key, path)
		}
	}
	return nil
}

// Need is a path of a file that must be on this computer.
type Need struct {
	Path string
	// Folder means that only a folder fits.
	Folder bool
	// Users say what needs it.
	Users []string
}

// Missing lists the paths of the file that are not on this computer, each once, in the order of the file.
func (f File) Missing() []Need {
	h := homeFolder()
	var result []Need
	need := func(path string, folder bool, user string) {
		if strings.HasPrefix(path, "./") {
			return
		}
		if info, err := os.Stat(h.long(path)); err == nil && (info.IsDir() || !folder) {
			return
		}
		i := slices.IndexFunc(result, func(n Need) bool { return n.Path == path })
		if i < 0 {
			result, i = append(result, Need{Path: path}), len(result)
		}
		result[i].Folder = result[i].Folder || folder
		result[i].Users = append(result[i].Users, user)
	}
	for _, name := range slices.Sorted(maps.Keys(f.Sources)) {
		if address := f.Sources[name].Address; strings.HasPrefix(address, "/") || strings.HasPrefix(address, homeMark) {
			need(address, true, "the marketplace "+name)
		}
	}
	for _, rule := range f.Rules {
		if !rule.Global {
			need(rule.Directory, true, "the rule "+rule.Name)
		}
	}
	for _, project := range f.Projects {
		need(project.Directory, true, "the project hooks")
	}
	for _, key := range slices.Sorted(maps.Keys(f.Grants)) {
		grant := f.Grants[key]
		for _, path := range slices.Concat(grant.Read, grant.Write) {
			need(path, false, "the grant of "+key)
		}
	}
	for _, project := range f.Projects {
		if project.Grant == nil {
			continue
		}
		for _, path := range slices.Concat(project.Grant.Read, project.Grant.Write) {
			need(path, false, "the grant of the project hooks of "+project.Directory)
		}
	}
	return result
}

// Relocate puts each path into the place that moved names for it, and leaves out what needs a path that moved names
// as "". The second result says what was left out.
func (f File) Relocate(moved map[string]string) (File, []string) {
	var left []string
	leave := func(format string, args ...any) { left = append(left, "Left out: "+fmt.Sprintf(format, args...)) }
	place := func(path string) (string, bool) {
		to, ok := moved[path]
		if !ok {
			return path, true
		}
		return to, to != ""
	}

	f.Sources = maps.Clone(f.Sources)
	addresses := map[string]string{} // by marketplace, the old address of those that moved
	for _, name := range slices.Sorted(maps.Keys(f.Sources)) {
		source := f.Sources[name]
		to, kept := place(source.Address)
		if to == source.Address {
			continue
		}
		addresses[name] = source.Address
		if !kept {
			delete(f.Sources, name)
			leave("the marketplace %s, and each approval for it", name)
			continue
		}
		source.Address = to
		source.Commits = slices.Clone(source.Commits)
		for i := range source.Commits {
			if source.Commits[i].Package == "" {
				source.Commits[i].Source = to
			}
		}
		f.Sources[name] = source
	}
	// bound gives the source of an approval of that package now, and false when it went with its marketplace.
	bound := func(reference, source string) (string, bool) {
		ref, err := config.ParseRef(reference)
		if err != nil || addresses[ref.Marketplace] != source || ref.Own() {
			return source, true
		}
		found, ok := f.Sources[ref.Marketplace]
		return found.Address, ok
	}
	// movedPaths is a copy of the grant with each path in its new place.
	movedPaths := func(grant config.Grant, of string) config.Grant {
		drop := func(paths []string) []string {
			var result []string
			for _, path := range paths {
				if to, kept := place(path); kept {
					result = append(result, to)
				} else {
					leave("the path %s of the grant of %s", path, of)
				}
			}
			return result
		}
		grant.Read, grant.Write = drop(grant.Read), drop(grant.Write)
		return grant
	}
	f.Grants = maps.Clone(f.Grants)
	for key, grant := range f.Grants {
		source, ok := bound(key, grant.Source)
		if !ok {
			delete(f.Grants, key)
			continue
		}
		grant.Source = source
		f.Grants[key] = movedPaths(grant, key)
	}
	f.Options = maps.Clone(f.Options)
	for key, options := range f.Options {
		source, ok := bound(key, options.Source)
		if options.Source = source; ok {
			f.Options[key] = options
		} else {
			delete(f.Options, key)
		}
	}
	f.Programs = maps.Clone(f.Programs)
	for name, program := range f.Programs {
		source, ok := bound(program.Package, program.Source)
		if program.Source = source; ok {
			f.Programs[name] = program
		} else {
			delete(f.Programs, name)
		}
	}
	f.ReadOnly = maps.Clone(f.ReadOnly)
	for key, marks := range f.ReadOnly {
		source, ok := bound(key, marks.Source)
		if marks.Source = source; ok {
			f.ReadOnly[key] = marks
		} else {
			delete(f.ReadOnly, key)
		}
	}
	rules := f.Rules
	f.Rules = nil
	for _, rule := range rules {
		if !rule.Global {
			to, kept := place(rule.Directory)
			if !kept {
				leave("the rule %s", rule.Name)
				continue
			}
			rule.Directory = to
		}
		f.Rules = append(f.Rules, rule)
	}
	projects := f.Projects
	f.Projects = nil
	for _, project := range projects {
		to, kept := place(project.Directory)
		if !kept {
			leave("the project hooks of %s", project.Directory)
			// There is no entry to approve them in, so the next step is another one than for a project that is here.
			if project.Pinned != nil && len(project.Pinned.Hooks) > 0 {
				left = append(left, fmt.Sprintf("Their approvals are left out too: %d. For the folder here: "+
					"beech project set <folder> --hooks pinned", len(project.Pinned.Hooks)))
			}
			continue
		}
		if project.Grant != nil {
			grant := movedPaths(*project.Grant, "the project hooks of "+project.Directory)
			project.Grant = &grant
		}
		project.Directory = to
		f.Projects = append(f.Projects, project)
	}
	return f, left
}
