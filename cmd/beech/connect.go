package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/connect"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/store"
)

// profileOf is the profile that the arguments name. A nil folder means the default one of the client.
func profileOf(client string, folder *string) (config.Profile, error) {
	dir, err := connect.DefaultDir(client)
	if err != nil {
		return config.Profile{}, err
	}
	if folder != nil {
		if *folder == "" {
			return config.Profile{}, errors.New("the profile is empty")
		}
		// Links stay as they are, because the path is what the client gets.
		if dir, err = filepath.Abs(*folder); err != nil {
			return config.Profile{}, fmt.Errorf("make %s absolute: %w", *folder, err)
		}
	}
	return config.Profile{Client: client, Directory: dir}, nil
}

// runConnect prints the entry also without a terminal. Only to remember the profile needs one.
func runConnect(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("connect", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	folder := flags.String("profile", "", "")
	role := flags.String("role", "", "")
	runTool := flags.Bool("run-tool", false, "")
	tools := config.ToolsFlag(flags)
	fromHost := flags.Bool("mcp-from-host", false, "")
	ask := flags.Bool("ask", false, "")
	values, err := parseWant(flags, args, 1)
	if err != nil {
		return err
	}
	var givenFolder, givenRole *string
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "profile":
			givenFolder = folder
		case "role":
			givenRole = role
		}
	})
	if values[0] == connect.ClientOther {
		if givenFolder != nil || *fromHost || *ask {
			return errors.New("--profile, --mcp-from-host and --ask cannot be used for other, which has no profile")
		}
		if givenRole != nil {
			if err := knownRole(*givenRole); err != nil {
				return err
			}
		}
		return printOther(*role, *runTool, *tools)
	}
	profile, err := profileOf(values[0], givenFolder)
	if err != nil {
		return err
	}
	profile.RunTool, profile.Tools, profile.MCPFromHost, profile.Ask = *runTool, *tools, *fromHost, *ask
	info, err := os.Stat(profile.Directory)
	switch {
	case err != nil:
		return fmt.Errorf("the profile folder: %w", err)
	case !info.IsDir():
		return fmt.Errorf("the profile %q is not a folder", profile.Directory)
	case profile.Ask && config.NoAsk(profile.Client) != "":
		return fmt.Errorf("--ask cannot be used for %s: %s", profile.Client, config.NoAsk(profile.Client))
	case profile.MCPFromHost && (givenRole != nil || profile.RunTool || profile.Tools != ""):
		return errors.New("--mcp-from-host cannot be used with --role, --run-tool or --tools direct, " +
			"because the host makes the entry")
	}
	if givenRole != nil {
		if err := knownRole(*givenRole); err != nil {
			return err
		}
		profile.Role = *givenRole
	}
	// A relative BEECH_HOME is refused here, before anything is printed.
	if _, err := store.Open(); err != nil {
		return err
	}
	if err := printSetup(profile); err != nil {
		return err
	}
	if err := printHookSetup(profile); err != nil {
		return err
	}
	if err := printWrapperSetup(profile); err != nil {
		return err
	}
	return apply(ctx, func(settings *config.Config) (change, error) {
		result := change{title: "profile " + profile.ID(), new: profile}
		index := slices.IndexFunc(settings.Profiles, func(p config.Profile) bool { return p.ID() == profile.ID() })
		if index < 0 {
			settings.Profiles = append(settings.Profiles, profile)
		} else {
			result.old, settings.Profiles[index] = settings.Profiles[index], profile
		}
		return result, nil
	})
}

// knownRole refuses a role that no agent can have.
func knownRole(name string) error {
	if name == "" {
		return errors.New("the role is empty")
	}
	settings, err := current()
	if err != nil {
		return err
	}
	if _, ok := settings.Roles[name]; !ok && name != scope.DefaultRole {
		return fmt.Errorf("no role has the name %q: \"beech role list\" shows the names", name)
	}
	return nil
}

// printOther prints the entry for a client that Beech does not know. Beech remembers nothing about it.
func printOther(role string, runTool bool, tools string) error {
	entry, err := connect.PrepareOther(role, runTool, tools)
	if err != nil {
		return err
	}
	line(os.Stdout, "Add this entry to the MCP settings of the client. Most clients read this form:")
	line(os.Stdout, "")
	fmt.Println(escapeLines(entry))
	line(os.Stdout, "")
	line(os.Stdout, "The hooks of packages do not run in this client, and required hooks do not block there. Only the "+
		"tools of Beech itself run their hooks.")
	return nil
}

func printSetup(profile config.Profile) error {
	if profile.MCPFromHost {
		line(os.Stdout, "A host gives this profile the entry, so there is no MCP entry to add.")
		return nil
	}
	setup, err := connect.Prepare(profile)
	if err != nil {
		return err
	}
	line(os.Stdout, "Beech does not edit the files of a client. Add the entry to %s.", setup.File)
	if setup.Add != "" {
		line(os.Stdout, "Run this command:")
		line(os.Stdout, "  %s", setup.Add)
		line(os.Stdout, "If the profile already has an entry \"beech\", run this first:")
		line(os.Stdout, "  %s", setup.Remove)
		// The command for the default profile names no folder, so this value of the shell would choose one.
		standard, err := connect.DefaultDir(profile.Client)
		if err != nil {
			return err
		}
		if _, ok := os.LookupEnv("CLAUDE_CONFIG_DIR"); ok && profile.Directory == standard {
			line(os.Stdout, "Your shell has CLAUDE_CONFIG_DIR. Remove it first, or the command changes another profile.")
		}
		line(os.Stdout, "The entry that the command makes:")
	}
	line(os.Stdout, "")
	fmt.Println(escapeLines(setup.Entry))
	line(os.Stdout, "")
	if profile.Role == "" {
		line(os.Stdout, "The entry has no role, so a role from BEECH_ROLE of the host is used.")
	}
	return nil
}

// printHookSetup prints the second entry. A host that gives the MCP entry does not give this one.
func printHookSetup(profile config.Profile) error {
	setup, err := connect.PrepareHooks(profile)
	if err != nil {
		return err
	}
	if profile.Client == config.ClientOpenCode {
		home, err := store.Open()
		if err != nil {
			return err
		}
		// Before the entry is shown: OpenCode goes on without a plugin that is not there.
		if err := connect.WriteBridge(home.Dir()); err != nil {
			return err
		}
	}
	line(os.Stdout, "")
	line(os.Stdout, "Hooks are optional. Only with this second entry do the hooks of packages run in this client, "+
		"do required hooks block, and does a session start with the list of skills.")
	line(os.Stdout, "Add it to %s, and keep the hooks that the file already has:", setup.File)
	line(os.Stdout, "")
	fmt.Println(escapeLines(setup.Entry))
	line(os.Stdout, "")
	if profile.Client == config.ClientCodex {
		line(os.Stdout, "Codex skips a hook until you trust it. Open /hooks in Codex and trust each entry.")
	}
	if profile.Client == config.ClientOpenCode {
		line(os.Stdout, "OpenCode goes on without the hooks when it cannot load the bridge file of this entry, or when "+
			"the settings of a project turn the plugin \"beech\" off.")
	}
	if profile.Ask {
		line(os.Stdout, "Warning: with --ask, an \"ask\" of a hook goes to Claude Code. Use it only for a terminal "+
			"where a person is present, because some hosts approve each such request.")
	}
	return nil
}

func runDisconnect(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("disconnect", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	folder := flags.String("profile", "", "")
	values, err := parseWant(flags, args, 1)
	if err != nil {
		return err
	}
	var givenFolder *string
	flags.Visit(func(*flag.Flag) { givenFolder = folder })
	// The folder of the client can be gone, so it is not checked.
	profile, err := profileOf(values[0], givenFolder)
	if err != nil {
		return err
	}
	var old config.Profile
	err = apply(ctx, func(settings *config.Config) (change, error) {
		index := slices.IndexFunc(settings.Profiles, func(p config.Profile) bool { return p.ID() == profile.ID() })
		if index < 0 {
			return change{}, fmt.Errorf("no profile %q of %s is remembered: \"beech show\" lists the profiles",
				profile.Directory, profile.Client)
		}
		old = settings.Profiles[index]
		settings.Profiles = slices.Delete(settings.Profiles, index, index+1)
		return change{title: "profile " + old.ID(), old: old}, nil
	})
	if err != nil {
		return err
	}
	hookSetup, err := connect.PrepareHooks(old)
	if err != nil {
		return err
	}
	line(os.Stdout, "If you added the hook entry, remove the hooks of Beech from %s.", hookSetup.File)
	printWrapperRemoval(os.Stdout, old, hookSetup.File)
	if old.MCPFromHost {
		line(os.Stdout, "The MCP entry of this profile comes from a host. Remove it there.")
		return nil
	}
	setup, err := connect.Prepare(old)
	if err != nil {
		return err
	}
	line(os.Stdout, "Now remove the entry \"beech\" from %s.", setup.File)
	if setup.Remove != "" {
		line(os.Stdout, "Run this command:")
		line(os.Stdout, "  %s", setup.Remove)
	} else if old.Client == config.ClientOpenCode {
		line(os.Stdout, "Delete \"beech\" under \"mcp\", \"servers\".")
	} else {
		line(os.Stdout, "Delete the table [mcp_servers.beech] and the tables below it.")
	}
	return nil
}
