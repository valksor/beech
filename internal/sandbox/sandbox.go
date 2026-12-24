// Package sandbox confines the programs of packages. A program that it cannot confine does not start.
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/valksor/beech/internal/config"
)

// Program is the sandbox of macOS, by its full path so that no PATH chooses it. A test replaces it.
var Program = "/usr/bin/sandbox-exec"

// A test replaces it.
var system = runtime.GOOS

// checkLimit is how long the try of a profile can take.
const checkLimit = 10 * time.Second

// Limits are what the programs of one confined package get.
type Limits struct {
	// Home is the Beech home folder, and State the private folder of the package in it.
	Home, State string
	// Root and Requires are the copies of the package and of its dependencies, and Data its data folder.
	Root, Data string
	Requires   []string
	// Project is the project directory, resolved.
	Project string
	// Grant is what a person approved.
	Grant config.Grant
	// Identity is the content of the file of its Claude-shaped folder, and Fill writes the rest there. It gets the
	// folder and its path, and takes the lock only to write.
	Identity []byte
	Fill     func(claude *os.Root, folder string, lock func() (func() error, error)) error
	// Runtimes are the runtimes that a person recorded, and Programs the files of the programs of the grant.
	Runtimes, Programs []string
}

// Command is a program that is about to start.
type Command struct {
	Path      string
	Args, Env []string
	// Found is Path when Beech looked it up by its name, so that the folders of its runtime open.
	Found string
}

// Started is the command that starts a program inside the sandbox.
type Started struct {
	Path      string
	Args, Env []string

	// before is what comes before the program in Args.
	before    []string
	temporary temporary
}

// Available says why this computer cannot confine a program.
func Available() error {
	if system != "darwin" {
		return errors.New("there is no sandbox for this system yet: Beech confines programs only on macOS")
	}
	info, err := os.Stat(Program)
	if err != nil {
		return fmt.Errorf("the sandbox of the system is missing: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		return fmt.Errorf("the sandbox of the system is missing: %s is no program", Program)
	}
	return nil
}

// Wrap is the one way from a command to the command that starts inside. The caller closes the result.
func Wrap(command Command, limits Limits) (_ *Started, err error) {
	if err := Available(); err != nil {
		return nil, err
	}
	if len(limits.Grant.Network.Origins) > 0 {
		return nil, errors.New("a network grant with a list of origins is not supported yet: use \"all\", or remove it")
	}
	private, err := makePrivate(limits)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, private.temporary.close())
		}
	}()
	profile, err := build(command, limits, private)
	if err != nil {
		return nil, err
	}
	before := append(profile.arguments(Program), "--")
	return &Started{
		Path: Program, before: before, temporary: private.temporary,
		Args: slices.Concat(before, []string{command.Path}, command.Args[min(1, len(command.Args)):]),
		Env:  environment(command.Env, private),
	}, nil
}

// Close removes the temporary folder. It does nothing for a program that is not confined.
func (s *Started) Close() error {
	if s == nil {
		return nil
	}
	return s.temporary.close()
}

// Keep lets the program that replaces this process hold its temporary folder, until a later start removes it.
func (s *Started) Keep() error { return s.temporary.keep() }

// Check starts a program that does nothing with the same profile, for a caller that cannot see the start fail.
func (s *Started) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, checkLimit)
	defer cancel()
	try := exec.CommandContext(ctx, s.Path)
	try.Args, try.Env = append(slices.Clone(s.before), "/usr/bin/true"), s.Env
	var said strings.Builder
	try.Stderr = &said
	if err := try.Run(); err != nil {
		first, _, _ := strings.Cut(said.String(), "\n")
		return fmt.Errorf("%s: %w: %s", Program, err, strings.ToValidUTF8(first, "\uFFFD"))
	}
	return nil
}

// replaced are the variables that a confined program does not get from the client. CLAUDE_ENV_FILE is one, because what
// a hook writes there runs in the shell of the client, outside the sandbox.
var replaced = []string{"HOME", "TMPDIR", "TMPPREFIX", "CLAUDE_CONFIG_DIR", "SSH_AUTH_SOCK", "CLAUDE_ENV_FILE"}

func environment(env []string, private private) []string {
	result := slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains(replaced, name)
	})
	return append(result,
		"HOME="+private.home,
		"TMPDIR="+private.temporary.path,
		// zsh writes here-documents to /tmp without it.
		"TMPPREFIX="+private.temporary.path+"/zsh",
		"CLAUDE_CONFIG_DIR="+private.claude,
		// Python writes next to a script, and the copy of a package is read-only.
		"PYTHONDONTWRITEBYTECODE=1",
	)
}
