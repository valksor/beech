# The tools of Beech from a shell

An agent without MCP, a script or you can use the packages of Beech with four commands. They do what the tools of `beech mcp` do, with the same rules, roles, sessions and hooks.

## Example

```
cd ~/garden
beech search pruning
beech load tools:pruning -- north bed
beech search --kind tool
beech call <tool> --input '{"bed": "north"}'
```

| Command | What it does |
|---|---|
| `beech search [<words>] [--kind <kind>] [--limit <n>]` | what the agent gets here, with the command that uses each match |
| `beech load <name> [--file <file>] [--kind <kind>] [-- <argument>...]` | the text of a skill, a command, an agent, a tool, a server, or a resource or prompt of a server |
| `beech call <tool> [--input <json>\|-]` | runs a read-only tool, or a program that you declared with `beech program add` |
| `beech write <tool> [--input <json>\|-]` | runs any other tool, if the role may write |

Each takes `--json`, `--role`, `--project` and `--session`. `--input -` reads the arguments from standard input.

The answer goes to standard output and each problem to standard error. The exit code is 0 for an answer, 1 if Beech, a hook or the tool refused or failed, and 2 for a wrong command line or input.

## Permissions of a client

`call` and `write` are two commands, so that a client can allow one and ask for the other. In Claude Code:

```
"permissions": {"allow": ["Bash(beech call --role reader --project /Users/me/garden *)"]}
```

**A rule such as `Bash(beech call *)` lets the agent choose its role and project.** Write both into the rule. Or set `BEECH_ROLE` and `BEECH_SESSION` for the agent: a flag with another value is then refused. An agent that can change its environment can still change them.

## Limits

- Each command starts the server of the tool again and ends it. A server that keeps something between two calls needs the MCP tools.
- Nobody can answer a question. If a server or a hook asks, the answer is no.
- What only a person may start stays hidden. `beech command` starts it in a terminal.
- In the shell sandbox of Claude Code or Codex, a program cannot write to your home folder, and on macOS it cannot start a sandbox of its own. So some servers, and packages in the sandbox of Beech, can fail there. Use the MCP tools for them.
