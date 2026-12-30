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
	"syscall"
	"time"

	"github.com/valksor/beech/internal/config"
)

// Program is the sandbox of macOS, by its full path so that no PATH chooses it. A test replaces it.
var Program = "/usr/bin/sandbox-exec"

// A test replaces it.
var system = runtime.GOOS

// checkLimit is how long the try of a sandbox can take.
const checkLimit = 10 * time.Second

// NoHereDocument is in what the shell of macOS prints when the sandbox refused its file for a here-document.
const NoHereDocument = "cannot create temp file for here document"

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
	// Refused, when set, hears of each host that the program could not reach, once.
	Refused func(host string)
}

// Started is the command that starts a program inside the sandbox.
type Started struct {
	Path      string
	Args, Env []string

	// check is the command line that runs a program of the system in the same sandbox.
	check     []string
	temporary temporary
	proxy     *proxy
	// signals go to the program through this pipe on Linux, where it does not get those of the outside.
	signals, received *os.File
	status, reported  *os.File
	system            string
}

// Executable checks the sandbox program on disk without running it.
func Executable() (string, error) {
	switch system {
	case "linux":
		return bwrapExecutable()
	case "darwin":
		return Program, seatbeltAvailable()
	default:
		return "", errors.New("Beech confines programs only on macOS and Linux")
	}
}

// Available says why this computer cannot confine a program.
func Available() error {
	switch system {
	case "darwin":
		return seatbeltAvailable()
	case "linux":
		_, err := findBwrap()
		return err
	}
	return errors.New("there is no sandbox for this system: Beech confines programs only on macOS and Linux")
}

// Supervised reports whether Beech has to stay the parent of the program: for its proxy, for the signals of Linux, or
// to see the shell of macOS fail at a here-document.
func Supervised(limits Limits) bool {
	return system != "darwin" || len(limits.Grant.Network.Origins) > 0 || !limits.Grant.HereDocuments
}

// Wrap is the one way from a command to the command that starts inside. The caller closes the result.
func Wrap(command Command, limits Limits) (_ *Started, err error) {
	if err := Available(); err != nil {
		return nil, err
	}
	// Before anything that Beech keeps open for the program is made.
	if err := closeInherited(); err != nil {
		return nil, err
	}
	origins, err := parseOrigins(limits.Grant.Network)
	if err != nil {
		return nil, err
	}
	private, err := makePrivate(limits)
	if err != nil {
		return nil, err
	}
	result := &Started{temporary: private.temporary, system: system}
	defer func() {
		if err != nil {
			err = errors.Join(err, result.Close())
		}
	}()
	env := environment(command.Env, private)
	if len(origins) > 0 {
		if result.proxy, err = startProxy(origins, system, command.Refused); err != nil {
			return nil, err
		}
		env = result.proxy.environment(env)
	}
	result.Env = env
	if system == "linux" {
		err = result.bwrap(command, limits, private)
	} else {
		err = result.seatbelt(command, limits, private)
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

// Files are what the start has to pass to the program as its files from 3 on.
func (s *Started) Files() []*os.File {
	if s == nil || s.received == nil {
		return nil
	}
	return []*os.File{s.received, s.reported}
}

// Signal sends a signal to the program, or to its whole group, where one from outside cannot reach it, and reports
// whether it did.
func (s *Started) Signal(signal syscall.Signal, group bool) bool {
	if s == nil || s.signals == nil {
		return false
	}
	sent := byte(signal)
	if group {
		sent |= toGroup
	}
	// reason: a program that has ended takes no signal, and the caller ends what is left anyway
	_, _ = s.signals.Write([]byte{sent})
	return true
}

// Refused are the hosts that the program could not reach.
func (s *Started) Refused() []string {
	if s == nil || s.proxy == nil {
		return nil
	}
	return s.proxy.hosts()
}

// Failed reports that the sandbox ended with its own error, before the program or in place of it.
func (s *Started) Failed(code int, stderr string) bool {
	switch {
	case s == nil:
		return false
	case s.system == "linux":
		return code == 1 && strings.HasPrefix(stderr, "bwrap: ") ||
			code == relayFailed && strings.HasPrefix(stderr, relayName+": ")
	}
	return (code == 64 || code == 65 || code == 71) && strings.HasPrefix(stderr, "sandbox-exec: ")
}

// Close ends the proxy and removes the temporary folder. It does nothing for a program that is not confined.
func (s *Started) Close() error {
	if s == nil {
		return nil
	}
	var failed []error
	if s.proxy != nil {
		failed = append(failed, s.proxy.close())
	}
	for _, file := range []*os.File{s.signals, s.received, s.status, s.reported} {
		if file != nil {
			failed = append(failed, file.Close())
		}
	}
	return errors.Join(append(failed, s.temporary.close())...)
}

// Keep lets the program that replaces this process hold its temporary folder, until a later start removes it.
func (s *Started) Keep() error { return s.temporary.keep() }

// Check starts a program that does nothing in the same sandbox, for a caller that cannot see the start fail.
func (s *Started) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, checkLimit)
	defer cancel()
	try := exec.CommandContext(ctx, s.check[0])
	try.Args, try.Env = slices.Clone(s.check), s.Env
	var said strings.Builder
	try.Stderr = &said
	if err := try.Run(); err != nil {
		first, _, _ := strings.Cut(said.String(), "\n")
		return fmt.Errorf("%s: %w: %s", s.check[0], err, strings.ToValidUTF8(first, "\uFFFD"))
	}
	return nil
}

// replaced are the variables that a confined program does not get from the client. CLAUDE_ENV_FILE is one, because what
// a hook writes there runs in the shell of the client, outside the sandbox.
var replaced = []string{"HOME", "TMPDIR", "TMPPREFIX", "CLAUDE_CONFIG_DIR", "SSH_AUTH_SOCK", "CLAUDE_ENV_FILE"}

// without removes the named variables.
func without(env, names []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains(names, name)
	})
}

func environment(env []string, private private) []string {
	return append(without(env, replaced),
		"HOME="+private.home,
		"TMPDIR="+private.temporary.path,
		// zsh writes here-documents to /tmp without it.
		"TMPPREFIX="+private.temporary.path+"/zsh",
		"CLAUDE_CONFIG_DIR="+private.claude,
		// Python writes next to a script, and the copy of a package is read-only.
		"PYTHONDONTWRITEBYTECODE=1",
	)
}
