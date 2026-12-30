# Project locks

`beech project lock <directory>` writes `beech.lock.json` inside the project.
It captures the sources at their reviewed revisions, the directory rules and
role selectors, and portable sandbox grants and read-only approvals.

`beech project check <directory>` checks the frozen setup offline. It verifies
the installed files and their separate approval record before comparing the
rules and capabilities. If a source has no separate approval record, use
`beech source update <source>` to review it again.

`beech project preview <directory>` shows the changes without contacting
sources or granting permissions. Use `--json` for structured output.
`beech project apply <directory>` asks before fetching from the listed
destinations. It shows the resulting source content for a second approval.
Declining either question leaves the active setup unchanged.
Before the final approval, Beech shows each affected role's effective
capabilities and sandbox confinement. The source and permission changes become
visible together.

Use `--file <lock>` to read or write a different lock file. The lock includes
project-relative paths. Project restores accept local Git mappings and pinned
HTTPS destinations. An HTTPS Git server must serve the pinned commit over
smart HTTP in a shallow fetch. Restores refuse network redirects and implicit
SSH fallback.
Resolve preview conflicts before applying. A global or ancestor rule, a
linked worktree that can inherit changes, and bindings shared with another
project can prevent restore. The lock has no fields for credentials, custom
server declarations, environment values, or project hook commands.

## Move the garden to another computer

After completing the garden setup, capture its lock.

```sh
beech project lock ~/garden
```

Move the Git repository with its history and copy the lock file. A local
clone preserves the revision. In the example below, `~/garden-packages` and
`~/garden/beech.lock.json` are the original files available on the destination
machine.

```sh
git clone ~/garden-packages ~/moved-garden-packages
mkdir -p ~/moved-garden
cp ~/garden/beech.lock.json ~/moved-garden/beech.lock.json
beech project preview ~/moved-garden --map garden="$HOME/moved-garden-packages"
beech project apply ~/moved-garden --map garden="$HOME/moved-garden-packages"
beech project check ~/moved-garden
```
