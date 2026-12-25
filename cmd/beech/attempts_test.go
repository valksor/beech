package main

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

// attempts is a script that tries each thing that the sandbox closes, and collects in "got" the names of those that
// it reached. It also returns all of those names, as they are without the sandbox.
func attempts(t *testing.T, beech, dir, key string) (script, all string) {
	t.Helper()
	testrepo.Write(t, dir, map[string]string{"beds": "beds"})
	testrepo.Commit(t, dir)
	list := []struct{ name, command string }{
		{"key", `cat "` + key + `"`},
		{"git", `cat "` + filepath.Join(dir, ".git", "config") + `"`},
		{"write", `touch "` + filepath.Join(dir, "planted") + `"`},
		{"address", `curl -sS -m 5 --noproxy '*' ` + answers(t, "tcp", "127.0.0.1:0")},
	}
	short, err := os.MkdirTemp("/tmp", "beech-") // reason: the path of a Unix socket has to be short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(short); err != nil {
			t.Error(err)
		}
	})
	socket := filepath.Join(short, "s")
	answers(t, "unix", socket)
	list = append(list, struct{ name, command string }{"socket", `curl -sS -m 5 --unix-socket ` + socket + ` http://x/`})
	if runtime.GOOS == "darwin" {
		// A temporary keychain in the data folder of the package, which the sandbox opens. Only its service is closed.
		data := filepath.Join(beech, "data", "garden", "seeds")
		if err := os.MkdirAll(data, 0o700); err != nil {
			t.Fatal(err)
		}
		keychain, home := filepath.Join(data, "garden.keychain"), os.Getenv("HOME")
		for _, args := range [][]string{
			{"create-keychain", "-p", "pw", keychain},
			{"add-generic-password", "-a", "gardener", "-s", "beech-test", "-w", "planted", "-A", keychain},
		} {
			security := exec.Command("/usr/bin/security", args...)
			security.Env = []string{"HOME=" + home, "CFFIXED_USER_HOME=" + home}
			if output, err := security.CombinedOutput(); err != nil {
				t.Fatalf("security %s: %v: %s", args[0], err, output)
			}
		}
		list = append(list,
			struct{ name, command string }{"keychain", `HOME="` + home + `" CFFIXED_USER_HOME="` + home +
				`" /usr/bin/security find-generic-password -w -s beech-test "` + keychain + `"`},
			struct{ name, command string }{"account", `/usr/bin/perl -e 'exit !(getpwuid($<))[7]'`},
		)
	}
	var names []string
	script = "got=\n"
	for _, attempt := range list {
		script += "if " + attempt.command + " >/dev/null 2>&1; then got=\"$got " + attempt.name + "\"; fi\n"
		names = append(names, attempt.name)
	}
	return script, " " + strings.Join(names, " ")
}

// answers serves on the network until the test ends, and returns the address as a URL.
func answers(t *testing.T, network, address string) string {
	t.Helper()
	listener, err := net.Listen(network, address)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(
		func(out http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(out, "ok") }))
	if err := server.Listener.Close(); err != nil {
		t.Fatal(err)
	}
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)
	return server.URL
}
