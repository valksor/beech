package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/launch"
	"github.com/valksor/beech/internal/mirror"
	"github.com/valksor/beech/internal/projecthooks"
	"github.com/valksor/beech/internal/store"
)

// wrapCommand is not in the usage, because only the shell wrapper starts it.
const wrapCommand = "wrap-plan"

// unchanged is each answer that is not for a hook of the project. The wrapper then runs the command as it got it.
const unchanged = "unchanged\n"

// runWrapPlan says what the shell wrapper changes for the command on standard input. It writes the command nowhere
// else than into the answer.
func runWrapPlan(ctx context.Context) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("beech wrap-plan failed by a fault of its own")
		}
	}()
	command, err := readEvent(ctx, os.Stdin)
	if err != nil {
		return err
	}
	answer, err := wrapPlan(os.Environ(), string(command))
	return writeAnswer([]byte(answer), err)
}

// wrapPlan answers only for a hook command of the project that a person switched on, with the same text.
func wrapPlan(env []string, command string) (string, error) {
	directory := os.Getenv("CLAUDE_PROJECT_DIR")
	if directory == "" {
		return unchanged, nil
	}
	caller := callerFrom(nil)
	caller.Dir, caller.DirErr = directory, nil
	caller.Profile = os.Getenv("CLAUDE_CONFIG_DIR")
	if caller.Profile == "" {
		var err error
		if caller.Profile, err = connect.DefaultDir(config.ClientClaude); err != nil {
			return "", err
		}
	}
	view := catalog.Resolve(caller)
	if view.Home == "" || view.Directory == "" {
		return unchanged, nil
	}
	// reason: the view has reported a broken file, and the last valid copy applies here too
	settings, _ := config.Load(view.Home)
	if _, on := settings.Project(view.Directory, view.MainDirectory); !on {
		return unchanged, nil
	}
	project := projecthooks.Load(settings, view.Directory, view.MainDirectory)
	// A hook that waits for an approval gets nothing of Beech. "beech show" reports it.
	covered := !project.Disabled && slices.ContainsFunc(project.Hooks, func(h projecthooks.Hook) bool {
		return h.Command == command && projecthooks.Wrapped(h) && !project.Unapproved(h)
	})
	if !covered {
		return unchanged, nil
	}
	wrapped, err := launch.PrepareWrapped(view, env, command)
	if err != nil {
		return "", err
	}
	// Each of these has its own line.
	if strings.ContainsRune(wrapped.Config+wrapped.Home, '\n') {
		return unchanged, nil
	}
	answer := "config " + wrapped.Config + "\n"
	if wrapped.Home != "" {
		answer += "home " + wrapped.Home + "\n"
	}
	if wrapped.Command != "" {
		answer += "command " + wrapped.Command + "\n"
	}
	return answer + "beech-wrap end\n", nil
}

// printWrapperSetup writes the shell wrapper and prints the third entry, which only Claude Code has.
func printWrapperSetup(profile config.Profile) error {
	if profile.Client != config.ClientClaude {
		return nil
	}
	home, err := store.Open()
	if err != nil {
		return err
	}
	// Before the entry is shown: without the file, Claude Code would start no command.
	if err := connect.WriteWrapper(home.Dir()); err != nil {
		return err
	}
	setup, err := connect.PrepareWrapper(home.Dir(), profile)
	if err != nil {
		return err
	}
	line(os.Stdout, "The shell wrapper is optional. You need it only for a project whose own Claude Code hooks look "+
		"for plugins.")
	line(os.Stdout, "Then add this to %s, and keep the other values that \"env\" has:", setup.File)
	line(os.Stdout, "")
	fmt.Println(escapeLines(setup.Entry))
	line(os.Stdout, "")
	line(os.Stdout, "Remove this entry before you remove Beech or its home folder: without the file, Claude Code "+
		"starts no command.")
	return nil
}

// printWrapperRemoval says which entry to remove for a profile that is forgotten.
func printWrapperRemoval(out io.Writer, profile config.Profile, file string) {
	if profile.Client == config.ClientClaude {
		line(out, "If you added CLAUDE_CODE_SHELL_PREFIX, remove it from %s. Do that before you remove Beech: "+
			"without the wrapper file, Claude Code starts no command.", file)
	}
}

// tidy is the part of the cleanup that the store does not know: the mirrored homes and the shell wrapper.
func tidy(home store.Store) error {
	err := mirror.Cleanup(home.Dir())
	// reason: Load also writes the valid copy, and a refused change must leave each file as it is
	settings, _, _ := config.Read(home.Dir())
	if slices.ContainsFunc(settings.Profiles, func(p config.Profile) bool { return p.Client == config.ClientClaude }) {
		err = errors.Join(err, connect.WriteWrapper(home.Dir()))
	}
	return err
}
