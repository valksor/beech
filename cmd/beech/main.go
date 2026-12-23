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

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/server"
)

const usage = `usage:
  beech mcp [--role <name>]                   MCP server on standard input and output
  beech source add <address> [--ref <ref>]    show a marketplace, ask, and add it
  beech source list [--json]                  the added marketplaces
  beech source show <marketplace> [--json]    what a marketplace contains
  beech run [--role <name>] [--project <directory>] <package> -- <command> [<argument>...]
                                              a program with the environment of a package
  beech runtime list [--json]                 the runtimes, and their versions now
  beech runtime set <name> <path> [--minimum <version>]
  beech runtime remove <name>
  beech rule list [--json]                    the rules
  beech rule set <name> (--dir <path> | --global) [--package <p>]... [--item <i>]... [--off <x>]...
  beech rule remove <name>
  beech role list [--json]                    the roles
  beech role set <name> (--all | [--package <p>]... [--item <i>]...) [--write]
  beech role remove <name>
  beech show [<directory>] [--role <name>] [--json]
                                              what a caller gets there, and why not the rest

<p> is <package>@<marketplace>, <i> is <p>/<skill|command|agent>/<name>, and <x> is <p> or <i>`

func main() {
	ctx, stop := context.Background(), context.CancelFunc(func() {})
	// "run" replaces this process, and without a handler an ignored interrupt stays ignored in its program.
	if len(os.Args) < 2 || os.Args[1] != "run" {
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	}
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		// An error can quote a file name or a message of a Git server.
		fmt.Fprintln(os.Stderr, "beech:", escapeLines(err.Error()))
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "source":
			return runSource(ctx, args[1:])
		case "rule":
			return runRule(ctx, args[1:])
		case "role":
			return runRole(ctx, args[1:])
		case "show":
			return runShow(args[1:])
		case "run":
			return runProgram(args[1:])
		case "runtime":
			return runRuntime(ctx, args[1:])
		}
	}
	if len(args) == 0 || args[0] != "mcp" {
		return errors.New("unknown command\n" + usage)
	}
	flags := flag.NewFlagSet("mcp", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	role := flags.String("role", "", "")
	if err := flags.Parse(args[1:]); err != nil {
		return fmt.Errorf("%w\n%s", err, usage)
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q\n%s", flags.Arg(0), usage)
	}
	var given *string
	flags.Visit(func(*flag.Flag) { given = role })
	err := server.Run(ctx, callerFrom(given), &mcp.StdioTransport{})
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
