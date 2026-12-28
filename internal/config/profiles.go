package config

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/valksor/beech/internal/scope"
)

// The clients that Beech can connect.
const (
	ClientClaude   = "claude-code"
	ClientCodex    = "codex"
	ClientOpenCode = "opencode"
)

// Clients are the names of those that can have a profile.
func Clients() []string { return []string{ClientClaude, ClientCodex, ClientOpenCode} }

// The ways in which a client reaches the tools of MCP servers: through search and a few tools of Beech, which is the
// default, or with each one as a tool of Beech.
const (
	ToolsSearch = "search"
	ToolsDirect = "direct"
)

// ToolsFlag adds "--tools" to the flags. The result is ToolsDirect, or empty for the default.
func ToolsFlag(flags *flag.FlagSet) *string {
	tools := new(string)
	flags.Func("tools", "", func(value string) error {
		switch value {
		case ToolsSearch:
			*tools = ""
		case ToolsDirect:
			*tools = ToolsDirect
		default:
			return fmt.Errorf("use %s or %s", ToolsSearch, ToolsDirect)
		}
		return nil
	})
	return tools
}

// Profile is one configuration folder of a client that was connected.
type Profile struct {
	Client    string `json:"client"`
	Directory string `json:"directory"`
	Role      string `json:"role,omitzero"`
	RunTool   bool   `json:"run_tool,omitzero"`
	// Tools is ToolsDirect, or empty for the default.
	Tools string `json:"tools,omitzero"`
	// Ask passes an "ask" of a hook on to Claude Code, for a terminal where a person is present.
	Ask bool `json:"ask,omitzero"`
	// MCPFromHost means that a host gives the profile its MCP entry.
	MCPFromHost bool `json:"mcp_from_host,omitzero"`
}

// ID names the profile in its entry. It depends only on the client and the path, so the entry never changes.
func (p Profile) ID() string {
	sum := sha256.Sum256([]byte(p.Directory))
	return p.Client + "-" + hex.EncodeToString(sum[:4])
}

// NoAsk says why an "ask" of a hook cannot go to the client, or nothing.
func NoAsk(client string) string {
	switch client {
	case ClientCodex:
		return `Codex continues with the call after an "ask"`
	case ClientOpenCode:
		return "a hook cannot make OpenCode ask"
	}
	return ""
}

func checkProfiles(profiles []Profile) error {
	seen := map[string]bool{}
	for i, profile := range profiles {
		key := fmt.Sprintf("profiles[%d]", i)
		switch {
		case !slices.Contains(Clients(), profile.Client):
			return fmt.Errorf("%q: %q is not one of %s", key+".client", profile.Client, strings.Join(Clients(), ", "))
		case !filepath.IsAbs(profile.Directory):
			return fmt.Errorf("%q: %q is not an absolute path", key+".directory", profile.Directory)
		case seen[profile.ID()]:
			return fmt.Errorf("%q: the profile %q of %s is there twice", key, profile.Directory, profile.Client)
		case profile.Tools != "" && profile.Tools != ToolsDirect:
			return fmt.Errorf("%q: %q is not %s", key+".tools", profile.Tools, ToolsDirect)
		case profile.MCPFromHost && (profile.Role != "" || profile.RunTool || profile.Tools != ""):
			return fmt.Errorf("%q: a profile with \"mcp_from_host\" has no \"role\", \"run_tool\" or \"tools\"", key)
		}
		if reason := NoAsk(profile.Client); profile.Ask && reason != "" {
			return fmt.Errorf("%q: %q cannot have \"ask\": %s", key+".ask", profile.Client, reason)
		}
		if profile.Role != "" {
			if _, err := scope.Role(&profile.Role, nil); err != nil {
				return fmt.Errorf("%q: %w", key+".role", err)
			}
		}
		seen[profile.ID()] = true
	}
	return nil
}
