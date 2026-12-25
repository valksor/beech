package projecthooks

// Wrapped reports whether the shell wrapper of Claude Code gets the hook: Claude Code gives its shell prefix a command
// of a shell, but not a hook with "args" or one of PowerShell.
func Wrapped(h Hook) bool {
	return h.Type == "command" && h.Args == nil && h.Command != "" && h.Shell != "powershell"
}
