package config

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"

	"github.com/valksor/beech/internal/scope"
)

// The clients that Beech can connect.
const (
	ClientClaude = "claude-code"
	ClientCodex  = "codex"
)

// Profile is one configuration folder of a client that was connected.
type Profile struct {
	Client    string `json:"client"`
	Directory string `json:"directory"`
	Role      string `json:"role,omitzero"`
	RunTool   bool   `json:"run_tool,omitzero"`
	// MCPFromHost means that a host gives the profile its MCP entry.
	MCPFromHost bool `json:"mcp_from_host,omitzero"`
}

// ID names the profile in its entry. It depends only on the client and the path, so the entry never changes.
func (p Profile) ID() string {
	sum := sha256.Sum256([]byte(p.Directory))
	return p.Client + "-" + hex.EncodeToString(sum[:4])
}

func checkProfiles(profiles []Profile) error {
	seen := map[string]bool{}
	for i, profile := range profiles {
		key := fmt.Sprintf("profiles[%d]", i)
		switch {
		case profile.Client != ClientClaude && profile.Client != ClientCodex:
			return fmt.Errorf("%q: %q is not %s or %s", key+".client", profile.Client, ClientClaude, ClientCodex)
		case !filepath.IsAbs(profile.Directory):
			return fmt.Errorf("%q: %q is not an absolute path", key+".directory", profile.Directory)
		case seen[profile.ID()]:
			return fmt.Errorf("%q: the profile %q of %s is there twice", key, profile.Directory, profile.Client)
		case profile.MCPFromHost && (profile.Role != "" || profile.RunTool):
			return fmt.Errorf("%q: a profile with \"mcp_from_host\" has no \"role\" and no \"run_tool\"", key)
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
