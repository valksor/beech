# The page of Beech

Beech can show a page in your browser. There you can read what a change does, and approve it.

## Open the page

- Run `beech ui` in a terminal. It prints only "Beech opened in your browser."
- A host, such as an editor, can ask for the page with `open`. See [hosts.md](hosts.md).

The browser gets a link that works once, for one minute. Beech listens only on `127.0.0.1`, on a port that changes.

## What you can change

The server behind the page can do these changes:

- sources: add, update, follow, roll back and remove
- rules, roles, projects and grants
- options and declared programs
- your own MCP servers, and the approval of read-only marks
- secrets: set, test and remove
- logins: start and end

The page itself is still plain. It shows your setup as text, and has one button, "Close Beech". The forms for the changes come later. Until then, use the commands.

Before each change the page gets the same text that the command shows. If something changed since then, Beech refuses the change.

## Who can approve

Only a person can approve. No MCP tool and no method of `beech host` approves anything. `beech ui` needs a terminal.

## How long it runs

The page ends after 30 minutes without a request, or when you close it there. `beech ui` also ends with Ctrl+C or with its terminal. A page that a host opened also ends with `beech host`.

## One risk

The browser gets the link from a small file in the folder of Beech. Only your user can read it, and Beech removes it after use. But another program that runs as you can read it before your browser does. That program can then use the page as you, and approve changes. The link works only once, so your browser then shows a refusal. If that occurs, close `beech ui` and check your setup with `beech show`.
