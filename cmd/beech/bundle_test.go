package main

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

// The server of an MCP bundle starts from the approved copy, with the values of its own options.
func TestServerOfABundle(t *testing.T) {
	beech := testrepo.Isolate(t)
	noRole(t)
	dir := testrepo.Dir(t)
	var bundle bytes.Buffer
	to := zip.NewWriter(&bundle)
	for name, text := range map[string]string{
		"manifest.json": `{"name":"soil","server":{"type":"binary","entry_point":"run.sh","mcp_config":{` +
			`"command":"${__dirname}/run.sh","args":["${user_config.zone}","${user_config.beds}","-","${user_config.none}","b=${user_config.beds}","${user_config.keep}"],"env":{"KEEP":"${HOME}/keep"}}},` +
			`"user_config":{"zone":{"type":"string","title":"Zone","description":"Where","required":true},` +
			`"beds":{"type":"string","multiple":true,"title":"Beds","description":"Which"},` +
			`"none":{"type":"string","multiple":true,"title":"None","description":"Nothing"},` +
			`"keep":{"type":"directory","title":"Keep","description":"Folder","default":"${HOME}/x"}}}`,
		"run.sh": "#!/bin/sh\necho \"soil $# [$1] [$2] [$3] [$4] [$5] [$6] [$KEEP]\" >> \"$HOME/seen\"\n",
	} {
		into, err := to.Create(name)
		if err == nil {
			_, err = io.WriteString(into, text)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := to.Close(); err != nil {
		t.Fatal(err)
	}
	repo := testrepo.New(t, map[string]string{
		".claude-plugin/marketplace.json": `{"name":"garden","plugins":[{"name":"beds","source":"./beds"}]}`,
		"beds/.claude-plugin/plugin.json": `{"name":"beds","mcpServers":"./soil.mcpb"}`,
		"beds/soil.mcpb":                  bundle.String(),
	})
	testrepo.Write(t, beech, map[string]string{"config.json": `{"version":1,"secret_store":"file",` +
		`"rules":[{"name":"beds","directory":"` + dir + `","packages":["beds@garden"]}]}`})
	t.Chdir(dir)
	contains(t, yes(t, "source", "add", repo), "can run: mcp-server soil", "option soil__zone (string, required): Zone: Where")
	if output, err := entered(t, "soil__zone", "shade"); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	// An argument that is only an option with several values is one argument for each of them, and none for no value.
	if output, err := entered(t, "soil__beds", "one,two words"); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	// The program is not an MCP server, so the check fails after it ran.
	if output, err := plain(t, "", "server", "check", "beds:soil"); err == nil {
		t.Errorf("%s", output)
	}
	home := os.Getenv("HOME")
	contains(t, testrepo.Read(t, filepath.Join(home, "seen")), "soil 6 [shade] [one] [two words] [-] [b=one,two words] ["+home+"/x] ["+home+"/keep]")
}
