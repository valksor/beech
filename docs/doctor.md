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
