package server

import (
	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/servers"
)

// markAbove gives each server, tool and program what keeps it from a start in this session.
func markAbove(view catalog.View, entries []Entry) {
	if view.Session.Maximum == nil {
		return
	}
	// Only a server with a program is kept: a server that is only an address starts nothing.
	starting := map[string]config.Grant{}
	for _, s := range offered(view) {
		if s.Definition.Transport == servers.Stdio || s.Definition.HeadersHelper != "" {
			starting[s.Ref()] = sandbox.Above(view.ServerPackage(s), view.Directory)
		}
	}
	for i, entry := range entries {
		var above config.Grant
		switch entry.Kind {
		case kindServer:
			above = starting[entry.Ref]
		case kindTool:
			above = starting[entry.Server]
		case kindProgram:
			above = sandbox.Above(view.ProgramPackage(entry.Package), view.Directory)
		}
		if above.Flags() != "" {
			entries[i].NeedsSandbox = &above
		}
	}
}
