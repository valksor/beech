// Command beech gives every agent client the same packages, limited by directory and role.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/codemode"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/hooks"
	"github.com/valksor/beech/internal/launch"
	"github.com/valksor/beech/internal/ripscan"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/server"
	"github.com/valksor/beech/internal/sourcecheck"
)

const usage = `usage:
  beech mcp [--role <name>] [--run-tool] [--tools <search|direct>] [--profile <id>]
            [--session <handle>]
                                              MCP server on standard input and output, with --run-tool
                                              also a tool that runs programs outside the client's sandbox,
                                              with --tools direct each tool of an MCP server as its own tool
  beech host                                  JSON lines on standard input and output, for a program that
                                              hosts agents, see docs/hosts.md
  beech doctor [<directory>] [--role <name>] [--json] [--probe]
                                              inspect local configuration and saved status, with optional active probes
  beech history [list|on|off|clear] [--json]   manage the optional local activity history
  beech ui                                    the page of Beech in your browser, for 30 minutes after its last use
  beech connect <claude-code|codex|opencode> [--profile <path>] [--role <name>] [--run-tool]
                [--tools <search|direct>] [--mcp-from-host] [--ask]
                                              the MCP and hook entries for a client profile, and remember the
                                              profile, with --ask an "ask" of a hook goes to Claude Code
  beech connect other [--role <name>] [--run-tool] [--tools <search|direct>]
                                              the MCP entry for any other client, without hooks
  beech disconnect <claude-code|codex|opencode> [--profile <path>]
                                              forget a profile, and say which entry to remove
  beech migrate preview <claude-code|codex|opencode> [--profile <path>] [--project <path>] [--json]
                                              list what to review before moving a client setup into Beech
  beech source add <address> [--ref <ref>] [--name <name>] [--package <name>]...
                                              show a marketplace, ask, and add it, with --name the name of a
                                              source that has only skills, and with --package the packages of
                                              other repositories to read
  beech source validate <address> [--ref <ref>] [--json]
                                              stage and scan a source without adding it
  beech source choose <marketplace> [--add <name>]... [--remove <name>]...
                                              change which packages of other repositories are read, as an update
  beech source list [--json]                  the added marketplaces
  beech source show <marketplace> [--json]    what a marketplace contains
  beech source update <marketplace>           show what changed, ask, and switch to it
  beech source rollback <marketplace>         go back to the previous snapshot
  beech source rename <marketplace>           give what you set for a package to its new name in the marketplace,
                                              which update and rollback also ask
  beech source follow <marketplace>           apply new commits without approval, after a question
  beech source unfollow <marketplace>         stop that
  beech source remove <marketplace>           remove the marketplace, its snapshots and its data
  beech package remove <package>@<marketplace>
                                              remove a package from the rules and roles, and its data
  beech program add <name> <package> [--description <text>] [--arguments] -- <command> [<argument>...]
                                              declare a program of a package as read-only, or change it
  beech program remove <name>                 remove that, also from the rules and roles
  beech program list [--json]                 the declared programs
  beech run [--role <name>] [--project <directory>] [--session <handle>]
            <package> -- <command> [<argument>...]
                                              a program with the environment of a package
  beech search [<words>] [--kind <kind>] [--limit <n>]
  beech load <name> [--file <file>] [--kind <kind>] [-- <argument>...]
  beech call <tool> [--input <json>|-]
  beech write <tool> [--input <json>|-]       what the tools of "beech mcp" do, for a shell: find, read, run a
                                              read-only tool or a declared program, and run any other tool,
                                              each with [--role <name>] [--project <directory>]
                                              [--session <handle>] [--json], see docs/shell.md
  beech command <package>:<command> [--role <name>] [-- <argument>...]
                                              start a command or a skill in a terminal, also one that only a
                                              person may run, without a session
  beech secret set <package>:<server> <VARIABLE> [--expires <YYYY-MM-DD>]
  beech secret set <name> <VARIABLE> [--expires <YYYY-MM-DD>]
  beech secret set <package> --scripts <VARIABLE> [--expires <YYYY-MM-DD>]
                                              store a value for a server of a package, for one that you
                                              added, or for the programs of a package
  beech secret list [--json]                  the stored and the missing values, without the values
  beech secret remove <package>:<server> <VARIABLE>
  beech secret remove <name> <VARIABLE>
  beech secret remove <package> --scripts <VARIABLE>
  beech option set <package> <key>            store a value that a package asks for in "userConfig"
  beech option list [--json]                  those values, without the sensitive ones
  beech option remove <package> <key>
  beech project set <directory> --hooks <on|off|pinned> [--mirror-home[=<name>,...]] [--sandbox
                    [--git] [--read <path>]... [--write <path>]... [--program <name>]...
                    [--network <origin>|all]... [--decide] [--here-documents]]
                                              run the hooks of the project itself in clients other than
                                              Claude Code, with pinned only those that you approved,
                                              with --sandbox in the sandbox with that grant. In
                                              Claude Code, the shell wrapper of "beech connect"
                                              gives them the packages of Beech
  beech project lock [<directory>] [--file <lock>]
  beech project check [<directory>] [--file <lock>]
  beech project preview [<directory>] [--file <lock>] [--map <source>=<directory>]... [--json]
  beech project apply [<directory>] [--file <lock>] [--map <source>=<directory>]...
                                              capture, check, preview or restore a portable project setup
  beech project approve <directory>           show what changed, ask, and approve it
  beech project list [--json]                 the projects whose hooks Beech runs
  beech project remove <directory>            run them no longer
  beech server add <name> --url <url> [--header "<Name>: <value>"]...
  beech server add <name> [--env <NAME>=<value>]... -- <command> [<argument>...]
  beech server add <name> --json <declaration>
                                              add an MCP server that is in no package, or change it
  beech server remove <name>                  remove a server that you added, with its values and data
  beech server list [--json]                  the MCP servers, without contacting them
  beech server check <server> [--role <name>]
                                              connect to a server, and show and save its tools
  beech server approve <server>               check it, and approve the read-only marks of its tools
  beech server login <server> [--no-browser] [--client-id <id> [--client-secret]] [--scope <scope>]...
                                              log in to an HTTP server, for each client of Beech
  beech server logout <server>                remove that login
  beech runtime list [--json]                 the runtimes, and their versions now
  beech runtime set <name> <path> [--minimum <version>]
  beech runtime remove <name>
  beech hook <claude-code|codex> [--role <name>] [--profile <id>] [--session <handle>] [--ask]
             [--catalog]
                                              run the hooks of packages for the event on standard input,
                                              with --ask an "ask" of a hook goes to Claude Code, with
                                              --catalog only list the skills when a session starts
  beech rule list [--json]                    the rules, and their hooks
  beech rule set <name> (--dir <path> | --global) [--package <p>]... [--item <i>]... [--off <x>]...
                 [--env <NAME>=<value>]... [--required <h>]... [--required-program <h>=<program>]...
                 [--required-explicit <h>]... [--sandbox <p|*>]... [--mirror-home <p>[=<name>,...]]...
                                              with --sandbox the programs of <p>, or of each package that
                                              the rule turns on, run in a sandbox, and do not start without,
                                              with --mirror-home the programs of <p> get as HOME a folder
                                              that links your home, and of ".claude" the folder of Beech
                                              and the named items, for scripts with fixed paths
  beech grant set <p> [--git] [--read <path>]... [--write <path>]... [--program <name>]...
                  [--network <origin>|all]... [--decide] [--here-documents]
                                              what the programs of <p> get in the sandbox, in place of the
                                              grant before. A path is absolute or starts with ~/ or ./
                                              An origin is https://host[:port] or http://host[:port],
                                              and only programs that use a proxy reach it
  beech grant list [--json]                   the grants
  beech grant remove <p>
  beech rule remove <name>
  beech role list [--json]                    the roles
  beech role set <name> (--all | [--package <p>]... [--item <i>]...) [--write]
  beech role remove <name>
  beech show [<directory>] [--role <name>] [--json]
                                              what a caller gets there, and why not the rest
  beech export [<file>]                       your choices for another computer, without secrets and
                                              logins, see docs/second-computer.md
  beech import <file>                         show what a file of "beech export" gives, ask, and apply it
  beech version                               the version, the commit and the platform
  beech update [--prerelease]                  install a newer Beech archive from GitHub

<p> is <package>@<marketplace>, <i> is <p>/<skill|command|agent|server|program|hook>/<name> or server/<name> for a
server that you added, and <x> is <p> or <i>. <server> is the public name of a server, or <package>:<server>.
<h> is <p>/hook/<event>:<file>, or <p>/hook/<file> for each event of that file.
config.json is a plain file, so a secret does not belong in --env or --header: store it with "beech secret set",
and write ${NAME} in the declaration of the server`

func main() {
	sourcecheck.Scan = ripscan.Check
	runMain()
}

func runMain() {
	// The sandbox of Linux starts Beech itself inside.
	sandbox.RunRelay()
	ctx, stop := context.Background(), context.CancelFunc(func() {})
	// "run" replaces this process, and without a handler an ignored interrupt stays ignored in its program.
	if len(os.Args) < 2 || os.Args[1] != "run" {
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	}
	err := runWithBundle(ctx, os.Args[1:])
	stop()
	var ended *launch.Ended
	if errors.As(err, &ended) {
		ended.Exit()
	}
	if err != nil {
		// An error can quote a file name or a message of a Git server.
		fmt.Fprintln(os.Stderr, "beech:", escapeLines(err.Error()))
		if errors.As(err, new(usageError)) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "source":
			return runSource(ctx, args[1:])
		case "package":
			return runPackage(ctx, args[1:])
		case "rule":
			return runRule(ctx, args[1:])
		case "project":
			return runProject(ctx, args[1:])
		case "grant":
			return runGrant(ctx, args[1:])
		case "hook":
			return runHook(ctx, args[1:])
		case "host":
			return runHost(ctx, args[1:])
		case "ui":
			return runUI(ctx, args[1:])
		case hooks.WorkerCommand: // not in the usage, because only "beech hook" starts it
			return runHookWorker(ctx, args[1:])
		case codemode.WorkerCommand: // not in the usage, because only "beech mcp" starts it
			return runExecuteWorker(args[1:])
		case wrapCommand:
			return runWrapPlan(ctx)
		case "role":
			return runRole(ctx, args[1:])
		case "show":
			return runShow(args[1:])
		case "doctor":
			return runDoctor(ctx, args[1:])
		case "history":
			return runHistory(ctx, args[1:])
		case "migrate":
			return runMigrate(args[1:])
		case "export":
			return runExport(ctx, args[1:])
		case "import":
			return runImport(ctx, args[1:])
		case "run":
			return runProgram(ctx, args[1:])
		case "command":
			return runCommand(ctx, args[1:])
		case "search":
			return runSearch(ctx, args[1:])
		case "load":
			return runLoad(ctx, args[1:])
		case "call", "write":
			return runCall(ctx, args[0], args[1:])
		case "program":
			return runPrograms(ctx, args[1:])
		case "secret":
			return runSecret(ctx, args[1:])
		case "option":
			return runOption(ctx, args[1:])
		case "server":
			return runServer(ctx, args[1:])
		case "runtime":
			return runRuntime(ctx, args[1:])
		case "version":
			return runVersion(os.Stdout, args[1:])
		case "update":
			return runUpdate(ctx, os.Stdout, args[1:])
		case "connect":
			return runConnect(ctx, args[1:])
		case "disconnect":
			return runDisconnect(ctx, args[1:])
		}
	}
	if len(args) == 0 || args[0] != "mcp" {
		return errors.New("unknown command\n" + usage)
	}
	flags := flag.NewFlagSet("mcp", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	role := flags.String("role", "", "")
	runTool := flags.Bool("run-tool", false, "")
	tools := config.ToolsFlag(flags)
	profile := flags.String("profile", "", "")
	handle := flags.String("session", "", "")
	if err := flags.Parse(args[1:]); err != nil {
		return fmt.Errorf("%w\n%s", err, usage)
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q\n%s", flags.Arg(0), usage)
	}
	var given *string
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "role" {
			given = role
		}
	})
	caller := bound(callerFrom(given), flags, handle)
	caller.RunTool, caller.Direct, caller.Profile = *runTool, *tools == config.ToolsDirect, *profile
	// A write to a client that is gone must fail and not end Beech, which has programs to end.
	broken := make(chan os.Signal, 1)
	signal.Notify(broken, syscall.SIGPIPE)
	defer signal.Stop(broken)
	// A closed terminal sends SIGHUP, and programs in their own process groups do not get it.
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGHUP)
	defer stop()
	err := server.Run(ctx, caller, os.Stdin, os.Stdout)
	if ctx.Err() != nil {
		return nil // a stop signal is the normal end
	}
	return err
}

// callerFrom never fails: a host may refuse to start a turn when an MCP server does not start.
// The server reports the problem through its tools.
func callerFrom(flagRole *string) catalog.Caller {
	var envRole *string
	if value, ok := os.LookupEnv(scope.RoleEnv); ok {
		envRole = &value
	}
	return callerWith(flagRole, envRole)
}

func callerWith(flagRole, envRole *string) catalog.Caller {
	var caller catalog.Caller
	caller.Role, caller.RoleErr = scope.Role(flagRole, envRole)
	caller.RoleGiven = flagRole != nil || envRole != nil
	caller.Dir, caller.DirErr = os.Getwd()
	return caller
}
