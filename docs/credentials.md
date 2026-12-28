# Credentials

Beech stores the values that servers and programs need, and gives each value only to what you stored it for.

## Example

```
beech secret set seeds:almanac ALMANAC_KEY --expires 2027-06-30
beech secret list
beech secret remove seeds:almanac ALMANAC_KEY
```

`set` needs a terminal and hides what you type. `list` shows the stored and the missing values, never a value itself.

## Who gets a value

| You store it with | Who gets it |
|---|---|
| `secret set <package>:<server> NAME` | that server of the package |
| `secret set <server> NAME` | that server, which you added |
| `secret set <package> --scripts NAME` | the hooks and programs of that package |

A value for scripts goes only to a command that runs a program of the package, or of a package that it needs. This applies to hooks, declared programs, `beech run` and the tool `run`.

A value belongs to the address of the source, the package, the server, the origin of its URL and the name. Another source with the same names gets nothing. A URL that moves to another scheme, host or port gets nothing.

An HTTP server takes only the names that its declaration has. A server that Beech starts gets each name that you store for it. You cannot store `PATH`, `HOME` or a name that starts with `CLAUDE_`, `PLUGIN_`, `BEECH_`, `LD_` or `DYLD_`.

## Options

Some packages ask for values in `userConfig`. The garden example asks for none. If `tools@garden` asked for `zone`:

```
beech option set tools@garden zone
beech option list
beech option remove tools@garden zone
```

Beech refuses a value that is not in the list or the range of the declaration. If an option can have several values, write a comma between them, or a JSON array if a value has a comma. Programs and texts get them with a comma between, as in Claude Code.

A sensitive value is stored like a secret. No text that an agent reads holds it, but the programs of the package get it. A required option without a value turns off what names it.

## Logins

An HTTP server can ask for a login with OAuth. You log in once, for each client of Beech:

```
beech server add weather --url https://weather.example.com/mcp
beech server login weather
beech server logout weather
```

`login` shows the server, the login service and the scopes, asks, and opens your browser. With `--no-browser`, you paste the address. `--client-id`, `--client-secret` and `--scope` are for services that need them. Beech renews a login by itself. When that stops working, it says that a new login is needed. A server that declares an `Authorization` header gets no login.

## Where the values are

- macOS: encrypted in `credentials.json` in the folder of Beech. The key is in your login keychain.
- Linux, or `"secret_store": "file"` in `config.json`: **as plain text** in `credentials.json`.

`beech secret list` says which of the two applies. `beech source remove`, `beech package remove` and `beech server remove` also remove the values.

## Expiry

`--expires` is a reminder. After the date, `beech secret list` says `expired`, and the error of a server that refuses the value names the date. Beech still gives the value.

## What this does not protect

- A program that gets a value can send it to anyone. A [sandbox](sandbox.md) without network keeps it from the network.
- An agent that has a shell of its own runs as you. Treat each stored value as readable by it.
- On macOS, a confined program can read the environment of your other programs: see [the limits of the sandbox](sandbox.md#limits-on-macos).
- `env` of a rule and the declaration of a server are plain text in `config.json`. Put no secret there.
