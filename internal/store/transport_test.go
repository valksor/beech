package store

import (
	"context"
	"encoding/pem"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

// A marketplace can be fetched over https, over ssh in both forms of an address, and from a folder. The https server
// has a test certificate, and "ssh" is a stand-in that runs the command of Git here.
func TestSourcesOverEachTransport(t *testing.T) {
	testrepo.Isolate(t)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	served := testrepo.Dir(t)
	for _, name := range []string{"sun", "moon", "star", "rain"} {
		repo := filepath.Join(served, name)
		testrepo.Write(t, repo, testrepo.Market(name))
		testrepo.Commit(t, repo)
	}
	server := httptest.NewTLSServer(&cgi.Handler{
		Path: git, Args: []string{"http-backend"}, Env: []string{"GIT_PROJECT_ROOT=" + served, "GIT_HTTP_EXPORT_ALL=1"},
	})
	t.Cleanup(server.Close)

	bin := testrepo.Dir(t)
	calls := filepath.Join(bin, "calls")
	// Git gives its options, the host and then the command.
	testrepo.Write(t, bin, map[string]string{"ssh": "#!/bin/sh\necho \"$@\" >>'" + calls + "'\n" +
		"for last; do :; done\neval \"$last\"\n"})
	if err := os.Chmod(filepath.Join(bin, "ssh"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(filepath.ListSeparator)+os.Getenv("PATH"))
	t.Setenv("NO_PROXY", "127.0.0.1")
	t.Setenv("no_proxy", "127.0.0.1")

	home := open(t)
	https := server.URL + "/sun"
	// Without the certificate, the server is not trusted.
	if _, err := home.Prepare(context.Background(), https, ""); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("an unknown certificate: %v", err)
	}
	certificate := filepath.Join(bin, "server.pem")
	testrepo.Write(t, bin, map[string]string{"server.pem": string(pem.EncodeToMemory(
		&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))})
	testrepo.Write(t, os.Getenv("HOME"), map[string]string{".gitconfig": "[http]\n\tsslCAInfo = " + certificate + "\n"})

	for _, address := range []string{
		https,
		"ssh://gardener@garden.invalid" + filepath.Join(served, "moon"),
		"gardener@garden.invalid:" + filepath.Join(served, "star"),
		filepath.Join(served, "rain"),
	} {
		add(t, home, address)
	}
	sources, err := home.Sources()
	if err != nil || len(sources) != 4 {
		t.Fatalf("%v: %v", sources, err)
	}
	if got := testrepo.Read(t, calls); strings.Count(got, "gardener@garden.invalid git-upload-pack") != 2 {
		t.Errorf("the ssh stand-in got %q", got)
	}
}
