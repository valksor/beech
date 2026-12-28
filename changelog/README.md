# Entries of the changelog

Each change adds one file here, also a repair or a change of the tools. The release workflow makes the notes and [CHANGELOG.md](../CHANGELOG.md) from the files that a release adds.

## Write an entry

The name is `YYYY-MM-DD-<words>.md`, with the date of today and a few words in lower case, for example `2026-12-28-sandbox.md`:

```markdown
---
type: fix
---

A program that ends early no longer stops the other programs of its package.
```

| Type | For |
|---|---|
| `security` | A repair of a security problem, or of what a program or agent is allowed to do |
| `feature` | Something new that a person can do |
| `improvement` | Something that works better or faster |
| `fix` | A repair |
| `chore` | Tools, workflows, dependencies and changes of the code that nobody sees |

Write one to three sentences for the person who uses Beech: what changed, not how. The release publishes the text as it is. So it has no mention of an account, number of an issue, link, HTML, hidden character, secret or path of a home folder.

An entry of the type `security` says what is repaired. It does not say how to attack an older version.

Do not rename an entry after its release, or the next release lists it again.

## The check

`go run ./internal/tools/changelog check` finds wrong names and texts, and commits without an entry. It looks at the commits that `origin/master` does not have, and at those since the last release. The release workflow runs it before each release, for the commits of the push.

These commits need no entry:

- updates by Dependabot;
- changes in this folder only.

The check cannot see if each change has its own entry, or if the text is right. Read it again before you push.
