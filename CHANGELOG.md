# Changelog

All releases of Beech, the newest first. The release workflow writes this file from the entries in the folder `changelog`. Do not change it by hand.

## 0.2.0 - 2026-12-30

### Security

- [`4bdb944`](https://github.com/valksor/beech/commit/4bdb944209329b59cb53c669906c9fc93853ae50) - Project restore reviews confinement changes, protects linked worktrees, and publishes rules and source revisions together. Source follow and rollback verify prior approvals and installed files. Native MCP responses preserve supported replacement content and withhold credential bytes.

### Features

- [`f27fca6`](https://github.com/valksor/beech/commit/f27fca621ec67fbdd1da6c46103483f6ce92bfb4) - Beech and its bundled scanner are signed and notarized for macOS. Install stable releases on Apple Silicon with Homebrew.
- [`85362e5`](https://github.com/valksor/beech/commit/85362e5413d506334a0f16b3af893da16e13d5d6) - Use `beech update` to install the latest stable Beech release from GitHub with its bundled scanner. Use `beech update --prerelease` to include prereleases.
- [`a311de8`](https://github.com/valksor/beech/commit/a311de81afee210ece8c01be05d2c15140b457c4) - `beech doctor` reports client configuration, hook coverage, sandbox and scanner files, and saved server status. It reads local evidence by default and probes services only with `--probe`.
- [`9a6d730`](https://github.com/valksor/beech/commit/9a6d730c7e8c54123d82496ea0033173caf57b77) - `beech history` can retain a private record of source reviews, hook outcomes, and upstream activity, with durations and without request or response values.
- [`1992942`](https://github.com/valksor/beech/commit/1992942e5fa0a2f7240cb40f3c355ba0133a2389) - `beech migrate preview` inventories skills and MCP declarations for Claude Code, Codex, and OpenCode without changing either configuration or printing declaration values.
- [`d4dda9e`](https://github.com/valksor/beech/commit/d4dda9e037e763b1fb0c81eb63579af3c03b6ac6) - `beech project lock` captures a portable setup. The frozen check verifies installed content offline, and restore reviews exact sources and project permissions before applying them.
- [`4f1a72c`](https://github.com/valksor/beech/commit/4f1a72c5f8cd8af13ecfc347c4f659ffe41c75bd) - Prepared hosted pull request checks for the Linux sandbox, recorded client fixtures, generated notices, and the staged and packaged garden walkthrough.
- [`61cd451`](https://github.com/valksor/beech/commit/61cd451ed8c85ec085261c8b9ae5c9c1e01de47a) - `beech source validate` stages and scans a source without activating it. The text and JSON reports use safe diagnostic codes and relative locations.

### Fixes

- [`4bdb944`](https://github.com/valksor/beech/commit/4bdb944209329b59cb53c669906c9fc93853ae50) - Doctor reports saved host sessions and unreadable OpenCode plugin settings. Migration preview shows both declarations when Claude Code reuses a server name, and source validation flags malformed component files. Local history records source import decisions and MCP content requests without delaying completed tool results.
- [`7c21655`](https://github.com/valksor/beech/commit/7c21655582203b98520c98406361aa644457b24f) - The garden example includes a local almanac server, and the first setup explains how to prepare the scanner and client profile.
- [`b567ec9`](https://github.com/valksor/beech/commit/b567ec9f26a41d64a0ced835ad25adb01f8fabea) - Native MCP prompts preserve message roles and descriptions. Native resources preserve binary content and its media type.
- [`ad1bf71`](https://github.com/valksor/beech/commit/ad1bf71bff00de3fb757a1f1dbb401e987fb0e00) - Fixed Linux `beech run` so its caller can distinguish termination by a signal from a normal exit with the same shell status.
- [`f46a4ca`](https://github.com/valksor/beech/commit/f46a4caf4ae1f19607274d4e9ebadebc08161f2f) - A hook that a rule turns off no longer turns on its package's dependencies through another name for the same hook. Required hooks still take precedence.
- [`788fb24`](https://github.com/valksor/beech/commit/788fb2476b7892ff1eb90d3562e6db9eead7e367) - Beech shows when a project turns off the OpenCode hook bridge. A profile that uses only opencode.json also reports its MCP connection correctly.
- [`7356777`](https://github.com/valksor/beech/commit/7356777ef05393d3b8a09fcd0dfe3f792bedddc1) - The third-party notices name the version of pprof that Beech uses.
- [`effbe69`](https://github.com/valksor/beech/commit/effbe6974612ef6e4b0255ea37857c5548ffffba) - An update can repair a source whose installed files are missing or damaged. Beech shows a fresh review when it cannot verify what you approved, then makes the complete replacement active in one step.

### Chores

- [`06025d5`](https://github.com/valksor/beech/commit/06025d5e6071273c4f7ae22d73cb713c1c5db632) - Linux CI starts its longest test packages together. Each release run builds its archives once.
- [`db18def`](https://github.com/valksor/beech/commit/db18def8cad1c5bc0bd675f4c6e2b6509dbce8ed) - Beech now tests macOS release archives and waits for Apple's notarization on its own Apple Silicon runner to avoid GitHub-hosted runner queues.

## 0.1.3 - 2026-12-29

### Improvements

- [`ae2b05b`](https://github.com/valksor/beech/commit/ae2b05b81bd2880e9b827ce61056249f5fdc1423) - Beech has GitHub forms for bug reports, feature requests, and accessibility barriers, plus instructions for reporting vulnerabilities privately.

### Fixes

- [`9325105`](https://github.com/valksor/beech/commit/9325105a9a69ccf43c99224dab82132107f4b3c0) - Beech can scan package sources on macOS arm64 after an app re-signs the bundled Ripwire executable. Beech checks both the scanner contents and the replacement signature.

## 0.1.2 - 2026-12-29

### Features

- [`717b349`](https://github.com/valksor/beech/commit/717b3495e2f652f26fa85d45d0007f2a95c160df) - A marketplace can name packages of npm and ZIP archives now. Beech downloads them over HTTPS, checks their SHA-512 or SHA-256, and runs no script of them. The approval covers their files. A package that needs other npm packages installed is refused.
- [`13723bc`](https://github.com/valksor/beech/commit/13723bc5f7dcc730e5f41966106d2e05e28d43d2) - Hooks of packages now run at twelve more events of Claude Code: `Setup`, `InstructionsLoaded`, `PermissionDenied`, `Interrupt`, `PostToolBatch`, `TaskCreated`, `TaskCompleted`, `TeammateIdle`, `ConfigChange`, `PreModelSwitch`, `Elicitation` and `ElicitationResult`. Run `beech connect claude-code` again to add them to your profile. Hooks that you approved earlier wait until you run `beech source update`.
- [`0ae285f`](https://github.com/valksor/beech/commit/0ae285f493ac0d3c10911cc48cf819fe60e4361b) - Hooks of the type `http` run now. They send the event to the address that you approved, and can deny, change or add context as a hook with a command. In the sandbox they reach only the hosts of the `--network` grant.
- [`1a0a7ed`](https://github.com/valksor/beech/commit/1a0a7ed13b9bf5d5d2043b94cc5988b4a2cf9fde) - Beech runs the MCP servers of the bundles (`.mcpb`, `.dxt`) that a package names, from the package or from an HTTPS address. The approval covers their files. Run `beech source update` for a source that you added before.
- [`51a3402`](https://github.com/valksor/beech/commit/51a3402463bd0887c05fe42c62cb0744a40ed7b0) - Options of packages can have several values now, and Beech checks the list or the range of values that a package allows. If a source has an option with several values, run `beech source update` to use it.
- [`da9297f`](https://github.com/valksor/beech/commit/da9297fef3c2175b59da15895df53eefd3c72251) - If a marketplace gives a package a new name, `beech source update` now offers to change your rules, roles, options, stored values and data to that name. `beech source rename` asks again later. Values never go to another repository or server address.
- [`bfc8719`](https://github.com/valksor/beech/commit/bfc87193470215fa906a41bbd5cf548fd8c72b8e) - Agents can read the resources and prompts of MCP servers with `search` and `load`, and clients list them. A role that may not write needs a new `beech server approve` for that.
- [`b37adbb`](https://github.com/valksor/beech/commit/b37adbba9b0eb75a5d277df8e28b352c8f56e499) - `beech search`, `beech load`, `beech call` and `beech write` give a script or an agent without MCP the same packages as the MCP tools, with the same rules, roles and hooks. `call` only runs what is read-only, so a client can allow it and still ask before `write`.
- [`1346c4d`](https://github.com/valksor/beech/commit/1346c4d7e4d2112d25757e30c49cecdf0400517c) - Hooks in the front matter of a skill or command run now, after the session loaded it and until the session ends. In Claude Code, hooks after a tool call of Beech now also get the session ID.
- [`70eabe1`](https://github.com/valksor/beech/commit/70eabe11b470d3815acd438147422f3bd142bf59) - Hooks of the type `mcp_tool` run now. They call a tool of an MCP server of the same package, with the rights that an agent has there.
- [`3c09f2f`](https://github.com/valksor/beech/commit/3c09f2fdc0973cfc870de525cdcacb871258c90e) - Beech runs the language servers of packages. The new tool `lsp` gives an agent the problems of a file, definitions, references, hover texts and symbols. You install the program of the server yourself, and the first call starts it. A role that may not write gets it only in the sandbox. Approve a source again with `beech source update` to turn its language servers on.
- [`fb90383`](https://github.com/valksor/beech/commit/fb90383960a9b7e4ac2b1c0c70b149de6a1b73e3) - `beech connect opencode` connects OpenCode with tools, skills and hooks. Beech writes a small bridge into its own folder, and you add the printed entries. If Beech does not answer, the bridge blocks the calls that a required hook guards. `beech connect other` prints the entry for any other client, without hooks. An older Beech refuses a `config.json` that has a profile of OpenCode.

### Improvements

- [`643e2e5`](https://github.com/valksor/beech/commit/643e2e5905c3353073c80d5e0bb3b1c2412fb1af) - More Claude packages work as in Claude Code: Beech now reads packages with `"strict": false`, `when_to_use`, escaped placeholders such as `\$1`, and shows the settings of a skill or agent that only the client can apply. Hooks written into a marketplace entry now replace those of the package for the same event, after you approve the source again.
- [`75cb312`](https://github.com/valksor/beech/commit/75cb312648037b0c847181a9bcea8667007ca505) - When a new version of Beech can run more, hooks that you approved as "not supported" stay off until you approve the source again with `beech source update`, also when it has no new commit. `beech show` and `beech source list` say what waits.
- [`ac7a21e`](https://github.com/valksor/beech/commit/ac7a21e1f0483deeaf8ffa1c73ba6bde6d0b2cf8) - Beech releases include Ripwire for source scans. Keep the unpacked bundle together and link to Beech when you upgrade.

### Chores

- [`726631f`](https://github.com/valksor/beech/commit/726631faee8e1b23aeb01f4c208373e745a584f1) - The test that no process of an MCP server stays behind no longer fails on a busy computer.
- [`c77208b`](https://github.com/valksor/beech/commit/c77208b011d3e2d1a28bdde86607b77c89eb1bf1) - Beech releases no longer include a build for Intel Macs.
- [`9371c3c`](https://github.com/valksor/beech/commit/9371c3cb394c499bb72cb7b82df7340fdb23423e) - The tests of the sandbox also pass on macOS when Go measures the coverage.
- [`4ce1b4d`](https://github.com/valksor/beech/commit/4ce1b4d5ba3aed36ada94086bc32a5c3084f46b5) - Beech uses newer versions of the engine that runs the short programs of agents, and of the modules that it needs.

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
