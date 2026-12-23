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

	"github.com/valksor/beech/internal/scope"
	"github.com/valksor/beech/internal/server"
)

const usage = `usage:
  beech mcp [--role <name>]                   MCP server on standard input and output
  beech source add <address> [--ref <ref>]    show a marketplace, ask, and add it
  beech source list [--json]                  the added marketplaces
  beech source show <marketplace> [--json]    what a marketplace contains`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		// An error can quote a file name or a message of a Git server.
		fmt.Fprintln(os.Stderr, "beech:", escapeLines(err.Error()))
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) > 0 && args[0] == "source" {
		return runSource(ctx, args[1:])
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
	err := server.New(callerFrom(given)).Run(ctx, &mcp.StdioTransport{})
	if ctx.Err() != nil {
		return nil // a stop signal is the normal end
	}
	return err
}

// callerFrom never fails: a host may refuse to start a turn when an MCP server does not start.
// The server reports the problem through its tools.
func callerFrom(flagRole *string) server.Caller {
	var envRole *string
	if value, ok := os.LookupEnv(scope.RoleEnv); ok {
		envRole = &value
	}
	var caller server.Caller
	caller.Role, caller.RoleErr = scope.Role(flagRole, envRole)
	caller.Dir, caller.DirErr = os.Getwd()
	return caller
}
