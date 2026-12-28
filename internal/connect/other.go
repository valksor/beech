package connect

import "github.com/valksor/beech/internal/config"

// ClientOther stands for a client that Beech does not know. It has no profile, so Beech cannot say what its files have.
const ClientOther = "other"

// PrepareOther builds the entry for a client that Beech does not know, in the form that most clients read. Such a
// client gets no hooks.
func PrepareOther(role string, runTool bool, tools string) (string, error) {
	next, err := newEntry(config.Profile{Client: ClientOther, Role: role, RunTool: runTool, Tools: tools})
	if err != nil {
		return "", err
	}
	return printed(map[string]any{"mcpServers": map[string]entry{name: next}})
}
