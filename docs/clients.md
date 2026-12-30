# What the clients do

Recorded with the real clients, temporary profiles and the scripted model of `beech-record`:
Claude Code 2.1.357 and Codex 0.180.0, on macOS. OpenCode has its own part below. The messages are in `testdata/clients/`.
Repeat the recording for a new client version, because these facts can change.

## MCP

| | Claude Code | Codex |
|---|---|---|
| Directory of the MCP server | The project directory, or the worktree | The same, also for several threads in one app server |
| Environment of the MCP server | The client's environment and the `env` of the entry. The entry wins | A few basic variables and the `env` of the entry. A role from the host environment does not arrive |
| Session ID in a tool call | No, only the call ID in `claudecode/toolUseId` | Yes, in `_meta`, with the call ID in `callId` |
| Tool descriptions | Hidden behind the client's tool search, unless the tool has `anthropic/alwaysLoad` in `_meta` | Inside the client's own JavaScript mode with current models |
| Tools without `readOnlyHint` | One at a time | Need an approval. With approvals set to `never`, they are refused, unless the entry has `default_tools_approval_mode = "approve"` |
| Tools with `readOnlyHint` | Run in parallel | Run in parallel |
| Changed tool list | The client subscribes to it | The switch `mcp_tool_list_changed` is off by default |
| Question to the person | Arrives in the terminal and at a host. Without either, the answer is `cancel` | Arrives in the terminal. With approvals set to `never`, the answer is `decline` |
| MCP prompts | A person types `/mcp__<server>__<prompt> <arguments>`. The agent cannot start one | Not supported |
| Server instructions | Up to 2 KB, according to its documentation | Only the first line, at most 250 characters. Tool descriptions are visible only after the agent searches for tools |

In Claude Code, the menu shows a prompt as `/<server>:<prompt> (MCP)`. Selecting it inserts the form with `mcp__`, and
only that form works when a person types it. Claude Code splits the typed text into words, keeps quoted words together,
and gives one word to each declared argument of the prompt. It drops the other words, but its model also sees the whole
typed text.

Both clients use MCP protocol 2026-07-28. A server cannot send a question during a call there. It returns an
input request, and the client repeats the call with the answer.

## Hooks

| | Claude Code | Codex |
|---|---|---|
| Deny, exit code 2 | Blocks the call | Blocks the call, also a patch |
| Ask | Asks the person. Without a person, it blocks | **The call continues** |
| Changed input | Used | Used |
| Hook crashes, is missing, or is too slow | **The call continues** | **The call continues** |
| Failed tool call | `PostToolUseFailure` | Shell: `PostToolUse` without the exit code. MCP: no event |
| Trust | None in the user profile | Each entry must be trusted once. Without that, the app server skips it without a message |
| Turned off at start | `disableAllHooks` in `--settings`. Callbacks of a host still run | `--disable hooks` |
| MCP prompt typed | `UserPromptExpansion`, with `command_source` `mcp` | - |

These events of Claude Code were recorded with 2.1.358:

| Event | A block, or exit code 2 |
|---|---|
| `PostToolBatch` | The agent stops before its next request. Added text reaches the agent |
| `TaskCreated`, `TaskCompleted` | The task is not created, or not completed |
| `ConfigChange` | The old settings stay |
| `PreModelSwitch` | The model stays. "Ask" is a refusal over the stream connection |
| `Elicitation`, `ElicitationResult` | The server gets `decline`. A hook can also give or change the answer |
| `PermissionDenied` | No effect. `retry` tells the agent that it can try again |
| `Setup`, `InstructionsLoaded`, `Interrupt` | No effect |
| `TeammateIdle` | Not recorded, because it does not occur without a terminal |

An event that Claude Code does not know in the settings gives a warning, and the other hooks run.

`prompt_id` in Claude Code is the same in all events of one prompt.

A host that uses Claude Code's stream connection gets its hook callback and the hook entry gets its event for the
same call at the same time, with the same `tool_use_id`. `PermissionRequest` has no call ID in the hook entry. If the
host closes the connection, Claude Code refuses the call.

## Preview a migration

Run `beech migrate preview <claude-code|codex|opencode>`. It lists skills,
server declaration types and field names, and name collisions. Use
`--profile <path>` for another profile or `--project <path>` to inspect another
project. The preview reads local files and leaves both setups unchanged.

| Client | Profile files | Project files |
|---|---|---|
| Claude Code | User MCP configuration and `skills/` | `.mcp.json`, local declarations in the user profile, and `.claude/skills/` |
| Codex | `config.toml` and `skills/` | `.codex/config.toml` and `.agents/skills/` |
| OpenCode | `opencode.json`, `opencode.jsonc`, and `skills/` | Direct and `.opencode/` configuration files in each ancestor, and `.opencode/skills/` |

Review server declarations with `beech server add`. Store credentials with
`beech secret set`. The preview omits declaration values, including environment
variables, arguments, URLs, and headers.

## OpenCode

Recorded with OpenCode 2.5.1 on macOS, in a temporary home with the scripted model.

`beech show <directory>` inspects the remembered profile and the project files
`opencode.json` and `opencode.jsonc`. It reads ancestors before descendants and
checks the `.opencode` directories after the project files. A later plugin entry
can disable or re-enable the bridge. An unreadable project file leaves hook
coverage unknown. The check cannot see configuration loaded by a running service,
managed settings, or environment overrides.

| | OpenCode |
|---|---|
| MCP entry | `mcp.servers` in `opencode.json` or `opencode.jsonc`. If both exist, both count, and the second wins |
| Tools of an MCP server | Named `<server>_<tool>`. Without `"codemode": false`, the agent reaches them only through code in the tool `execute` |
| Session ID in a tool call | Yes, in `_meta`, as `ai.opencode/sessionID` |
| Environment of the MCP server | That of OpenCode and the `environment` of the entry |
| Plugin | A folder by its absolute path under `plugins`, with options. A single file is skipped |
| An error in `execute.before` | Blocks the call, and the agent reads the text. Also after 35 seconds |
| An error in the hook `prompt` | The prompt is refused, and the person sees only `UnexpectedStatus: 500` |
| Changed input, changed result | Used, also for a call inside `execute` |
| The plugin throws at its start, or has a syntax error | **OpenCode continues without it, and says nothing** |
| Command with another exit code than 0 | A call that worked, with the code in its result |
| Synthetic message | With `resume: false` it waits for the next request. Without, a session that stopped goes on |
| End of a turn | The event `session.execution.succeeded`. `opencode run` ends right after it |
| Edits | `edit` and `write`, or `patch` in the form of Codex with models of OpenAI |

A plugin gets the MCP server and the tool as `info.options.namespace` and `info.name`.

## Shell

- `CLAUDE_CODE_SHELL_PREFIX` in the user settings gets each hook command, stdio MCP server and Bash call as one
  argument, with variables and quotes unchanged. Hooks with an `args` list are not passed to it.
- With the shell sandbox of Claude Code on, the prefix program runs inside that sandbox. It cannot write to the home
  directory, and if it fails, the command does not run.
- In the shell sandbox of both clients, a program can read the home directory. It cannot write there and cannot start
  `sandbox-exec`.
