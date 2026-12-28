# The page of Beech

Beech can show a page in your browser. There you can read what a change does, and approve it.

## Open the page

- Run `beech ui` in a terminal. It prints only "Beech opened in your browser."
- A host, such as an editor, can ask for the page with `open`. See [hosts.md](hosts.md).

The browser gets a link that works once, for one minute. Beech listens only on `127.0.0.1`, on a port that changes.

## What you see

The page has four views: Sources, Packages, Rules and projects, and Roles. What waits for your answer is at the top of each one.

In each view you can give a directory and a role. The page then shows what an agent gets there, why it does not get the rest, which hooks run, and what a client profile does not enforce.

## What you can change

- sources: add, update, follow, roll back and remove
- rules, roles, projects and grants
- options and declared programs
- your own MCP servers, and the approval of read-only marks
- secrets: set, test and remove
- logins: start and end

Each change first shows what it does. Then one button with the name of the change approves it. For a marketplace, the page shows what the change newly lets run or reach, and the full difference of the files. If something changed since you looked, Beech refuses the change.

The page does not choose packages of a source that you added already. Use `beech source choose` for that.

If an update or a rollback gives packages other names, the page names the command that changes your rules: `beech source rename`.

A change of a rule, a role, a project or a grant keeps its name. For an entry with a value that the page cannot keep, such as a value with a line break, the page has no change form and says what to use.

## Who can approve

Only a person can approve. No MCP tool and no method of `beech host` approves anything. `beech ui` needs a terminal.

## How long it runs

The page ends after 30 minutes without a request, or when you close it there. `beech ui` also ends with Ctrl+C or with its terminal. A page that a host opened also ends with `beech host`.

## One risk

The browser gets the link from a small file in the folder of Beech. Only your user can read it, and Beech removes it after use. But another program that runs as you can read it before your browser does. That program can then use the page as you, and approve changes. The link works only once, so your browser then shows a refusal. If that occurs, close `beech ui` and check your setup with `beech show`.
