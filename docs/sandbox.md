# The sandbox

A rule with `--sandbox` runs the programs of a package in a sandbox: `sandbox-exec` on macOS, and an installed `bwrap` on Linux. `beech grant set` gives a package more, and a grant replaces the one before. A program that cannot be confined does not start.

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

## Limits on Linux

- Git data is covered where it is at the start. In a folder that a grant lets a program write, it can make new Git data.
- `--network all` also gives the abstract Unix sockets of the computer.
- The key store of the kernel (`keyctl`) stays open. Do not keep keys there that a confined program must not use.
- A program that a signal ended has the exit code 128 plus the number of the signal.
- A process that a hook leaves behind ends with the hook.
