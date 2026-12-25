// Package launch is the one place that starts the programs of packages and their runtimes.
package launch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/claudedir"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/store"
)

// inherited are the values of the client that a package program gets, next to each LC_ value.
var inherited = []string{"HOME", "USER", "LOGNAME", "SHELL", "LANG", "TERM", "TZ", "TMPDIR", "SSH_AUTH_SOCK"}

var systemDirs = []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"}

// envFile names the file of Claude Code that a hook can write variables to.
const envFile = "CLAUDE_ENV_FILE"

// ErrNotOnPath says that no folder of PATH has the program.
var ErrNotOnPath = errors.New("not on PATH")

// Paths are the folders of one package program.
type Paths struct {
	// Runtimes is the folder of the runtime links, Root the package and Requires the packages that it needs.
	Runtimes, Root        string
	Requires              []string
	Data, Project, Config string
}

// Kept are the variables of a client that the start of a hook reads, so that a later start gets the same.
func Kept(client []string) []string {
	var result []string
	for _, entry := range client {
		name, _, _ := strings.Cut(entry, "=")
		if slices.Contains(inherited, name) || strings.HasPrefix(name, "LC_") || name == "PATH" ||
			name == envFile {
			result = append(result, entry)
		}
	}
	return result
}

// cutEntry splits one entry of an environment.
func cutEntry(entry string) (name, value string, ok bool) { return strings.Cut(entry, "=") }

// Environment builds the environment of a package program from nothing. Only the listed values of client pass.
func Environment(client []string, paths Paths) ([]string, error) {
	values := map[string]string{}
	var names []string
	for _, entry := range client {
		name, value, ok := strings.Cut(entry, "=")
		if _, seen := values[name]; !ok || seen {
			continue
		}
		values[name] = value
		if slices.Contains(inherited, name) || strings.HasPrefix(name, "LC_") {
			names = append(names, name)
		}
	}
	var result []string
	for _, name := range names {
		result = append(result, name+"="+values[name])
	}

	path := []string{paths.Runtimes}
	// A server that a person added has no package, and "bin" alone would be looked up in the project.
	if paths.Root != "" {
		path = append(path, filepath.Join(paths.Root, "bin"))
	}
	for _, root := range paths.Requires {
		path = append(path, filepath.Join(root, "bin"))
	}
	for _, dir := range path {
		// PATH would split such a folder into parts, and a relative part is looked up in the project.
		if strings.ContainsRune(dir, filepath.ListSeparator) {
			return nil, fmt.Errorf("the folder %q cannot be on PATH, because it has a %q", dir, filepath.ListSeparator)
		}
	}
	for _, dir := range filepath.SplitList(values["PATH"]) {
		if filepath.IsAbs(dir) {
			path = append(path, dir)
		}
	}
	for _, system := range systemDirs {
		if !slices.ContainsFunc(path, func(dir string) bool { return filepath.Clean(dir) == system }) {
			path = append(path, system)
		}
	}
	result = append(result,
		"PATH="+strings.Join(path, string(filepath.ListSeparator)),
		"CLAUDE_PROJECT_DIR="+paths.Project,
		"CLAUDE_CONFIG_DIR="+paths.Config,
	)
	if paths.Root == "" {
		return result, nil
	}
	return append(result,
		"CLAUDE_PLUGIN_ROOT="+paths.Root,
		"CLAUDE_PLUGIN_DATA="+paths.Data,
		// Codex and the Agent Plugins format give the same two folders these names.
		"PLUGIN_ROOT="+paths.Root,
		"PLUGIN_DATA="+paths.Data,
	), nil
}

// Find looks a program up in the absolute folders of a PATH. A relative folder would give what the project holds.
func Find(name, path string) (string, error) {
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		if found, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return found, nil
		}
	}
	return "", fmt.Errorf("%q is %w", name, ErrNotOnPath)
}

// Command is one program of a package that is ready to start.
type Command struct {
	Path      string
	Args, Env []string
	// Snapshots are the snapshot folders that the program uses.
	Snapshots []string
	// Dir is the working folder of a program that PrepareServer prepared.
	Dir string
	// Warnings are for standard error, because standard output belongs to the program.
	Warnings []string

	// Report, when set, hears of each thing that the sandbox keeps from a program that Start runs.
	Report func(text string)

	// limits are set for the program of a confined package, key is its name, and found is Path when Beech looked it up
	// by name.
	limits     *sandbox.Limits
	key, found string
	// claude is what the Claude-shaped folder of a program that is not confined lists, and mirrored its mirrored home.
	claude   claudedir.Registry
	mirrored *mirrored
}

// Prepare builds the start of a command, if the caller may run programs of the package. client is its environment.
// A program of the package also gets the values that are stored for its scripts, and those of the rules.
func Prepare(ctx context.Context, view catalog.View, name string, command, client []string) (Command, error) {
	if len(command) == 0 || command[0] == "" {
		return Command{}, errors.New("the command is empty")
	}
	pkg, err := view.Package(name)
	if err != nil {
		return Command{}, err
	}
	return prepare(ctx, view, pkg, command, client)
}

// prepare builds the start for a package that the caller of it has checked.
func prepare(ctx context.Context, view catalog.View, pkg catalog.Package, command, client []string) (Command, error) {
	checked, values, err := scriptValues(ctx, view.Home, pkg, command)
	if err != nil {
		return Command{}, err
	}
	if len(values) > 0 {
		// The values go only to what was checked, and it looks programs up where the project cannot put one.
		command, client = checked, trustedPath(client, view.Directory, view.MainDirectory)
	}
	result, paths, identity, err := environment(view, pkg, client)
	if err != nil {
		return Command{}, err
	}
	result.Path, result.Args, result.Snapshots = command[0], command, pkg.Snapshots
	result.Warnings = slices.Concat(view.Problems, view.RuntimeProblems, result.Warnings)
	result.Env = withSession(withValues(result.Env, values), pkg)
	if !strings.Contains(command[0], "/") {
		for _, entry := range result.Env {
			if path, ok := strings.CutPrefix(entry, "PATH="); ok {
				if result.Path, err = Find(command[0], path); err != nil {
					return Command{}, err
				}
				result.found = result.Path
			}
		}
	}
	result.makeFolders(paths, identity)
	return result, nil
}

// withSession gives a program the session ID of a host, which no value of a rule or a package replaces.
func withSession(env []string, pkg catalog.Package) []string {
	if pkg.SessionID == "" {
		return env
	}
	return withValues(env, map[string]string{"CLAUDE_CODE_SESSION_ID": pkg.SessionID})
}

// environment is shared, so that each program of a package gets the same variables and the same sandbox. The command
// that it returns has both, and the caller adds what to start.
func environment(view catalog.View, pkg catalog.Package, client []string) (Command, Paths, []byte, error) {
	// Here and not only where the package was read, so that a package of another view cannot miss the rules of this one.
	pkg = view.Confine(pkg)
	if pkg.Confined {
		client = trustedPath(client, view.Directory, view.MainDirectory)
	}
	profile := profileFolder(view)
	identity, folder, err := claudeIdentity(view, profile)
	if err != nil {
		return Command{}, Paths{}, nil, err
	}
	paths := Paths{
		Runtimes: config.RuntimeDir(view.Home), Root: pkg.Root, Requires: pkg.Requires,
		Data: pkg.Data, Project: view.Directory, Config: folder,
	}
	env, err := Environment(client, paths)
	if err != nil {
		return Command{}, Paths{}, nil, err
	}
	result := Command{Env: env, key: pkg.Key}
	result.limits, result.Warnings, err = limits(view, pkg, paths, env, identity)
	if result.limits == nil {
		result.claude = registry(view, profile)
	}
	result.mirrorHome(view, pkg, paths, client)
	return result, paths, identity, err
}

// claudeIdentity is the content of the file of the Claude-shaped folder of the view, and the path of that folder.
func claudeIdentity(view catalog.View, profile string) (identity []byte, folder string, err error) {
	project := claudeProject{
		Directory: view.Directory, Rules: slices.Sorted(slices.Values(view.Rules)), Profile: profile,
		Off: slices.Sorted(slices.Values(view.Session.Off)),
	}
	identity, err = json.Marshal(project, json.Deterministic(true))
	if err != nil {
		return nil, "", fmt.Errorf("encode the project of the Claude folder: %w", err)
	}
	sum := sha256.Sum256(identity)
	return append(identity, '\n'), filepath.Join(view.Home, "claude", hex.EncodeToString(sum[:16])), nil
}

// makeFolders adds a warning when the folders cannot be made, because the program can work without them.
func (c *Command) makeFolders(paths Paths, identity []byte) {
	if c.limits != nil {
		return // reason: the sandbox makes its own at the start, and a confined package does not get the shared folder
	}
	err := makeFolders(paths, identity)
	if err == nil {
		var reports []string
		reports, err = fillFolder(paths.Config, c.claude)
		c.Warnings = append(c.Warnings, reports...)
	}
	if err != nil {
		c.Warnings = append(c.Warnings, "cannot make the folders of the package, so it may fail to write there: "+
			strings.ReplaceAll(err.Error(), "\n", "; "))
	}
	c.useMirror()
}

// claudeProject says what a Claude-shaped folder belongs to, so that it can be removed later.
type claudeProject struct {
	Directory string   `json:"directory"`
	Rules     []string `json:"rules"`
	// Profile is the folder of the profile of Claude Code whose plugins the folder lists too.
	Profile string `json:"profile,omitzero"`
	// Off is what a session of a host turns off, which the folder does not list.
	Off []string `json:"off,omitzero"`
}

// makeFolders makes the data folder and the Claude folder. It writes nothing that is already there.
func makeFolders(paths Paths, identity []byte) error {
	var data error
	// A hook of a project has no data folder.
	if paths.Data != "" {
		data = os.MkdirAll(paths.Data, 0o700)
	}
	if err := os.MkdirAll(paths.Config, 0o700); err != nil {
		return errors.Join(data, err)
	}
	file := filepath.Join(paths.Config, store.ClaudeProjectFile)
	if found, err := os.ReadFile(file); err == nil && string(found) == string(identity) {
		return data
	}
	return errors.Join(data, store.WriteFile(file, identity))
}

// Exec replaces this process with the program, so that it behaves as in a direct start. It returns only on failure.
// Where Beech has to stay the parent of a confined program, it returns an *Ended after the program.
func (c Command) Exec() (err error) {
	if c.limits != nil && sandbox.Supervised(*c.limits) {
		return c.supervise()
	}
	inner, box, err := c.inside()
	if err != nil {
		return fmt.Errorf("start %q: %w", c.Path, err)
	}
	if box != nil {
		defer func() { err = errors.Join(err, box.Close()) }()
		// Nothing can report a failed start of the sandbox after the replacement, so it is tried first.
		if err := box.Check(context.Background()); err != nil {
			return fmt.Errorf("%w: %w%s", ErrSandbox, err, runToolHint)
		}
		if err := box.Keep(); err != nil {
			return fmt.Errorf("start %q: %w", c.Path, err)
		}
	}
	for _, snapshot := range c.Snapshots {
		_ = store.Hold(snapshot) // reason: the program runs also without the lock
	}
	return fmt.Errorf("start %q: %w", c.Path, syscall.Exec(inner.Path, inner.Args, inner.Env))
}
