package server

import "github.com/valksor/beech/internal/catalog"

// unlisted stands for the tools of a server whose list is not saved, so that a matcher of the whole server still fits.
const unlisted = "tool"

// ClaudeNames are the names that hooks of Claude Code give the tools of the offered servers. A tool of Beech has
// another name in Claude Code, so its own hooks do not see them under these.
func ClaudeNames(view catalog.View) []string {
	var result []string
	for _, server := range offered(view) {
		// reason: a list that cannot be read is a problem of the catalog, which reports it
		tools, _, saved, _ := savedTools(view, server)
		if !saved {
			result = append(result, server.ClaudePrefix()+unlisted)
		}
		for _, tool := range tools {
			result = append(result, server.ClaudePrefix()+catalog.ClaudeWord(tool.Name))
		}
	}
	return result
}
