# Limits

What Beech does not do, or does not protect against.

## Agents and roles

- Rules and roles limit what Beech gives. An agent with a shell runs as you: it can run `beech`, and read and change the files of Beech.
- Such an agent can also make its own session or a false terminal, and then run a command that is for a person only.
- With `follow`, a new commit that loses a person-only mark waits for your approval. One case passes without it: one commit removes the item, Beech applies that commit, and a later commit adds the item again without the mark.
- The settings of a project can change `BEECH_ROLE` and `BEECH_SESSION` for a session. A role written in the entry of the client prevents a larger role. Hooks that the client starts then lose the strict options of a host and its list of items that are off. If the sandbox must always hold, set it in the rule, or let the host send the events itself.

## Programs and the sandbox

- Without a sandbox, the programs of a package run with all your permissions.
- With it, some packages need [grants](sandbox.md#grants), for example one whose hook runs Git.
- On macOS, `sandbox-exec` works, but Apple marks it as deprecated.
- On macOS, a confined program can read the environment of your other programs. [The sandbox](sandbox.md#limits-on-macos) has the details.
- Some programs read your home folder from the account database, not from `HOME`. A changed or mirrored home does not keep them away from it. Only a sandbox does.
- A script that searches from `CLAUDE_PLUGIN_ROOT` or in `plugins/marketplaces/` can find packages of the same source that no rule turns on. It does not find a version that you did not approve.

## Hooks

- If the client ignores a missing or stopped hook command, a required hook cannot stop the action.
- Some hooks of packages allow the action when they fail, by their own design. Beech cannot see that.
- If a host renames the tools of Beech, `beech hook` does not know them, and a hook without a matcher can run twice for one call.
- `PermissionRequest` and `PermissionDenied` hooks do not run around the tools of Beech. For a question of a server behind Beech, `Elicitation` hooks see the server `beech`. `PreToolUse`, `PostToolUse` and `PostToolUseFailure` hooks do.
- A `Bash` hook can deny the `Monitor` tool of Claude Code, but not allow or change it.
- Codex gives all `SessionEnd` hooks 3 seconds together.
- A hook in the Agent Plugins format sees the profiles `shell`, `web.search` and `web.fetch` only before the tool.

## OpenCode

- OpenCode goes on without the bridge when its file is gone or broken, or when a setting turns the plugin `beech` off. Then no hook runs there, including required hooks. `beech show <directory>` checks the remembered profile and the project configuration files. It cannot confirm what a running service loaded or what managed settings or environment overrides apply.
- A person sees only an error, and not the reason, when a hook refuses a prompt.
- A message of a hook for the person is not shown. An `ask` is a deny.
- A `Stop` hook can make the agent go on at most 8 times in a row. `opencode run` ends before such a hook has answered, unless it uses a running server.
- `SessionEnd` comes when you delete the session, and not when OpenCode ends.
- A subagent has its own session ID, and its prompt starts no `UserPromptSubmit`.
- With the background service of OpenCode, `BEECH_ROLE` and `BEECH_SESSION` come from the environment of that service.

## Claude Code and project hooks

- Claude Code decides what happens with the answer of a project hook. The sandbox of Beech and its deny for `ask` do not apply to it there.
- Project hooks that Claude Code runs keep the session ID of Claude Code.
- The shell wrapper covers hooks written as a shell command. Claude Code does not pass hooks with an `args` list, or PowerShell hooks, to it.
- A project hook that starts `claude`, or reads other files of your profile through `CLAUDE_CONFIG_DIR`, does not find them there.
- A program and a hook can get different copies of the folder in `CLAUDE_CONFIG_DIR`. A change to its `settings.json` in one is not seen in the other.

## Servers

- A server or program of a package does not get the session ID of the client. Only a session of a host gives one.
- Each session of a client starts its own servers.
- Beech reads the resources and prompts of a server when it is loaded, and not when they change. It has no subscriptions, and it counts the first 1000 of each kind.
- A client lists the resources and prompts of a server itself, but not its resource templates.

## Files

- If `config.json` is removed or broken, the last valid copy of it applies. To turn a package off, change the rules.

## Not there

Windows, sources from PyPI, and hook entries for clients other than Claude Code, Codex and OpenCode. Status badges, side panels and other parts of the screen of one client do not move to another.
