# Sources and servers

`beech source validate <address>` stages a Git source, parses its packages, and
runs the bundled scanner. It removes its temporary files and leaves installed
sources unchanged. Use `--ref` to choose a revision and `--json` for structured
output. Diagnostics show a code and a relative location. A location of `.`
means the source as a whole. Warnings can accompany a successful validation.

A source is a Git repository with packages. You approve its content before anything of it runs.

## Example

```
beech source add ~/garden-packages
beech source list
beech source show garden
beech source update garden
beech source rollback garden
```

`add` and `update` show what changes and ask. `add` turns nothing on: a [rule](rules-and-roles.md) does that.

## What can be a source

An `https://` or `ssh://` address, `user@host:path`, or the absolute path of a Git repository on this computer. An address has no password in it. `--ref` takes a branch, a tag or a commit.

| Files in the repository | Format |
|---|---|
| `.claude-plugin/marketplace.json` or `plugin.json` | Claude Code |
| `.agents/plugins/marketplace.json`, `.codex-plugin/plugin.json` | Codex |
| `plugin.json` | Agent Plugins 1.0 and 1.1 |
| `SKILL.md` folders and no manifest | skills, as one package; `--name` names it |

If a repository has both marketplace files, the one for Claude Code counts.

A marketplace can list packages of other repositories. `--package` chooses them. Without it, Beech reads all of them only if they are in at most 10 repositories. `beech source choose garden --add <name> --remove <name>` changes the choice. It is an update, so it also brings new commits.

A marketplace can also name a package of npm (`npm`) or a ZIP archive (`archive`). Both count by their SHA-256: other content needs a new approval, also with `follow`, unless the entry pins it with `sha256`. Beech asks the registry itself, over HTTPS and without the settings and logins of npm. It runs no script of the package and installs no dependencies, so it refuses a package that needs some. An export of such a source can be imported only while the registry gives the same content.

## What an approval shows

The commit and the ID of the snapshot, each package with its version, license and dependencies, everything that can run, the runtimes that it needs, and the rules that already name a package.

Beech scans staged sources with the bundled Ripwire before approval. A critical finding or a failed scan stops the change. The review shows warnings and reports parts of the snapshot that Ripwire skipped. Ripwire checks for known patterns such as prompt injection and exfiltration instructions.

Beech uses skills, commands, agents, MCP servers, hooks of the types `command`, `http` and `mcp_tool`, programs in `bin/`, [language servers](language-servers.md) and `userConfig` options. It does not run other kinds of hooks, PowerShell hooks, monitors, workflows, themes, output styles, channels, apps or submodules. `beech source show` lists what is there and not supported.

Beech opens the MCP bundles (`.mcpb` and `.dxt`) that a package names, before you approve, so the approval covers their files. A bundle gives one MCP server. Its settings are options of the package, named `<server>__<setting>`. A bundle from an `https://` address counts by its SHA-256: other content at the same address needs a new approval, also with `follow`. If Beech cannot open a bundle, the rest of the package works, and `beech source show` gives the reason.

With `"strict": false`, the marketplace entry describes the package. If the package has its own `plugin.json` and the entry also names commands, agents, skills, hooks, output styles or themes, Beech refuses the package, as Claude Code does. Hooks written into the entry replace those of the package for the same event.

Beech cannot apply some settings of a skill, command or agent, for example `effort` or `maxTurns`. It gives them to the agent with the text. It fills `${CLAUDE_SESSION_ID}` only if the client sends its session ID. It does not know `${CLAUDE_EFFORT}`.

A newer Beech can support more than the one with which you approved a source. What it can run for the first time stays off until you approve the source again with `beech source update <name>`, also without a new commit. `beech show`, `source list` and `source show` name what waits. `follow` never gives this approval.

**The approval covers the files of the source. It does not cover what a program downloads when it runs.**

## New commits without approval

```
beech source follow garden
beech source unfollow garden
```

With `follow`, Beech applies new commits while `beech mcp` runs, at most once an hour. **Anyone who can push to the source can then change code that runs on your computer.** Some changes still wait for `beech source update`, for example a new server address or a removed person-only mark.

Follow scans new snapshots too. A scan refusal keeps the previous snapshot active. `beech source show <name>` shows the scan warnings for the active snapshot.

## Going back and removing

`rollback` goes back to the one snapshot before, and stops `follow`. It shows the difference of the files, as `update` does.

```
beech package remove tools@garden
beech source remove garden
```

`package remove` takes a package out of the rules and roles, and removes its data and values. Beech refuses it while another package needs that one. `source remove` removes the snapshots, the data and the stored values. The rules and roles stay, and apply again if you add the source again.

## Packages with a new name

A marketplace can give a package a new name, in the `renames` of its `marketplace.json`. After `update`, `choose` or `rollback`, Beech shows the old and the new name, and asks if the new one gets what you set for the old one: rules, roles, grants, options, declared programs, read-only marks and data. The tools of its servers keep their names.

Stored values and logins have a second question. A value never goes to a package of another repository, or to a server with another address. Store it again for the new name.

```
beech source rename garden
```

This command asks again later. Do it before the next `update`: after that, Beech does not know the old package any more, and you store its values again. The command also finishes a change that was stopped. If both names already have data, or two old names have the same new name, Beech changes nothing and says what to do. `follow` never changes a name.

## Servers that you add

An MCP server does not need a package.

```
beech server add weather --url https://weather.example.com/mcp
beech rule set weather --dir ~/garden --item server/weather
beech server check weather
beech server approve weather
beech server list
beech server remove weather
```

A server that Beech starts is `beech server add notes -- /usr/local/bin/garden-notes`. Beech does not look for a program in the project or in a temporary folder. `--env`, `--header` and `--json` add to the declaration, which is plain text: write `${NAME}` for a secret and [store it](credentials.md).

No agent gets a server before a rule names it. `list` contacts nothing. `check` connects and shows the tools. A tool that marks itself as read-only counts as read-only only after `approve`.

## Resources and prompts of a server

Some servers also have resources, which are texts and files, and prompts. `search` finds them with the kinds `resource` and `prompt` after the server was loaded once. `load` reads one: a resource by `<server>__<address>`, and a prompt by `<server>__<name>` with its arguments as a JSON object. A client that shows resources and prompts itself also lists them, under the name of the server.

Beech reads only an address that the server listed, or that fits one of its templates. The answer says that the text is data of that server, and no instruction of a package that you approved. Hooks see a read as the tool `read_resource` or `get_prompt` of the server.

A role that may not write gets them only after `beech server approve <server>`. That approves the resources and prompts together with the read-only tools. `check` shows if a server has some.

## Runtimes

If a package needs a runtime that Beech does not find, name it:

```
beech runtime set node /usr/local/bin/node --minimum 22
beech runtime list
beech runtime remove node
```
