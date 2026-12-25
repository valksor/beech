# Rules and roles

A rule says which packages are on in a directory. A role says which part of that an agent gets.

## Example

```
beech rule set garden --dir ~/garden --package tools@garden --package seeds@garden
beech rule set beds --dir ~/garden/beds --off tools@garden/command/water
beech show ~/garden/beds
```

In `~/garden/beds`, the agent gets both packages without the command `water`.

## Directories

- A rule has a name, and one directory (`--dir`) or `--global`. It applies there and in each folder below.
- All rules that apply are added up. An `--off` of any of them wins over what another turns on.
- One exception: a [required hook](hooks.md#required-hooks) still runs when another rule turns it off.
- `beech rule set` replaces the whole rule of that name. It shows the old and the new rule, and asks.
- A change or a removal of a rule names what the rules protect less after it: an `--off`, the sandbox and a required hook. A change of a role names what the role gets more.
- `--env NAME=VALUE` gives a value to the programs of the packages. The global rules count first, then a deeper directory wins. It is no place for a secret: use [credentials](credentials.md).
- `beech rule list` shows the rules. `beech rule remove <name>` removes one.

## Worktrees

A linked Git worktree also gets the rules for the same folder in the main checkout. Beech reads the `.git` files of both, which must name each other. It does not run Git for this.

## Items

`--package tools@garden` turns on a whole package. `--item tools@garden/skill/pruning` turns on one item. The kinds are `skill`, `command`, `agent`, `server`, `program` and `hook`. A server that you added is `server/<name>`.

A package turns on the packages that it depends on. If one of them is off, is missing or has a version that does not fit, the package is off. `beech show` says why.

Some commands are for a person only. An agent never gets them. You start one in a terminal:

```
beech command tools:frost
```

## Roles

```
beech role set reader --package tools@garden
beech role set gardener --all --write
beech show ~/garden --role reader
```

A role takes `--all`, or a list with `--package` and `--item`. It only narrows what the rules give. `beech role list` shows the roles, and `beech role remove <name>` removes one.

An agent gets its role from `--role` in the entry of the client, or from `BEECH_ROLE`.

| Case | The agent gets |
|---|---|
| No role given, and no role `default` | all that the rules allow, and may write |
| No role given, and a role `default` | what `default` allows |
| A role that is not defined, or an empty one | nothing |
| `--role` and `BEECH_ROLE` differ | nothing |

When you add your first role with another name, Beech asks to add an empty `default`. Say yes if a caller without a role must get nothing.

Without `--write`, an agent calls only the tools of MCP servers whose read-only mark you approved, and runs only the programs that you declared as read-only.

**A role does not confine an agent that has a shell.** Such an agent can run `beech` with another role, or read the files of Beech. A role given with `--role` in the entry of the client cannot be widened by `BEECH_ROLE`. A role does not filter hooks.

## Programs of a package

```
beech run --role gardener tools -- rows 100
beech program add row-count tools@garden -- rows 100
beech program list
beech program remove row-count
```

`beech run` starts a program of a package with the environment of that package. The role of the caller must be able to write. An agent does the same with the tool `run`, if the entry of the client has `--run-tool` and its role may write.

`beech program add` declares one command as read-only. An agent runs it with the tool `call_read`, without a question, also with a role that may not write. With `--arguments`, the agent can add arguments of its own.

**These programs run outside the sandbox of the client.** To confine them, give the rule `--sandbox`: see [the sandbox](sandbox.md).
