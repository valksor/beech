# Beech

Beech keeps the skills, commands, agents, MCP servers, hooks and credentials of your coding agents in one place. Claude Code, Codex, OpenCode and programs that host agents get them from Beech. Your rules and roles decide what an agent gets in each directory.

It is for a person who uses more than one agent client, or who works in projects that must not share tools and keys. It runs on macOS and Linux.

A rule and a role limit what Beech gives. They do not confine an agent that has a shell: read [the limits](docs/limits.md).

## First setup

This example installs the packages of [`testdata/example`](testdata/example), about a garden. It needs Git and Python 3.9 or newer. [Build](#build) Beech first and put `beech` on your `PATH`. Then run this in the folder of this repository:

```
cp -R testdata/example ~/garden-packages
git -C ~/garden-packages init -b main
git -C ~/garden-packages add -A
git -C ~/garden-packages -c user.name='Garden example' -c user.email=garden@example.invalid commit -m garden
mkdir -p ~/garden

beech source add ~/garden-packages
beech rule set garden --dir ~/garden --package tools@garden --package seeds@garden
mkdir -p ~/.claude
beech connect claude-code --tools direct
beech show ~/garden
```

1. `source add` shows everything that can run, and asks. A source is a Git repository.
2. `rule set` turns the two packages on in `~/garden` and in the folders below it.
3. `connect` needs the client profile directory to exist. It prints the entries and the file or command for adding them; follow those instructions. Beech does not edit the client configuration. For Codex or OpenCode, create its profile directory first and use `beech connect codex` or `beech connect opencode`. Use `--profile <directory>` for a different profile.
4. `show` says what an agent gets in that folder, and why it does not get the rest.

The local almanac server uses Python and returns fixed data. Start the client in `~/garden` and ask it to load `tools:pruning`. Ask it to load the `almanac` server to discover its tools, then call `almanac__list_beds`. The skill and server require the garden rule.

The client starts `beech mcp` itself. `beech disconnect claude-code` forgets the profile and says which entry to remove.

For another MCP client, `beech connect other` prints an MCP entry. That connection has no client hook bridge.

## Install

On Apple Silicon with macOS 14 or later, install Beech from the Valksor Homebrew tap:

```sh
brew install --cask valksor/tap/beech
```

The tap follows stable notarized releases. Update the cask with `brew upgrade --cask valksor/tap/beech`.

For an archive install, unpack the archive for your system from [GitHub Releases](https://github.com/valksor/beech/releases) into a dedicated directory such as `~/.local/share/beech`. Keep the whole bundle together. Add a symbolic link to `beech` in a directory on your `PATH`. Client entries use the path to Beech, so keep that link in one place.

On macOS, the release becomes stable after Apple notarizes Beech and Ripwire. Gatekeeper can need an internet connection the first time each program runs.

Stop Beech clients and run the update from outside the bundle directory. You must own the bundle and its parent directory. Only the owner can have write access to the parent.

```sh
beech update
beech update --prerelease
```

The second command also considers prereleases, which may lack Apple notarization. Both commands keep a newer installed version. If your archive predates the update command, stop Beech clients and unpack a current archive. Keep the link at the same path when you point it to the new bundle.

## Build

```
go build -o beech ./cmd/beech
scripts/stage-ripwire.sh "$(go env GOOS)/$(go env GOARCH)" .
./beech version
```

The build needs the Go version of [`go.mod`](go.mod) or a newer one. The staging script downloads the pinned scanner and places it beside the executable. Keep the executable and `libexec/ripwire/` together when installing a source build.

`scripts/build.sh 1.0.0` builds version 1.0.0 for macOS arm64, Linux arm64, and Linux amd64. It writes the archives and checksums to `dist/`. Each archive includes [the license](LICENSE) and [the notices](THIRD_PARTY_NOTICES.md). On Linux, the sandbox needs `bwrap`. The bundled scanner needs glibc 2.28 or newer; on Linux amd64 it also needs an x86-64-v3 CPU.

Each push to `master` becomes a release. [CONTRIBUTING.md](CONTRIBUTING.md) has the rules, and [CHANGELOG.md](CHANGELOG.md) lists the releases.

## Documents

- [Rules and roles](docs/rules-and-roles.md)
- [Credentials](docs/credentials.md)
- [Sources and servers](docs/sources.md)
- [Hooks](docs/hooks.md)
- [Language servers](docs/language-servers.md)
- [The sandbox](docs/sandbox.md)
- [Clients](docs/clients.md)
- [Diagnostics](docs/doctor.md)
- [Connect a host](docs/hosts.md)
- [A second computer](docs/second-computer.md)
- [Project locks](docs/project-locks.md)
- [Code mode](docs/code-mode.md)
- [The tools from a shell](docs/shell.md)
- [Dashboard](docs/dashboard.md)
- [Limits](docs/limits.md)

## Support and contributions

- [Get help](.github/SUPPORT.md)
- [Report an accessibility barrier](.github/ACCESSIBILITY.md)
- [Report a vulnerability privately](.github/SECURITY.md)
- [Contribute to Beech](CONTRIBUTING.md)
- [Code of conduct](.github/CODE_OF_CONDUCT.md)

## License

Beech has the [BSD 3-Clause License](LICENSE). The licenses of the code that it contains are in [the notices](THIRD_PARTY_NOTICES.md).
