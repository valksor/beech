# Diagnostics

Run `beech doctor` in a project, or give it the directory to check. Use
`--role` to select a role and `--json` for structured output.

The default check reads local files and saved records. It reports client
configuration, last contact, required hooks, and saved server status.
Missing or damaged configuration may leave Beech using its last valid copy.
The report marks checks that need execution as unverified.

`beech doctor --probe` checks configured runtimes, the sandbox, and the bundled
scanner. It also contacts servers offered to the selected directory and role.
A successful server probe refreshes that server's saved tool list.

## Local history

Use `beech history on` to record source reviews, hook outcomes, upstream
activity, and call durations. The private file keeps up to 200 events and
contains no arguments, results, credential values, or raw errors.

`beech history` shows the events. Add `--json` for structured output.
`beech history off` stops recording and keeps the existing events.
`beech history clear` removes the retained events. Events recorded after a
clear can appear in the next list.
