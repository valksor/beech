# Hooks

A hook is a program of a package that runs when something happens in a session. Beech runs the hooks of packages only in a client that has its hook entry.

## Example

`beech connect claude-code` prints the hook entry. Add it. Then make one hook required:

```
beech rule set garden --dir ~/garden --package tools@garden --package seeds@garden \
  --required seeds@garden/hook/PreToolUse:check-frost.sh \
  --required-program seeds@garden/hook/PreToolUse:check-frost.sh=frost-meter
```

The computer has no program `frost-meter`, so Beech now blocks each shell command in `~/garden`, and says why. The client starts `beech hook`; you do not.

Codex runs a hook only after you trust it under `/hooks`.

OpenCode has plugins in place of hook commands. So `beech connect opencode` writes a small plugin, the bridge, to `bin/opencode` in the home folder of Beech, and prints the entry that loads it. The bridge sends the events to `beech hook opencode`.

## Events

A hook can stop something at `UserPromptSubmit`, `UserPromptExpansion`, `PreToolUse`, `PermissionRequest`, `Stop`, `SubagentStop`, `PreCompact`, `PostToolBatch`, `TaskCreated`, `TaskCompleted`, `ConfigChange`, `PreModelSwitch`, `Elicitation` and `ElicitationResult`. Only these hooks can be required.

A hook only hears of `SessionStart`, `SessionEnd`, `PostToolUse`, `PostToolUseFailure`, `StopFailure`, `SubagentStart`, `PostCompact`, `PostModelSwitch`, `Notification`, `CwdChanged`, `DirectoryAdded`, `Setup`, `InstructionsLoaded`, `PermissionDenied` and `Interrupt`. A block at `TeammateIdle` reaches Claude Code, but nobody saw it work, so such a hook cannot be required.

Beech does not run hooks of `WorktreeCreate`, `WorktreeRemove`, `FileChanged`, `MessageDisplay` and `PreSkillShellCommand`.

If you connected Claude Code before Beech had one of these events, the hook entry of the profile lacks it. `beech show` says so. Run `beech connect claude-code` again and replace the entry. An older Claude Code warns about an event that it does not know, and runs the other hooks.

A client sends only the events that it has. Codex has no `UserPromptExpansion`, `PostToolUseFailure`, `StopFailure`, `PostModelSwitch`, `Notification`, `CwdChanged` or `DirectoryAdded`, and none of the events from `PostToolBatch` to `ElicitationResult` and from `Setup` to `Interrupt`.

The bridge of OpenCode sends `SessionStart`, `SessionEnd`, `UserPromptSubmit`, `PreToolUse`, `PostToolUse`, `PostToolUseFailure`, `Stop`, `SubagentStart` and `SubagentStop`. Hooks get the tool names and inputs of Claude Code, for example `Bash` for `shell` and `mcp__<server>__<tool>` for an MCP tool. The result of a tool has the form of OpenCode, except for a command. [Limits](limits.md#opencode) says what differs.

## When a hook fails

A hook that fails, is missing or is too slow does not stop the call. You get a message. It does stop the call if a rule requires it, if the hook says `"onFailure": "block"`, or if a host asked for that. Exit code 2 of a hook blocks. A hook that is too slow at `PreModelSwitch` blocks too, as in Claude Code.

A hook has 600 seconds, or 30 at `UserPromptSubmit`, `PreModelSwitch`, `PostModelSwitch` and `Interrupt` and 5 at `SessionEnd`, unless it declares another time. The client still ends `beech hook` at the time of the hook entry.

## Hooks that send a request

A hook of the type `http` sends its event to an address, and reads the answer from the response. A status that is not 2xx, a redirect, a text that is no JSON object, and an answer over 1 MB count as failures. `HTTP_PROXY` is not used. Claude Code runs no such hook at `SessionStart` and `Setup`, and neither does Beech.

A header gets only the variables that the hook lists in `allowedEnvVars`, and only values that a rule gives or that you stored with `beech secret set`. **A variable of your own shell does not arrive.** The failure names a listed variable that has no value.

`beech source add` and `beech source update` show each address and its variables. A source that Beech follows waits for your approval when one is new.

In the sandbox, such a hook reaches only the origins of the `--network` grant. Without the sandbox, it can also reach a server on your computer or in your network, as a command could.

## Hooks that call a tool

A hook of the type `mcp_tool` calls a tool of an MCP server. **It must be a server of the same package**, named `plugin:<package>:<server>`. The hook can do what an agent can do there: in a role that may not write, only an approved read-only tool. The tool answers with a text that is one JSON object. Another text has no effect, but counts as a failure if the hook has to block. A tool that asks a question fails.

Other hooks run around that call, but no other hook that calls a tool. So give such a hook a matcher that does not take its own tool.

The MCP server of Beech uses the connection that is open already. `beech hook` and a host start the server for each event and end it after that, which is slow for an event at each tool call. As in Claude Code, such a hook does not run at `Setup` or when a session starts or resumes.

## Hooks of a skill

A skill or command can have hooks in its front matter. They run only after the session loaded that item, or after you started it as a prompt. They end with the session, also at `/clear`. A hook with `once: true` ends after its first run that worked. As in Claude Code, hooks of an agent of a package do not run.

Beech has to know the session. Codex, OpenCode and hosts send it. In Claude Code, `beech hook` tells it to the server, so the profile needs both entries of Beech. `beech load` in a shell knows it only with a session handle. If Beech does not know the session, the text of the skill says that its hooks do not run.

A rule cannot require such a hook, because it runs only sometimes.

## Required hooks

`--required <package>/hook/<Event>:<file>` requires a hook. `--required-program` also needs a program on its `PATH`. `--required-explicit` also needs an answer with a decision. Beech blocks what the hook guards when it is missing, off, without its program, failed or too slow.

**It cannot block if the client does not run `beech hook`.** A client continues when that command is missing, crashes or is too slow, and when its entry is gone. `beech show` says whether the entry of a remembered profile is still right.

The bridge of OpenCode is stricter. If `beech hook` is missing, crashes or is too slow, it blocks each tool call when a rule in `config.json` requires a hook of `PreToolUse`, and each prompt for `UserPromptSubmit`.

## "ask" becomes a deny

Beech cannot ask you in the chat. A hook that answers `ask` blocks the call, and a yes in the chat does not unblock it. Two exceptions: `beech connect claude-code --ask` lets Claude Code ask you, and a host can say that a person answers.

One hook can change the input of a tool. If two change it, the call is blocked.

## Async hooks

An async hook runs after the answer. It cannot stop or change anything.

## The privacy rule

A session can hold text that only you asked for. So a hook gets an event only if the event has the ID of a session. For a package with commands for a person only, you must also be able to start them in that session: in Claude Code with the MCP and hook entries, or in a host with commands. A hook that a rule names, and a hook that can stop a tool call, always run. So in Codex, some hooks of such a package do not run.

## Project hooks

The `.claude/settings.json` and `.claude/settings.local.json` of a project can declare hooks. Claude Code runs them itself. In other clients they are off until you say so:

```
beech project set ~/garden --hooks pinned --sandbox
beech project approve ~/garden
beech project list
beech project remove ~/garden
```

The directory is the top of a repository, or has a folder `.claude`. With `on`, a new or changed hook runs at once, also one from a branch that you checked out, and one that only a newer Beech supports. With `pinned`, only what you approved runs, while the files that it names do not change. If you run `project set` again on a `pinned` project, a yes also approves what changed since, and Beech shows that first. Project hooks get no values of rules and no stored values.

**Claude Code runs project hooks outside the sandbox of Beech, and an `ask` there asks you.** `--sandbox` confines them only in other clients.

## The shell wrapper

`beech connect claude-code` also prints an `env` entry `CLAUDE_CODE_SHELL_PREFIX`. With it, the hooks of a project with an entry in `beech project` also see the packages of Beech as plugins of Claude Code. It confines nothing. It does not reach hooks with an `args` list or PowerShell hooks: `beech show` lists those.

**Remove that entry before you remove Beech or its folder.** Otherwise Claude Code starts no shell command.

## Fixed paths and mirrored homes

Some hooks name a folder of the plugin cache of Claude Code, such as `~/.claude/plugins/cache/<market>/<package>/<version>/`. Beech points such a path to the enabled package. `beech show` lists the paths that it changes.

For a program that looks below `HOME`, `--mirror-home <package>` of a rule, or `--mirror-home` of `beech project set`, gives it a home of links to yours. Its `.claude` is the one that Beech makes. **It confines nothing**: the program can change your files through the links. A sandbox has its own home instead.
