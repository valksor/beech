package servers

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/pkgformat"
)

// Folders are what Beech fills in itself.
type Folders struct{ Root, Data, Project string }

// value is what Beech gives for a name. ok is false for a name that a person has to store.
func (f Folders) value(name string) (value string, ok bool) {
	switch name {
	case "CLAUDE_PLUGIN_ROOT", "PLUGIN_ROOT":
		return f.Root, true
	case "CLAUDE_PLUGIN_DATA", "PLUGIN_DATA":
		return f.Data, true
	case "CLAUDE_PROJECT_DIR":
		return f.Project, true
	}
	return "", false
}

// OptionName is the key of "user_config.KEY".
func OptionName(name string) (string, bool) { return strings.CutPrefix(name, "user_config.") }

func fromBeech(name string) bool {
	_, ok := Folders{}.value(name)
	return ok
}

// Fill returns the definition with each value in place and Dir resolved. stored gives the values of a person.
// Nothing is returned with a gap, and an error never has a filled-in value.
func (d Definition) Fill(folders Folders, stored func(name string) (string, bool)) (Definition, error) {
	filled, missing := d.substitute(func(name string) (string, bool) {
		if value, ok := folders.value(name); ok {
			return value, true
		}
		return stored(name)
	})
	if len(missing) > 0 {
		return Definition{}, fmt.Errorf("no value is stored for %s", strings.Join(missing, ", "))
	}
	if filled.Transport != Stdio {
		if err := pkgformat.CheckURL(filled.URL); err != nil {
			return Definition{}, fmt.Errorf("the URL of the server %w", err)
		}
	}
	var err error
	if filled.Dir, err = d.workingDir(filled.Dir, folders); err != nil {
		return Definition{}, err
	}
	return filled, nil
}

// Spread makes an argument of a bundle that is only "${user_config.KEY}" one argument for each value of lists, as the
// bundles ask for it. Other servers get the values in one text.
func (d Definition) Spread(lists map[string][]string) Definition {
	if d.bundle {
		d.lists = map[string][]string{}
		for key, list := range lists {
			d.lists["${user_config."+key+"}"] = list
		}
	}
	return d
}

// Missing lists the names that have no value and no default. has reports whether a person stored one.
func (d Definition) Missing(has func(name string) bool) []string {
	_, missing := d.substitute(func(name string) (string, bool) {
		// An option is no stored value, and the catalog says what one lacks.
		_, option := OptionName(name)
		return "", option || fromBeech(name) || has(name)
	})
	return missing
}

// substitute fills a copy in one pass: a text that was filled in is never read again.
func (d Definition) substitute(lookup func(string) (string, bool)) (Definition, []string) {
	missing := map[string]bool{}
	need := func(name string) string {
		value, ok := lookup(name)
		if !ok {
			missing[name] = true
		}
		return value
	}
	var expand func(text string) string
	expand = func(text string) string {
		var result strings.Builder
		for {
			start := strings.Index(text, "${")
			if start < 0 {
				return result.String() + text
			}
			result.WriteString(text[:start])
			found, ok := reference(text[start:])
			if !ok {
				result.WriteString("${")
				text = text[start+2:]
				continue
			}
			text = text[start+found.length:]
			switch value, ok := lookup(found.name); {
			case ok:
				result.WriteString(value)
			case found.hasFallback:
				result.WriteString(expand(found.fallback))
			default:
				missing[found.name] = true
			}
		}
	}

	d.Args, d.Env = slices.Clone(d.Args), maps.Clone(d.Env)
	if d.layout == pkgformat.LayoutAgentPlugins {
		// This format has no other variables, and each other text stays as it is.
		for _, name := range []string{"PLUGIN_ROOT", "PLUGIN_DATA"} {
			mark := "${" + name + "}"
			replace := func(text string) string {
				if !strings.Contains(text, mark) {
					return text
				}
				return strings.ReplaceAll(text, mark, need(name))
			}
			for i := range d.Args {
				d.Args[i] = replace(d.Args[i])
			}
			for key := range d.Env {
				d.Env[key] = replace(d.Env[key])
			}
			d.Dir = replace(d.Dir)
		}
		return d, slices.Sorted(maps.Keys(missing))
	}

	d.Command, d.URL = expand(d.Command), expand(d.URL)
	// Only what Beech gives, because an error names this folder, and it must not have a value of a person.
	for _, name := range []string{"CLAUDE_PLUGIN_ROOT", "PLUGIN_ROOT", "CLAUDE_PLUGIN_DATA", "PLUGIN_DATA"} {
		if mark := "${" + name + "}"; strings.Contains(d.Dir, mark) {
			d.Dir = strings.ReplaceAll(d.Dir, mark, need(name))
		}
	}
	args := make([]string, 0, len(d.Args))
	for _, arg := range d.Args {
		if list, ok := d.lists[arg]; ok {
			args = append(args, list...)
		} else {
			args = append(args, expand(arg))
		}
	}
	d.Args = args
	for key := range d.Env {
		d.Env[key] = expand(d.Env[key])
	}
	d.Headers = maps.Clone(d.Headers)
	for key := range d.Headers {
		d.Headers[key] = expand(d.Headers[key])
	}
	set := func(target *map[string]string, key, value string) {
		if *target == nil {
			*target = map[string]string{}
		}
		(*target)[key] = value
	}
	// Codex passes on what is set of these two lists, so a name without a value is not missing.
	for _, name := range d.EnvVariables {
		if _, declared := d.Env[name]; declared {
			continue
		}
		if value, ok := lookup(name); ok {
			set(&d.Env, name, value)
		}
	}
	if d.BearerVariable != "" {
		set(&d.Headers, "Authorization", "Bearer "+need(d.BearerVariable))
	}
	for header, name := range d.HeaderVariables {
		if value, ok := lookup(name); ok {
			set(&d.Headers, header, value)
		}
	}
	return d, slices.Sorted(maps.Keys(missing))
}

type found struct {
	name, fallback string
	hasFallback    bool
	length         int
}

// reference reads "${NAME}" or "${NAME:-default}" at the start of a text. A default can have "${...}" itself.
func reference(text string) (found, bool) {
	rest, ok := strings.CutPrefix(text, "${")
	end := strings.IndexAny(rest, "{}:")
	if !ok || end <= 0 {
		return found{}, false
	}
	name := rest[:end]
	switch {
	case rest[end] == '}':
		return found{name: name, length: end + 3}, true
	case !strings.HasPrefix(rest[end:], ":-"):
		return found{}, false
	}
	start := end + 2
	for i, depth := start, 0; i < len(rest); i++ {
		switch {
		case strings.HasPrefix(rest[i:], "${"):
			depth++
			i++
		case rest[i] != '}':
		case depth > 0:
			depth--
		default:
			return found{name: name, fallback: rest[start:i], hasFallback: true, length: i + 3}, true
		}
	}
	return found{}, false
}

var literalScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)

// Origin is the part of the declared URL that a stored value is bound to. It is empty for stdio.
func (d Definition) Origin() string { return Origin(d.URL) }

// Origin is the scheme, host and port of a URL as they are declared, so each other spelling is another origin.
func Origin(address string) string {
	switch scheme := literalScheme.FindString(address); {
	case scheme != "":
		for i := len(scheme); i < len(address); i++ {
			if ref, ok := reference(address[i:]); ok {
				i += ref.length - 1
			} else if strings.IndexByte("/?#", address[i]) >= 0 {
				address = address[:i]
				break
			}
		}
	default:
		// Without a written scheme, only a variable before the path is an origin. Else each change counts.
		if ref, ok := reference(address); ok {
			rest := address[ref.length:]
			if rest != "" && !strings.HasPrefix(rest, "//") && strings.IndexByte("/?#", rest[0]) >= 0 {
				address = address[:ref.length]
			}
		}
	}
	// The case of a variable name matters.
	if !strings.Contains(address, "$") {
		address = strings.ToLower(address)
	}
	return address
}

// workingDir keeps a declared folder inside the package or its data folder, with links resolved. It is empty when
// the start of the program has to choose the folder.
func (d Definition) workingDir(declared string, folders Folders) (string, error) {
	portable := d.layout == pkgformat.LayoutAgentPlugins
	switch {
	case declared == "" && portable:
		return folders.Root, nil
	case declared == "":
		return "", nil
	case declared == "${CLAUDE_PROJECT_DIR}" && !portable:
		return folders.Project, nil
	case d.layout == layoutOwn && !filepath.IsAbs(declared):
		return "", fmt.Errorf("the working directory %q is not an absolute folder or ${CLAUDE_PROJECT_DIR}", declared)
	case d.layout == layoutOwn:
		return declared, nil // a person wrote it
	}
	path := declared
	if !filepath.IsAbs(path) {
		// Not Join, which would remove a ".." before the link in front of it is followed.
		path = folders.Root + string(filepath.Separator) + path
	}
	resolved, err := resolvePath(path)
	if err != nil {
		return "", fmt.Errorf("the working directory %q: %w", declared, err)
	}
	for _, folder := range []string{folders.Root, folders.Data} {
		base, err := resolvePath(folder)
		if err != nil {
			return "", fmt.Errorf("the working directory %q: %w", declared, err)
		}
		if inside, err := filepath.Rel(base, resolved); err == nil && filepath.IsLocal(inside) {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("the working directory %q leaves the package and its data folder", declared)
}

// resolvePath resolves the links of a path. Its end need not exist yet, as in a data folder.
func resolvePath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return resolved, err
	}
	// A link to nothing exists, and its target can be anywhere.
	if _, linkErr := os.Lstat(path); linkErr == nil {
		return "", err
	}
	cut := strings.LastIndexByte(path, filepath.Separator)
	if cut < 0 {
		return "", err
	}
	name := path[cut+1:]
	if name == ".." {
		return "", err
	}
	parent, parentErr := resolvePath(path[:max(cut, 1)])
	if parentErr != nil {
		return "", parentErr
	}
	return filepath.Join(parent, name), nil
}
