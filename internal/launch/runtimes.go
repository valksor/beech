package launch

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/pkgformat"
	"github.com/valksor/beech/internal/store"
)

// A test shortens this.
var versionLimit = 5 * time.Second

var versionNumber = regexp.MustCompile(`[0-9]+(\.[0-9]+)+`)

// runtimes are the names that a package can need. Other programs are not looked up.
var runtimes = []string{"node", "npx", "python3", "python", "uv", "uvx", "bun", "deno", "ruby", "php", "go", "jq"}

// Version asks a runtime for its version. Only the number leaves this function, not other text of the program.
func Version(ctx context.Context, name, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, versionLimit)
	defer cancel()
	argument := "--version"
	if name == "go" {
		argument = "version" // reason: Go has no --version
	}
	command := exec.CommandContext(ctx, path, argument)
	// A project can select another version, as go.mod does for Go.
	command.Dir = "/"
	// The whole group ends, so that nothing that the program started stays.
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGKILL) }
	command.WaitDelay = time.Second
	output, err := command.CombinedOutput()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("%q %s: %w", path, argument, err)
	}
	found := versionNumber.Find(output)
	if found == nil {
		return "", fmt.Errorf("%q %s prints no version", path, argument)
	}
	return string(found), nil
}

// Needs lists the runtimes that the programs of a snapshot ask for by name.
func Needs(snapshot store.Snapshot) ([]string, error) {
	need := map[string]bool{}
	market := snapshot.Marketplace.Name
	for _, pkg := range snapshot.Marketplace.Packages {
		if pkg.Unavailable != "" {
			continue
		}
		for _, component := range pkg.Components {
			declared(component, func(name string) { need[name] = true })
		}
		root := store.PackageDir(snapshot.Dir, market, pkg.Name, pkg.Version)
		err := store.Executables(root, func(file string) error {
			name, err := catalog.Interpreter(file)
			need[name] = true
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return slices.DeleteFunc(slices.Clone(runtimes), func(name string) bool { return !need[name] }), nil
}

// declared reports the command of an MCP server or a portable hook, and the first word of each hook command.
func declared(component pkgformat.Component, need func(string)) {
	switch component.Kind {
	case "mcp-server", "portable-hook":
		var server struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(component.Declaration, &server) == nil {
			need(server.Command)
		}
	case "hook":
		var value any
		if json.Unmarshal(component.Declaration, &value) == nil {
			hookCommands(value, need)
		}
	}
}

// hookCommands walks a declaration, because a matcher group and a whole hooks object nest them differently.
func hookCommands(value any, need func(string)) {
	switch value := value.(type) {
	case map[string]any:
		if command, ok := value["command"].(string); ok {
			if words := strings.Fields(command); len(words) > 0 {
				need(strings.Trim(words[0], `"'`))
			}
		}
		for _, inner := range value {
			hookCommands(inner, need)
		}
	case []any:
		for _, inner := range value {
			hookCommands(inner, need)
		}
	}
}
