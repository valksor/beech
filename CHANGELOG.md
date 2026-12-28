# Changelog

All releases of Beech, the newest first. The release workflow writes this file from the entries in the folder `changelog`. Do not change it by hand.

## 0.1.1 - 2026-12-28

### Fixes

- [`167eaf2`](https://github.com/valksor/beech/commit/167eaf2db94ba751857ebdd1bc7917bbb4dad158) - An MCP server can ask you a question with a form. If the description of the form referred to itself, your answer ended Beech. Now only that call fails, and the server stays usable.

### Chores

- [`746550c`](https://github.com/valksor/beech/commit/746550c25667e92a80f686f5c1e84b422ad80935) - The guide says for how long the jobs of a stopped release can run again: 3 days, not 7.
- [`167eaf2`](https://github.com/valksor/beech/commit/167eaf2db94ba751857ebdd1bc7917bbb4dad158) - Beech uses newer versions of its Go modules. The engine that runs the short programs of agents has fixes for endless loops and crashes.

## 0.1.0 - 2026-12-28

### Features

- [`dec2a50`](https://github.com/valksor/beech/commit/dec2a50dff33794d4efee78e498a76bc4b255ec6) - Beech installs the skills, commands, agents, MCP servers and hooks of a Git repository once, for all agent clients. It shows everything that can run, and nothing of it runs before you approve it. You can go back to the version before.
- [`dec2a50`](https://github.com/valksor/beech/commit/dec2a50dff33794d4efee78e498a76bc4b255ec6) - Claude Code and Codex get everything through one MCP server and one hook entry. Beech prints the entries, and you add them.
- [`dec2a50`](https://github.com/valksor/beech/commit/dec2a50dff33794d4efee78e498a76bc4b255ec6) - An agent can chain many calls in one short program, and gets only its result. Such a program cannot write.
- [`dec2a50`](https://github.com/valksor/beech/commit/dec2a50dff33794d4efee78e498a76bc4b255ec6) - Beech stores the values that servers and programs need, and gives each one only to what you stored it for. A login to an HTTP server counts for all clients.
- [`dec2a50`](https://github.com/valksor/beech/commit/dec2a50dff33794d4efee78e498a76bc4b255ec6) - The hooks of packages run for each client, with the paths that they expect from Claude Code. A hook that a rule makes required blocks the action when it cannot run.
- [`dec2a50`](https://github.com/valksor/beech/commit/dec2a50dff33794d4efee78e498a76bc4b255ec6) - A program that starts agents can connect to Beech directly. It makes sessions with a role, runs hooks, starts commands and logs in to servers.
- [`dec2a50`](https://github.com/valksor/beech/commit/dec2a50dff33794d4efee78e498a76bc4b255ec6) - A page in the browser shows the sources, packages, rules and roles. There you can see what a change does, and approve it.
- [`dec2a50`](https://github.com/valksor/beech/commit/dec2a50dff33794d4efee78e498a76bc4b255ec6) - Rules say which packages are on in a directory. Roles say which part of them an agent gets, and if it can write. The command `beech show` says what an agent gets in a directory, and why it does not get the rest.
- [`dec2a50`](https://github.com/valksor/beech/commit/dec2a50dff33794d4efee78e498a76bc4b255ec6) - The programs of a package can run in a sandbox on macOS and Linux. A grant gives a package more than that. A program that cannot be confined does not start.
- [`dec2a50`](https://github.com/valksor/beech/commit/dec2a50dff33794d4efee78e498a76bc4b255ec6) - You can write your choices into a file and make the same ones on another computer. The file has no secrets and no logins.

### Chores

- [`dec2a50`](https://github.com/valksor/beech/commit/dec2a50dff33794d4efee78e498a76bc4b255ec6) - Each push to the main branch is tested on macOS and Linux and becomes a release. It has an archive for each system, checksums, and notes from the changelog. The programs are not signed yet.
