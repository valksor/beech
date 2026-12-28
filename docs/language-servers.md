# Language servers

A package can declare language servers in `.lsp.json` or `lspServers`. Beech gives them to each client with one tool, `lsp`. The tool is there only when a rule turns the whole package on and the role gives all of it.

| `action` | Answer | Also needs |
|---|---|---|
| `diagnostics` | the problems of the file | |
| `definition` | where a name is defined | `line`, and `symbol` or `column` |
| `references` | where it is used | `line`, and `symbol` or `column` |
| `hover` | what it is | `line`, and `symbol` or `column` |
| `symbols` | the symbols of the file, or with `query` those of the project with that name | |

`file` is always needed, because its extension chooses the server. If more than one server is for it, each one answers. A file outside of the project is refused, also through a link. Lines and columns count from 1, and a column counts UTF-16 units.

## Programs

**Install the program of the server yourself**, as for Claude Code. Beech finds it on the `PATH`, without the folders that a sandboxed agent can write. The first call starts the server, and it runs until the client ends. After a crash, the next call starts it again.

A server can need a value in `${NAME}`. Give it with `--env` of a rule. Values of `userConfig` options work too.

## Permissions

A language server is a program: it can run the build of the project. So a role that may not write gets it only in [the sandbox](sandbox.md), and without a grant for writing or the network. Clients see `lsp` as read-only only if this holds for each server that it has.

Some servers write a cache into the project, for example `.cache/clangd`. In the sandbox they work without it.

Hooks see the tool `LSP` of Claude Code with its operations. `diagnostics` is an operation that Claude Code does not have.

## Limits

- Diagnostics come only when an agent asks. Beech does not add them after an edit, so `diagnostics`, `restartOnCrash` and `maxRestarts` of a declaration change nothing.
- Beech tells a server which files of the project changed since the last call. In a project with more than 20,000 files, it checks only the files that an agent asked about. Hidden folders and `node_modules` do not count.
- An answer can be incomplete while the server still reads the project. The answer then says so.
- `beech call` and code mode do not have the tool.
