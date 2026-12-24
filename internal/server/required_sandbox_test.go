package server

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/testrepo"
)

// A tool is called through its server, so it needs what the server needs.
func TestToolsOfAServerAboveTheMaximum(t *testing.T) {
	l := oneServer(t)
	l.check("beds")
	l.caller.Session = func() catalog.Session { return catalog.Session{Maximum: &config.Grant{}} }
	file := filepath.Join(l.beech, "config.json")
	without := testrepo.Read(t, file)
	for _, grant := range []config.Grant{{}, {Git: true}} {
		approved := fmt.Sprintf(`{"grants":{"beds@shed":{"source":%q,"git":%t}},`, l.source(), grant.Git)
		testrepo.Write(t, l.beech, map[string]string{"config.json": approved + strings.TrimPrefix(without, "{")})
		entries, problems := Entries(catalog.Resolve(l.caller))
		var kinds []string
		for _, entry := range entries {
			if entry.Kind != kindServer && entry.Kind != kindTool {
				continue
			}
			kinds = append(kinds, entry.Kind)
			got := ""
			if entry.NeedsSandbox != nil {
				got = entry.NeedsSandbox.Flags()
			}
			if got != grant.Flags() {
				t.Errorf("%s needs %q, want %q", entry.Ref, got, grant.Flags())
			}
		}
		if !slices.Contains(kinds, kindServer) || !slices.Contains(kinds, kindTool) {
			t.Fatalf("%v %v", kinds, problems)
		}
	}
}
