// Command beech-record records how a client starts hooks, MCP servers and its shell wrapper.
// It is a development tool. Run it for each new client version, with a temporary client profile
// and its own scripted model, so that it needs no account.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"
)

const usage = `usage:
  beech-record hook  <log> <client>     log one hook event, and answer as the event text asks
  beech-record mcp   <log>              MCP server with test tools
  beech-record wrap  <log> <command>    log one shell command and run it unchanged
  beech-record model <log> <script>     scripted model for Claude Code and Codex, on loopback
  beech-record neutral <log> [<old>=<new>]...
                                        print a log as test data: no IDs, no search path, no model traffic,
                                        and each old text replaced. Read the output before you commit it.`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "beech-record:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("missing arguments\n%s", usage)
	}
	mode, log, rest := args[0], recorder(args[1]), args[2:]
	switch {
	case mode == "hook" && len(rest) == 1:
		return hook(log, rest[0])
	case mode == "mcp" && len(rest) == 0:
		return serveMCP(log)
	case mode == "wrap":
		return wrap(log, rest)
	case mode == "model" && len(rest) == 1:
		return serveModel(log, rest[0])
	case mode == "neutral":
		return neutral(os.Stdout, log, rest)
	}
	return fmt.Errorf("unknown arguments\n%s", usage)
}

type recorder string

// add appends one line. O_APPEND keeps lines of parallel processes apart.
func (r recorder) add(kind string, value any) error {
	line, err := json.Marshal(map[string]any{"at": time.Now().UnixMicro(), "kind": kind, "value": value})
	if err != nil {
		return fmt.Errorf("encode record: %w", err)
	}
	f, err := os.OpenFile(string(r), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open log: %w", err)
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("write log: %w", err)
	}
	return f.Close()
}

// process describes this process. It logs only the names of variables, because values can be secrets.
func process() map[string]any {
	dir, _ := os.Getwd() // reason: an empty directory in the record shows the failure
	names, shown := []string{}, map[string]string{}
	safe := []string{"CLAUDE_CONFIG_DIR", "CLAUDE_PROJECT_DIR", "CLAUDE_CODE_SESSION_ID", "CODEX_HOME", "BEECH_ROLE", "BEECH_SESSION", "PATH", "HOME", "PWD"}
	for _, entry := range os.Environ() {
		name, value, _ := strings.Cut(entry, "=")
		names = append(names, name)
		if slices.Contains(safe, name) {
			shown[name] = value
		}
	}
	slices.Sort(names)
	return map[string]any{"cwd": dir, "env_names": names, "env": shown}
}

func wrap(log recorder, args []string) error {
	record := process()
	record["args"] = args
	if err := log.add("wrap", record); err != nil {
		return err
	}
	return syscall.Exec("/bin/sh", append([]string{"sh", "-c"}, args...), os.Environ())
}
