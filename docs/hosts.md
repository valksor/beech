# Connect a host to Beech

This page is for a program that starts agents. We call it the **host**.

Beech keeps skills, commands, agents, MCP servers and hooks. A person installs them once. Rules and roles say what an agent gets in which directory. A **hook** is a program of a package that runs at an event, for example before a tool call. It can block the call.

With `beech host`, your program can:

- make a **session**: what one agent gets, for as long as you want;
- list it (`catalog`);
- run the hooks of your own events (`hook`);
- run a command that a person typed (`command`);
- give your helpers a smaller session, and hear when something changes;
- show what a person has to do (`status`), and log in to a server (`login`);
- show a page of Beech to the person, to read and approve (`open`).

## The one rule

**Refuse the tool call if Beech does not give a valid answer.** That is:

- `beech host` is not there, or it ends;
- the answer is an error;
- the answer is not one JSON object per line, or has another `id`;
- no answer came after `hook_seconds` seconds (see `hello`);
- `hello` did not give `"version": 1`.

Never run a call because Beech is silent.

## Connection

Start `beech host` without arguments. It is not a service: one process per host, and you stop it. All state is on disk. If you start it again, send `hello` and then `attach` for each session.

It takes its environment from you. Hooks get `HOME`, `PATH` and a few more values from it. Set `BEECH_HOME` if the store of Beech is not in `~/.beech`.

Write one JSON object per line to its standard input. Read one JSON object per line from its standard output. A line is at most 16 MB.

A request:

```json
{"id": 7, "method": "catalog", "params": {"handle": "bs_..."}}
```

An answer:

```json
{"id": 7, "result": {}}
{"id": 7, "error": {"code": "unknown_session", "message": "..."}}
```

- `id` is a text or a number. You choose it. Do not use it again while its request runs.
- An error for a line that Beech cannot read has `"id": null`.
- Requests run at the same time. Answers can come in another order. If one request depends on another, wait for the first answer.
- A wrong or unknown key in `params` is `bad_request`.
- When you close standard input, or send `SIGTERM`, Beech stops each running request and its programs, and ends. Keep standard input open until you have your answers.

## `hello`

Send it first. Each other method before it is `no_hello`.

```json
{"id": 1, "method": "hello", "params": {"version": 1, "host": {"name": "my-host", "version": "2.3"}}}
```

`host` is optional.

The result:

| Field | Meaning |
|---|---|
| `version` | `1` |
| `beech` | the version of Beech |
| `methods` | the methods that this Beech has |
| `limits.line_bytes` | longest line |
| `limits.result_bytes` | largest `result` of a `hook` request |
| `limits.hook_seconds` | after this time, treat a `hook` request as failed |

Another version is `unsupported_version`. Its `data.supported` lists the versions.

## `cancel`

`{"id": 9, "method": "cancel", "params": {"id": 7}}` stops the request `7`. That request answers `cancelled`, and its programs end. The result of `cancel` is `{"cancelled": true}`, or `false` if no such request runs. A cancelled `session` request can have taken effect already.

## `session`

A session has a **handle** and a **key**.

- The handle (`bs_...`) goes to the agent's client, in the environment value `BEECH_SESSION`.
- The key (`bk_...`) stays with you. Never give it to the agent. Never write it to a place that the agent can read.

Each request on a session needs `key`, unless the same `beech host` process made or attached the session. A wrong key is `wrong_key`.

`action` is `new`, `change`, `attach` or `end`.

### `new`

| Param | Needed | Meaning |
|---|---|---|
| `directory` | yes | absolute path of the project |
| `role` | no | a role of Beech. Without it, the client's own choice applies |
| `session_id` | no | your ID of this conversation. Hooks and package programs get it in place of the client's ID. Give it: see below |
| `client` | no | `claude-code` or `codex`. Without it, you use the tool names of Claude Code |
| `profile` | no | the folder of the client profile, or its ID from `beech show`. Needed for `client_hooks` |
| `client_hooks` | no | `true` if the client also runs the hook entry of Beech |
| `events` | no | the events that you can send (see the table below) |
| `tools` | no | the tool names that you can send, in the client's form. `["*"]` is all tools |
| `person` | no | `true` if you can ask a person. Default `false` |
| `commands` | no | `true` if a person can type commands in your program. Only then `command` works |
| `helper` | no | your sentence for "start your own helper". With it, `load` of an agent gives this sentence, not the text of the agent |
| `off` | no | items that are off (see below) |
| `hook_failure` | no | `"deny"`: each failure of a hook that can stop an action blocks it |
| `sandbox` | no | `"required"`: each program of a package runs in the sandbox (see below) |
| `max_grants` | no | the most that an approved grant can give in this session. Only with `sandbox` |

Without a `session_id`, your events have no ID. Then a hook runs only if it can block a tool call, or if a rule names it. For example, a hook at `SessionStart` does not run.

Some packages have commands that only a person may start. The hooks of such a package get your session ID only with `"commands": true`, or with a profile of Claude Code that has both entries of Beech. Else they run only if they can block a tool call, or if a rule names them.

A project can have hooks of its own in `.claude/settings.json`. They run only after a person turned them on with `beech project set`. With `client: "claude-code"`, Beech leaves them to the client, because Claude Code runs them itself. If you turned the hooks of Claude Code off, leave `client` out. Then Beech runs them with your events.

In a session with `"sandbox": "required"`, the hooks that Beech runs are in the sandbox too, and the person does not have to ask for it. With `client: "claude-code"`, Claude Code runs them itself, outside the sandbox. Each project has its own private folders. A person gives the hooks a grant with `beech project set <directory> --hooks on --sandbox`, followed by the flags of `beech grant set`, for example `--git` or `--read <path>`. If that grant is above `max_grants`, no hook of the project starts: `problems` names them, and at its event each one counts as failed.

Name only those events and tools that you really control. For a tool, this means: the client waits for your answer before it runs the call, together with its own hooks, and does not run the call if you are gone. An approval step that comes after the hooks is not enough.

The result:

| Field | Meaning |
|---|---|
| `handle`, `key` | see above |
| `send.events` | the events that you must send |
| `send.tools` | the tools whose tool events you must send |
| `environment` | set these values for the whole client process: `BEECH_SESSION` |
| `problems` | texts for a person. The session works |

A rule can **require** a hook. If a required hook needs an event or a tool that you do not name, and the client's entry does not run it, the request fails with `not_covered`. `data.missing` lists `hook`, `event` and `tool`. `UserPromptExpansion` is not an event of `hook`, so only the client's entry can cover it today.

### A required sandbox

With `"sandbox": "required"`, Beech confines each program that it starts for this session: hooks (also those that run later), MCP servers and their `headersHelper`, declared programs, the run tool and `beech run`. No rule is needed. [The sandbox](sandbox.md) says what a confined program can reach. A server that a person added gets nothing beyond that.

A person can approve more for a package with `beech grant set`. `max_grants` says how much of that you accept. Without it, you accept nothing.

```json
{"id": 2, "method": "session", "params": {"action": "new", "directory": "/home/ann/garden", "sandbox": "required", "max_grants": {"git": true, "read": ["~/notes"], "write": ["./out"], "programs": ["git"], "network": ["https://example.org"]}}}
```

| Member | Form | A grant is within it if |
|---|---|---|
| `git`, `decide`, `here_documents` | `true` or `false` | the member is `true` |
| `read` | paths: absolute, `~/...` or `./...` | each path is in one of them, or in one of `write` |
| `write` | the same | each path is in one of them |
| `programs` | names | each name is in the list |
| `network` | `"all"` or origins | each origin is in the list, or the member is `"all"`. `"all"` needs `"all"` |

Beech compares paths after it resolves `~`, `./` and links. A path of `max_grants` that leaves the project through a link of the project counts for nothing.

Beech does not cut a grant down. If one part of the grant of a package is above `max_grants`, no program of that package starts:

- the catalog gives its servers, tools and programs `needs_sandbox`;
- `problems` names its hooks. At its event, such a hook does not run and counts as failed;
- its skills, commands and agents stay.

If a required hook is above, `new` fails with `needs_sandbox`. `data.hooks` lists `hook` and `above`, in the form of `max_grants`. If a person approves more later, the required hook fails, so its call is denied.

On macOS, a confined program can still read the environment of other programs of the same user: see [the limits](sandbox.md#limits-on-macos). Keep secrets out of the environment of your own process, and be careful with `network` in `max_grants`.

On a computer that cannot confine a program, `new` fails with `sandbox_not_ready`, and the message says why.

### Items that are off

`off` is a list of references. It can only remove.

| Reference | What is off |
|---|---|
| `beds@garden` | a package |
| `beds@garden/skill/watering` | an item: `skill`, `command`, `agent`, `program` or `server` |
| `server/weather` | a server that a person added |
| `beds@garden/server/soil/drain` | one tool of a server |
| `beds@garden/hook/PreToolUse:guard.sh` | a hook. Without `PreToolUse:` it means each event |

You cannot turn off a required hook: `required_hook`.

### A child session

Make one for a helper that you start. It never gets more than its parent.

```json
{"id": 4, "method": "session", "params": {"action": "new", "parent": "bs_...", "agent": "beds:gardener", "read_only": true}}
```

| Param | Needed | Meaning |
|---|---|---|
| `parent` | yes | the handle of the parent session |
| `parent_key` | see above | the key of the parent |
| `agent` | no | the agent of a package that the helper runs |
| `read_only` | no | `true`: no tool that can change something, and no `run` and `beech run` |
| `session_id` | no | the ID of the helper's conversation. Default: that of the parent |
| `off` | no | further items that are off |

A child has no other params. It gets all other values from its parent, at each use. So a later change of the parent counts for the child too, and the end of the parent ends the child. The strict options of the parent (`hook_failure`, `sandbox`, `max_grants`) apply.

With an `agent`, the result also has:

| Field | Meaning |
|---|---|
| `brief` | the text to start the helper with, the same as `load` gives |
| `model` | the model that the agent names, or `""` |
| `client_tools.allowed` | the tools of your client that you must enforce. Not there if the agent names no tools |
| `client_tools.disallowed` | the tools of your client that the helper must not get |
| `unresolved` | names of MCP tools of the agent that fit no server, or more than one |

Beech itself enforces what the agent says about the tools of Beech: skills and commands need `Skill`, agents need `Task` or `Agent`, programs need `Bash`, and each MCP tool must be listed. A restricted form, as `Bash(git *)`, does not allow programs, because Beech cannot enforce the restriction. An agent without `tools` gets all that the parent has, without its `disallowedTools`.

A child can `change` only `session_id` and `off`.

### `change`

Give `handle` and at least one of `session_id`, `off`, `person`, `events`, `tools`, `client_hooks`, `helper`, `role`. A value that you give replaces the old one. `"role": ""` removes the role. You cannot change `sandbox` or `max_grants`.

The result has `send`, `problems` and `removed`: the references that the session loaded or called, got before this change, and does not get now. Tell the agent about them.

Send a change of `session_id` when your conversation gets a new ID, for example after a cleared conversation. The next call uses it.

### `attach`

After a restart of `beech host`: `{"action": "attach", "handle", "key"}`. The result has the stored values, also `sandbox` and `max_grants`, and `send`, `environment` and `problems`. It fails with `not_covered` if a required hook is now not covered. Then use `change` with `key`.

### `end`

`{"action": "end", "handle", "key"}` ends the session. The result is `{}`, also for a session that has ended. A session also ends 30 days after its last use.

### What the handle does

- It works in the project directory, below it, and in its Git worktrees.
- With a handle that is unknown, ended, expired, or used in another directory, the client gets **no items**. Hooks still run, but without a session ID, so hooks that may send data of a session do not run.
- An ended session keeps `hook_failure`, `sandbox` and `max_grants`. Its hooks that run later are still confined.
- A session that Beech cannot read counts as one with `sandbox: "required"` and no `max_grants`. An unknown handle does not.
- `BEECH_SESSION=none` means "no session".
- If your program has its own MCP client, start `beech mcp` yourself with the values of `environment`, in the project directory. Its tools are then those of the session.
- You can also write `--session <handle>` in the client's MCP entry. If it differs from `BEECH_SESSION`, the client gets nothing.
- Codex does not pass its environment to MCP servers. `beech connect codex` prints the `env_vars` line that passes `BEECH_SESSION` on.

## `catalog`

`{"handle": "bs_..."}` lists all that the session gets. The result is `items`, `not_run` and `problems`.

Each item has:

| Field | Items | Meaning |
|---|---|---|
| `ref` | all | stable reference, as in `off` |
| `name` | all | the name that the agent uses with the Beech tools |
| `kind` | all | `skill`, `command`, `agent`, `tool`, `server` or `program` |
| `description` | most | |
| `package` | of a package | `<package>@<marketplace>` |
| `revision` | of a package | the commit that the package is from |
| `argument_hint`, `argument_names` | skill, command | |
| `allowed_tools`, `disallowed_tools` | skill, command, agent | names of the client's tools. Enforce them yourself |
| `person_only` | skill, command | `true`: only a person may start it. Never start it for the agent |
| `model` | agent | |
| `settings` | skill, command, agent | what only the client can apply, as text: `effort`, `context`, `agent`, `maxTurns`, `isolation`, `background` |
| `skills` | agent | the skills that the agent needs from its start. Load them first |
| `server` | tool, server | the server |
| `claude_name` | tool | the name that hooks and texts use, `mcp__...` |
| `direct_name` | tool | the name with `--tools direct` |
| `read_only` | tool | a person approved that it only reads |
| `input_schema` | tool, program | |
| `tools_listed` | server | `false`: Beech has no saved tool list of it yet |
| `note` | server, tool | a server: what a person or an agent must do before it works. A tool: why it has no `direct_name` |
| `needs_sandbox` | server, tool, program | what the grant of the package has above `max_grants`, in the same form. Its program does not start |

`beech show <directory> --json` has the same list in `catalog`, for a terminal.

`not_run` lists the components of the packages of this session that Beech does not run, for example a language server. Your program can support them itself. Each has `marketplace`, `package`, `kind`, `name`, `file`, `digest` and `declaration`, which is the text of the package.

## `hook`

One request is one event.

| Param | Meaning |
|---|---|
| `handle`, `key` | the session |
| `event` | the name |
| `cwd` | the current directory, absolute. Default: the project directory |

and the fields of the event:

| Event | Fields | What the answer can do |
|---|---|---|
| `PreToolUse` | `tool`, `input`, `call_id` | allow, deny, ask, change the input |
| `PostToolUse` | `tool`, `input`, `call_id`, `result` or `truncated` | text for the agent, replace the result |
| `PostToolUseFailure` | `tool`, `input`, `call_id`, `error` | text |
| `PermissionRequest` | `tool`, `input` | allow, deny, none |
| `UserPromptSubmit` | `prompt` | deny, text |
| `SessionStart` | `source`: `startup`, `resume`, `clear`, `compact` or `fork` | text |
| `Stop` | `message`, `agent`, `continued` | continue the work |
| `SubagentStop` | `message`, `agent`, `continued` | continue the work |
| `SubagentStart` | `agent` | text for that agent only |
| `PreCompact` | `trigger`: `manual` or `auto`, `instructions` | deny, text |
| `PermissionDenied` | `tool`, `input`, `call_id`, `reason` | none |
| `TaskCreated`, `TaskCompleted` | `id`, `subject`, `description` | deny |
| `Interrupt` | `source`: `user`, `session` or `system`, `reason` | none |
| `PreModelSwitch` | `from`, `to` | allow, deny |
| `PostModelSwitch` | `from`, `to` | text |
| `Notification` | `type`, `message` | none |
| `SessionEnd` | `reason` | none |
| `CwdChanged` | `directory`: the one before. `cwd` is the new one | none |
| `DirectoryAdded` | `directory`, `source` | none |

- `tool` and `input` are in the form of the client (`client` of the session). `input` is an object. The five tool events need both.
- `message` is the last message of the agent. `agent` is its type. `continued` is `true` if a `Stop` hook already made the agent work on.
- `call_id` is the ID that the client gives the call. Give it if you have it.
- `result` is the result of the call, at most `result_bytes`. For a larger one, send `"truncated": true` in its place. The hook runs, and knows that it got no result.

Send the event **before** you do what it is about, and wait for the answer. Send `PostToolUse` before the agent reads the result.

### The answer

| Field | Meaning |
|---|---|
| `decision` | `allow`, `deny`, `ask` or `none` |
| `reason` | text for the agent |
| `message` | text for the person. Make it safe before you print it |
| `context` | text to add to what the agent reads |
| `input` | the input that you must run, if a hook changed it, or with `ask` |
| `result` | the result that the agent gets in place of the old one |
| `end_turn` | `true`: stop the agent's turn |
| `continue` | `true`: for `Stop` and `SubagentStop`, do not stop. Give the agent `reason` |
| `hooks` | the hooks that ran: `package`, `revision`, `hook`, `result`, `duration_ms`, `decided` |

`result` of a hook in `hooks` is `allow`, `deny`, `ask`, `none`, `failed`, `queued` (it runs later) or `missing` (a required hook that is not there).

- `none` means: no hook has an opinion. Your own permission rules apply. They also apply with `allow`.
- `deny`: do not do it. Give the agent `reason`. For `UserPromptSubmit`, show `reason` to the person, and do not send the prompt to the agent.
- A block **after** a call (`PostToolUse`, `PostToolUseFailure`) cannot undo it. Its text is in `context`, and `decision` is `none`.
- `ask`: ask a person, with the tool name and `input`. Show `message`. On yes, run exactly `input`. On no, give the agent `reason`. You get `ask` only if `person` is `true`. Else it is a `deny`.
- `Stop` and `SubagentStop` never give `deny`.
- Calls to the tools of Beech itself (`mcp__beech__...`) give `none` and an empty list. Beech runs those hooks on its own. You need not send them.

A hook that fails has `"result": "failed"`. It blocks only if a rule requires it, if it says so itself, or with `hook_failure: "deny"`.

### Who sends which event

The client can run the hook entry of Beech (`client_hooks`). Send only what `send` names:

- `PreToolUse` for your tools, because only you can ask a person;
- the other events only if the client's entry does not run them.

You can send other events too. They run.

If you and the client's entry send the same tool call (`PreToolUse`, `PostToolUse`, `PostToolUseFailure` with `call_id`), the hooks run **once**. The second sender gets the same answer. "The same" means: same `call_id`, `tool`, `input`, `cwd` and project. Anything else runs the hooks again.

On `ask`, the entry of the client gives no decision, and you ask the person. It waits at most 10 seconds for you to send the same call. If you do not, the entry blocks the call. So send each `PreToolUse` at once.

The entry also gets `context` for such a call. The agent may then see it twice.

## `command`

Call it only when a person typed a command or a skill. It also takes the ones that only a person may start. The session needs `"commands": true`, else `not_allowed`.

`{"handle": "bs_...", "name": "beds:frost", "arguments": "north bed"}`

Beech runs the `UserPromptExpansion` hooks. The result is one of:

- `{"status": "handled", "reply": "..."}`: a hook did the work. Show `reply` to the person. The agent gets nothing.
- `{"status": "prompt", "text": "...", "context": "..."}`: give the agent `text`, and `context` if it is there. `text` is the same as `load` gives.
- `{"status": "failed", "reason": "..."}`: show `reason`. The agent gets nothing.

Each can have `message`, a text for the person. Make each text of a hook safe before you print it. A name that is no command or skill of the session is `unknown_item`.

A person can also run `beech command beds:frost -- north bed` in a terminal. That has no session.

## `status`

`{}` for all profiles, or `{"handle": "bs_..."}` for one session. It contacts nothing.

| Field | Meaning |
|---|---|
| `sources` | `name`, `source`, `ref`, `commit`, `last_check`, `error` (of the last check) and `packages` with `name`, `version`, `revision` |
| `approvals` | new versions, and hooks and packages that this version of Beech can use for the first time, that wait for a person: `source`, `commit`, `reasons`, `command` |
| `logins` | `server`, `service`, `set`, and `ended`: `true` if the person has to log in again |
| `missing` | `server`, `variable` and `command` of a value that is not stored, or `message` about an option |
| `not_enforced` | hooks that do not run as the rules say: `client`, `profile`, `package`, `hook`, `event`, `reason` |
| `problems` | texts for a person |

A person runs each `command` in a terminal. You cannot run it for them.

## `login`

`action` is `start`, `finish` or `cancel`.

`{"action": "start", "server": "beds:soil"}`, with `handle` and `key` if the login is for a session. `server` is the name that a tool error gives. The result:

| Field | Meaning |
|---|---|
| `attempt` | the ID of this attempt |
| `address` | open it in a browser |
| `expires` | after this time the attempt has ended |
| `confirm` | what the login is for: `server`, `address`, `login_service`, `scopes`, `notes`. Show it to the person before you open `address` |

Beech waits for the browser on this computer. Then it sends a notice:

```json
{"method": "login", "params": {"attempt": "la_...", "ok": true, "reason": ""}}
```

If the browser is on another computer, the person copies the address that the browser ends at. Send it with `{"action": "finish", "attempt": "la_...", "address": "..."}`. The result is `{}`, or `login_failed`. An answer of another attempt is `login_failed`, and the attempt goes on.

`{"action": "cancel", "attempt": "la_..."}` ends an attempt. All attempts end with the connection.

A tool of `beech mcp` that needs a login fails with `_meta` `beech/error`: `{"code": "login_needed", "server": "...", "login": "..."}`. Give `login` to `start`.

## `open`

`{"page": "approval"}` opens a page of Beech in the browser of this computer. Only the person there can approve something on it. No method of `beech host` approves anything.

| Param | Needed | Meaning |
|---|---|---|
| `page` | yes | `sources`, `packages`, `rules`, `roles` or `approval` |
| `target` | no | what the page shows first, at most 200 bytes, for example the name of a source |

The result is `{"opened": true}` and nothing else. You get no address, and you cannot use the page.

`beech host` serves the page itself, on a port of `127.0.0.1`. A second `open` uses the same server, and opens it again. The server ends after 30 minutes without a request, when the person closes it there, and with `beech host`.

See [dashboard.md](dashboard.md) for what the page does.

If the person is at another computer, the page does not reach them. Show them the `command` of `status` then, to run in a terminal on this computer.

## Notice `changed`

A line without `id`. Beech looks for changes each second.

```json
{"method": "changed", "params": {"sessions": [{"handle": "bs_...", "added": [], "removed": ["..."], "loaded_and_removed": [], "send": {"events": [], "tools": []}}], "logins": [{"server": "soil", "ended": true}]}}
```

- `sessions` names only those sessions of this connection whose items or `send` changed. Use the new `send`. Tell the agent about `loaded_and_removed`.
- `logins` names logins that came, or that ended.

A change that you make with `session` is in its answer, and not told again. One change can come in two notices.

## Error codes

| Code | Meaning |
|---|---|
| `unsupported_version` | `hello` named another version |
| `no_hello` | send `hello` first |
| `bad_request` | the line or a param is wrong |
| `unknown_method` | no method has this name |
| `unknown_event` | no event has this name |
| `unknown_tool_shape` | Beech cannot read the tool or its input |
| `unknown_session` | no session has this handle |
| `wrong_key` | the key is wrong or missing |
| `ended_session` | the session ended or expired |
| `unknown_role` | no role has this name |
| `not_covered` | a required hook would not run |
| `required_hook` | `off` names a required hook |
| `sandbox_not_ready` | this computer cannot confine a program |
| `needs_sandbox` | a required hook needs more than `max_grants` |
| `unknown_item` | the name is no command, skill, agent or server of the session |
| `not_allowed` | the session may not do this |
| `login_failed` | the login did not work, or the attempt has ended |
| `too_large` | the line or the `result` is too large |
| `cancelled` | `cancel` stopped the request |
| `open_failed` | Beech cannot show its page on this computer |
| `internal` | Beech failed. Refuse the call |


## A complete example

The package `beds@garden` has a skill and two hooks: one adds a text at the start of a session, one blocks `rm -rf`. The host has no client entry, so it sends the events itself. `>` is the host, `<` is Beech. Your handle, key, paths, revision and times differ.

```jsonl example
> {"id":1,"method":"hello","params":{"version":1,"host":{"name":"sample","version":"1"}}}
< {"id":1,"result":{"version":1,"beech":"development","methods":["hello","cancel","session","catalog","hook","command","status","login","open"],"limits":{"line_bytes":16777216,"result_bytes":8388608,"hook_seconds":600}}}
> {"id":2,"method":"session","params":{"action":"new","directory":"/home/ann/garden","session_id":"spring-1","commands":true,"events":["SessionStart","PreToolUse","PostToolUse"],"tools":["*"]}}
< {"id":2,"result":{"handle":"bs_HANDLE","key":"bk_KEY","send":{"events":["PreToolUse","SessionStart"],"tools":["*"]},"environment":{"BEECH_SESSION":"bs_HANDLE"},"problems":[]}}
> {"id":3,"method":"catalog","params":{"handle":"bs_HANDLE"}}
< {"id":3,"result":{"items":[{"ref":"beds@garden/skill/watering","name":"beds:watering","kind":"skill","description":"How to water the beds.","package":"beds@garden","revision":"REVISION","person_only":false}],"not_run":[],"problems":[]}}
> {"id":4,"method":"hook","params":{"handle":"bs_HANDLE","event":"SessionStart","source":"startup"}}
< {"id":4,"result":{"decision":"none","context":"The beds are dry.","end_turn":false,"continue":false,"hooks":[{"package":"beds@garden","revision":"REVISION","hook":"SessionStart:soil.sh","result":"none","duration_ms":4,"decided":false}]}}
> {"id":5,"method":"hook","params":{"handle":"bs_HANDLE","event":"PreToolUse","call_id":"call-1","tool":"Bash","input":{"command":"ls beds"}}}
< {"id":5,"result":{"decision":"none","end_turn":false,"continue":false,"hooks":[{"package":"beds@garden","revision":"REVISION","hook":"PreToolUse:guard.sh","result":"none","duration_ms":3,"decided":false}]}}
> {"id":6,"method":"hook","params":{"handle":"bs_HANDLE","event":"PreToolUse","call_id":"call-2","tool":"Bash","input":{"command":"rm -rf beds"}}}
< {"id":6,"result":{"decision":"deny","reason":"Do not delete the beds.","end_turn":false,"continue":false,"hooks":[{"package":"beds@garden","revision":"REVISION","hook":"PreToolUse:guard.sh","result":"deny","duration_ms":3,"decided":true}]}}
> {"id":7,"method":"command","params":{"handle":"bs_HANDLE","name":"beds:watering"}}
< {"id":7,"result":{"status":"prompt","text":"Folder of this skill: FOLDER\nUse the Beech tools search and load to reach other skills, commands and agents.\n\nWater in the morning.\n"}}
> {"id":8,"method":"session","params":{"action":"change","handle":"bs_HANDLE","off":["beds@garden/skill/watering"]}}
< {"id":8,"result":{"send":{"events":["PreToolUse","SessionStart"],"tools":["*"]},"removed":["beds@garden/skill/watering"],"problems":[]}}
> {"id":9,"method":"session","params":{"action":"end","handle":"bs_HANDLE"}}
< {"id":9,"result":{}}
```
