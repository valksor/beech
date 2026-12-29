package main

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/server"
)

// usageError ends Beech with the exit code 2: the command line or its input is wrong, and nothing ran.
type usageError struct{ error }

// toolFlags are those of each command that does what a tool of "beech mcp" does.
type toolFlags struct {
	*flag.FlagSet
	role, project, handle *string
	json                  *bool
}

func newToolFlags(name string) toolFlags {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	return toolFlags{
		FlagSet: flags, role: flags.String("role", "", ""), project: flags.String("project", "", ""),
		handle: flags.String("session", "", ""), json: flags.Bool("json", false, ""),
	}
}

// caller is who asks. A role or a session that the environment sets cannot be changed by a flag.
func (f toolFlags) caller() (catalog.Caller, error) {
	given := map[string]bool{}
	f.Visit(func(set *flag.Flag) { given[set.Name] = true })
	var role *string
	if given["role"] {
		role = f.role
	}
	caller := callerFrom(role)
	if given["project"] {
		if *f.project == "" {
			return caller, usageError{errors.New("the project directory is empty")}
		}
		caller.Dir, caller.DirErr = filepath.Abs(*f.project)
	}
	if err := errors.Join(caller.RoleErr, caller.DirErr); err != nil {
		return caller, usageError{err}
	}
	return bound(caller, f.FlagSet, f.handle), nil
}

// once calls the tool, prints its answer with show, and gives an error for one that failed.
func (f toolFlags) once(ctx context.Context, caller catalog.Caller, tool string, arguments any,
	show func(*mcp.CallToolResult) error,
) error {
	// A closed terminal sends SIGHUP, and programs in their own process groups do not get it.
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGHUP)
	defer stop()
	result, asked, err := server.Once(ctx, caller, tool, arguments)
	if ctx.Err() != nil {
		return errors.New("stopped")
	}
	if err != nil {
		return err
	}
	var failed error
	if result.IsError {
		failed = errors.New(cmp.Or(contentText(result), "the tool failed and gave no text"))
	}
	if asked {
		failed = errors.Join(failed, errors.New("a question for a person was declined, because this command cannot ask. "+
			"Use the MCP tools of Beech for this call"))
	}
	if result.IsError && inClientSandbox() {
		failed = errors.Join(failed, errors.New("this shell is in the sandbox of the client, where some programs of "+
			"packages cannot start or write. If that is the cause, use the MCP tools of Beech"))
	}
	switch {
	case *f.json:
		err = printJSON(os.Stdout, result)
	case !result.IsError:
		err = show(result)
	}
	return errors.Join(err, failed)
}

// inClientSandbox says that Claude Code or Codex runs this shell in its sandbox.
func inClientSandbox() bool {
	return os.Getenv("SANDBOX_RUNTIME") != "" || os.Getenv("CODEX_SANDBOX") != ""
}

// contentText is the text of an answer. What is not text is only named.
func contentText(result *mcp.CallToolResult) string {
	var parts []string
	for _, content := range result.Content {
		switch content := content.(type) {
		case *mcp.TextContent:
			parts = append(parts, content.Text)
		case *mcp.ImageContent:
			parts = append(parts, notText("image", content.MIMEType))
		case *mcp.AudioContent:
			parts = append(parts, notText("audio", content.MIMEType))
		case *mcp.ResourceLink:
			parts = append(parts, "["+content.URI+"]")
		case *mcp.EmbeddedResource:
			if content.Resource != nil && content.Resource.Text != "" {
				parts = append(parts, content.Resource.Text)
			} else {
				parts = append(parts, notText("resource", ""))
			}
		}
	}
	return strings.Join(parts, "\n")
}

func notText(kind, form string) string {
	return "[" + strings.TrimSpace(kind+" "+form) + ": use --json to get it]"
}

func printContent(result *mcp.CallToolResult) error {
	text := contentText(result)
	if text == "" && result.StructuredContent != nil {
		return printJSON(os.Stdout, result.StructuredContent)
	}
	return writeAnswer([]byte(escapeLines(strings.TrimSuffix(text, "\n"))+"\n"), nil)
}

func runSearch(ctx context.Context, args []string) error {
	flags := newToolFlags("search")
	kind, limit := flags.String("kind", "", ""), flags.Int("limit", 0, "")
	words, err := parse(flags.FlagSet, args)
	if err != nil {
		return usageError{err}
	}
	caller, err := flags.caller()
	if err != nil {
		return err
	}
	return flags.once(ctx, caller, "search", map[string]any{
		"query": strings.Join(words, " "), "kind": *kind, "limit": *limit,
	}, printMatches)
}

// printMatches prints one match in one or two lines, with the command that uses it.
func printMatches(result *mcp.CallToolResult) error {
	var found struct {
		Matches []struct {
			Name        string `json:"name"`
			Kind        string `json:"kind"`
			Description string `json:"description"`
			Package     string `json:"package"`
			CallWith    string `json:"call_with"`
			Note        string `json:"note"`
		} `json:"matches"`
		Total    int      `json:"total"`
		Problems []string `json:"problems"`
	}
	data, err := json.Marshal(result.StructuredContent)
	if err == nil {
		err = json.Unmarshal(data, &found)
	}
	if err != nil {
		return fmt.Errorf("read the matches: %w", err)
	}
	for _, match := range found.Matches {
		with := "load"
		switch {
		case match.CallWith == "call_read":
			with = "call"
		case match.CallWith != "":
			with = "write"
		}
		line(os.Stdout, "%s (%s of %s): beech %s %s", match.Name, match.Kind, cmp.Or(match.Package, "your servers"),
			with, catalog.ShellWord(match.Name))
		for _, text := range []string{match.Description, match.Note} {
			if text != "" {
				line(os.Stdout, "  %s", strings.Join(strings.Fields(text), " "))
			}
		}
	}
	line(os.Stdout, "%d of %d matches", len(found.Matches), found.Total)
	for _, problem := range found.Problems {
		line(os.Stderr, "beech: %s", problem)
	}
	return nil
}

func runLoad(ctx context.Context, args []string) error {
	var typed []string
	if split := slices.Index(args, "--"); split >= 0 {
		args, typed = args[:split], args[split+1:]
	}
	flags := newToolFlags("load")
	file, kind := flags.String("file", "", ""), flags.String("kind", "", "")
	values, err := parseWant(flags.FlagSet, args, 1)
	if err != nil {
		return usageError{err}
	}
	caller, err := flags.caller()
	if err != nil {
		return err
	}
	arguments := catalog.JoinArguments(typed)
	// Those of a prompt of a server are one JSON object, which gets no quotes.
	if len(typed) == 1 && strings.HasPrefix(typed[0], "{") && strings.Contains(values[0], "__") {
		arguments = typed[0]
	}
	return flags.once(ctx, caller, "load", map[string]any{
		"name": values[0], "arguments": arguments, "file": *file, "kind": *kind,
	}, printContent)
}

// runCall is "call", which only reads, and "write". They are two commands, because the permission rules of a client
// compare the start of a command, so a flag for writing could not be told apart.
func runCall(ctx context.Context, name string, args []string) error {
	flags := newToolFlags(name)
	input := flags.String("input", "{}", "")
	values, err := parseWant(flags.FlagSet, args, 1)
	if err != nil {
		return usageError{err}
	}
	arguments, err := objectFrom(ctx, *input, os.Stdin)
	if err != nil {
		return usageError{err}
	}
	caller, err := flags.caller()
	if err != nil {
		return err
	}
	tool, err := server.Through(catalog.Resolve(caller), values[0], name == "write")
	if err != nil {
		return err
	}
	err = flags.once(ctx, caller, tool, map[string]any{"tool": values[0], "arguments": arguments}, printContent)
	// The tools of "beech mcp" name each other, and not this command.
	if err != nil && name == "call" && strings.Contains(err.Error(), "is not a read-only tool") {
		err = errors.Join(err, errors.New("in a shell: beech write "+catalog.ShellWord(values[0])))
	}
	return err
}

// objectFrom reads the arguments of a tool, with "-" from standard input.
func objectFrom(ctx context.Context, input string, stdin io.Reader) (jsontext.Value, error) {
	value := jsontext.Value(input)
	if input == "-" {
		var data []byte
		var err error
		read := make(chan struct{})
		go func() {
			defer close(read)
			data, err = io.ReadAll(stdin)
		}()
		// An input that nobody closes must not hold the command when it has to end.
		select {
		case <-read:
		case <-ctx.Done():
			return nil, errors.New("stopped")
		}
		if err != nil {
			return nil, fmt.Errorf("read the input: %w", err)
		}
		value = data
	}
	var members map[string]jsontext.Value
	if err := json.Unmarshal(value, &members); err != nil {
		return nil, fmt.Errorf("the input is not a JSON object: %w", err)
	}
	if members == nil {
		return nil, errors.New("the input is not a JSON object, but null")
	}
	return value, nil
}
