# The sandbox

A rule with `--sandbox` runs the programs of a package in a sandbox: `sandbox-exec` on macOS, and an installed `bwrap` on Linux. `beech grant set` gives a package more, and a grant replaces the one before. A program that cannot be confined does not start.

```
beech rule set garden --dir ~/garden --package tools@garden --sandbox tools@garden
beech grant set tools@garden --git --write ./reports
beech grant list
beech grant remove tools@garden
```

## What is open

Without a grant, a confined program can read the system folders, its package and those that it depends on, its runtimes and the project. It can write its data folder, a private home and its temporary files. It cannot write the project or read its Git data, and it gets no project that is your home folder or holds the folder of Beech. `HOME`, `TMPDIR` and `CLAUDE_CONFIG_DIR` point to private folders. It does not get `SSH_AUTH_SOCK` or `CLAUDE_ENV_FILE`. It also gets no file or folder that the program which started Beech had open, apart from input, output and errors. It gets no mirrored home: Beech warns you, and an item of your home that you link needs a grant too.

## Grants

`--git` opens the Git data of the project to read. `--read` and `--write` open a path: an absolute one, one below `~/`, or `./` for one in the project. `--program` opens the folder of a program. No grant opens your home folder, a folder above it or the folder of Beech.

A confined hook can deny, ask or add context. It cannot allow a call or change the input or result of a tool, unless the grant has `--decide`.

## What the sandbox does not cover

It confines programs of packages that a rule or a host confines. It does not confine the client, the own shell of an agent, or project hooks that Claude Code runs. What a confined program returns still goes to the agent.

## Hosts

A program that hosts agents can require the sandbox for a session, also without a rule. It says which grants it accepts, and a package with a larger grant does not start. [Connect a host to Beech](hosts.md#a-required-sandbox) has the details.

A server that a person added has no package, so no rule confines it and no grant opens more for it. In such a session it runs in the sandbox with nothing extra.

`beech server check` is for a person. It takes no session, so it confines only what a rule confines.

## Network

A package has no network, also not to this computer. There are two grants.

- `--network all`: each address, and name lookup.
- `--network https://host[:port]` or `http://host[:port]`, once for each server: Beech starts a proxy for the program and opens only that. The program gets the proxy in `HTTP_PROXY`, `HTTPS_PROXY` and `ALL_PROXY`.

With a list of origins:

- **A program that does not use a proxy has no network.**
- A name that resolves to this computer or to a private network is refused. To reach a local server, name its address or `localhost`.
- On macOS, the trust service of the system stays closed. A program that asks it to check a certificate, as programs written in Go do, can fail. It needs `--network all`.
- Beech connects to the server directly, not through a proxy of your own.

A warning names each host that was refused.

## Here-documents on macOS

`sh` and `bash` of macOS write a here-document to a file in `/tmp`, which the sandbox keeps closed. A hook that fails there counts as failed. `--here-documents` opens files of the form `/private/tmp/sh-thd-<number>`. The programs can then read and change the here-documents that other shells keep in `/tmp`. Linux needs no grant: the sandbox has its own `/tmp`.

## Limits on macOS

- **A confined program can read the environment and the command line of the other programs of the same user.** macOS has no sandbox rule that closes this. Only programs of the system and those that are signed as restricted hide their environment. So a password or key in an environment variable is not safe from a package, for example one in your shell, or one that an MCP server gets from Beech. Without a network grant, the program can give what it read only to the agent, or to what a grant lets it write. So give the network only to a package that you trust with these values. Linux does not have this limit.

## Limits on Linux

- Git data is covered where it is at the start. In a folder that a grant lets a program write, it can make new Git data.
- `--network all` also gives the abstract Unix sockets of the computer.
- The key store of the kernel (`keyctl`) stays open. Do not keep keys there that a confined program must not use.
- A program that a signal ended has the exit code 128 plus the number of the signal.
- A process that a hook leaves behind ends with the hook.
