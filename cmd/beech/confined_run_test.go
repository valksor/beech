package main

import (
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/sandbox"
	"github.com/valksor/beech/internal/testrepo"
)

// writing installs "seeds" with a program that needs a here-document and asks for a host that is not listed, and a
// server that does the same.
func writing(t *testing.T) (beech, dir string) {
	t.Helper()
	if err := sandbox.Available(); err != nil {
		t.Skip(err)
	}
	beech = testrepo.Isolate(t)
	noRole(t)
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	script := "cat <<END\nsown\nEND\n/usr/bin/curl -sS -m 5 http://refused.invalid/ >/dev/null 2>&1\nexit 3\n"
	install(t, testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"seeds","source":"./seeds"}]}`,
		"seeds/scripts/write.sh":          script,
		"seeds/.mcp.json": `{"mcpServers":{"almanac":{"command":"sh",` +
			`"args":["${CLAUDE_PLUGIN_ROOT}/scripts/write.sh"]}}}`,
	}))
	return beech, testrepo.Dir(t)
}

func TestWhatTheSandboxKeptIsSaid(t *testing.T) {
	beech, dir := writing(t)
	source := sourceOf(t, "garden").Address
	rule := config.Rule{Name: "beds", Directory: dir, Packages: []string{"seeds@garden"},
		Sandbox: []string{config.EachPackage}}
	const (
		// The result of a tool is JSON, so the parts without quotation marks are looked for.
		hereDocument = "could not write a here-document in the sandbox. A person can allow that with "
		refused      = "the sandbox refused the network to refused.invalid:80"
	)
	mac := runtime.GOOS == "darwin"
	for _, given := range []bool{false, true} {
		writeConfig(t, beech, config.Config{
			Version: 1, SecretStore: "file", Rules: []config.Rule{rule},
			Grants: map[string]config.Grant{"seeds@garden": {
				Source: source, HereDocuments: given,
				Network: config.Network{Origins: []string{"https://example.invalid"}},
			}},
		})
		script := filepath.Join(seeds(t, dir).Root, "scripts", "write.sh")
		// The shell of Linux writes its here-documents in the /tmp of the sandbox.
		lost := mac && !given
		check := func(way, got string) {
			t.Helper()
			if strings.Contains(got, hereDocument) != lost || !strings.Contains(got, refused) ||
				lost && !strings.Contains(got, "beech grant set seeds@garden") || strings.Contains(got, "sown") == lost {
				t.Errorf("%s, grant %v: %s", way, given, got)
			}
		}

		stdout, stderr, err := beechIn(t, dir, "run", "seeds", "--", "sh", script)
		var ended *exec.ExitError
		if !errors.As(err, &ended) || ended.ExitCode() != 3 {
			t.Errorf("beech run, grant %v: %v", given, err)
		}
		check("beech run", stdout+stderr)
		check("the run tool", called(t, dir, "run", map[string]any{
			"package": "seeds", "command": []string{"sh", script},
		}, "--run-tool"))

		run := command(t, "server", "check", "seeds:almanac")
		run.Dir = dir
		output, _ := run.CombinedOutput() // reason: the script is no server, so the check fails
		got := string(output)
		if !strings.Contains(got, `beech: warning: the server "almanac"`) ||
			!strings.Contains(got, refused) || strings.Contains(got, hereDocument) != lost {
			t.Errorf("the log of the server, grant %v: %s", given, got)
		}
	}
}
