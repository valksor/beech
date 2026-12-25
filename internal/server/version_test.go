package server

import (
	"testing"

	"github.com/valksor/beech/internal/buildinfo"
	"github.com/valksor/beech/internal/catalog"
	"github.com/valksor/beech/internal/testrepo"
)

func TestHandshakeHasTheVersion(t *testing.T) {
	testrepo.Isolate(t)
	old := buildinfo.Version
	t.Cleanup(func() { buildinfo.Version = old })
	for _, version := range []string{"development", "9.8.7"} {
		buildinfo.Version = version
		client := connect(t, catalog.Caller{Dir: testrepo.Dir(t), Role: "default"})
		if got := client.session.InitializeResult().ServerInfo.Version; got != version {
			t.Errorf("the handshake says %q, want %q", got, version)
		}
	}
}
