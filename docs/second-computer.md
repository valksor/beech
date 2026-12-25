# A second computer

`beech export` writes your choices into one file. `beech import` makes the same choices on another computer, after you approve them there.

## Example

On the first computer:

```
beech export garden.json
```

Move `garden.json` to the second computer. There:

```
beech import garden.json
```

The import asks for each folder that is not at the same place: project folders, and folders of local sources. If the garden project was in `~/garden/beds` and is now in `~/work/beds`, type `~/work/beds`. An empty answer leaves out what needs that folder.

The import does not ask about paths in the command of your own servers and declared programs. The preview shows them. If one is wrong here, add that server or program again with the right path.

Then it shows everything in the file that runs code, gives access or turns a control off. Nothing changes until you type `yes`. After that, everything applies or nothing does. If Beech is killed while it applies, run the same import again: it finishes the work.

An approval of a project hook counts only when the project on the second computer has that hook. The import leaves out the others and says how many. To approve what the project has there, use `beech project approve`.

Where a name is here already with other content, you choose: `file`, `here`, or stop.

## What is in the file

- Each source with its address, its ref, its exact commits, its chosen packages, `follow` and the digest of its content.
- Rules, roles, project hooks, grants, your own servers, declared programs, plain options and read-only marks.
- The mirrored home of a rule, and the mirrored home, the sandbox and the grant of a project.
- Each runtime with its name and minimum version.

A path below your home folder is written with `~/`.

## What is not in the file

Secrets, logins, sensitive options, profiles, sessions, the kind of secret store, the paths of runtimes, and the values of `env` in rules. At the end, the import lists what is missing, with the command for each. It cannot know which values a package keeps for its scripts (`beech secret set --scripts`).

**Read your own servers before you give the file to another person.** Each value of `env` and `headers` is replaced by a name. In arguments and addresses, Beech replaces only what it recognizes as a secret, so it can miss one.

## When the import stops

A source is fetched at the commits of the file. If a commit is gone, or the content does not have the digest of the file, the import stops and names the source. A local source must be a Git repository that exists on the second computer.
