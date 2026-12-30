package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/testrepo"
)

func TestDoctorPassiveAndProbed(t *testing.T) {
	beech, dir := bare(t)
	facts := testrepo.Dir(t)
	runtime := filepath.Join(facts, "version")
	ran := filepath.Join(facts, "runtime-ran")
	if err := os.WriteFile(runtime, []byte(fmt.Sprintf("#!/bin/sh\ntouch '%s'\nprintf '1.2.3\\n'\n", ran)), 0o700); err != nil {
		t.Fatal(err)
	}
	const private = "private-doctor-fixture-value"
	errorScript := filepath.Join(facts, "refuse")
	if err := os.WriteFile(errorScript, []byte("#!/bin/sh\necho "+private+" >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	configure(t, beech, func(c *config.Config) {
		c.Runtimes = map[string]config.Runtime{"python3": {Path: runtime, Version: "1.2.3"}}
		c.OwnServers = map[string]jsontext.Value{
			"allowed": jsontext.Value(standIn(t, facts, "allowed", "")),
			"denied":  jsontext.Value(standIn(t, facts, "denied", "")),
			"failed":  jsontext.Value(fmt.Sprintf(`{"command":%q,"env":{"TOKEN":%q}}`, errorScript, private)),
		}
		c.Rules = []config.Rule{{Name: "garden", Directory: dir, Items: []string{"server/allowed", "server/failed"}}}
	})
	last := filepath.Join(beech, "config.valid.json")
	if err := os.Remove(last); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	before := outside(t, "", beech)
	for _, flags := range [][]string{nil, {"--json"}} {
		output, err := plain(t, "", append([]string{"doctor", dir}, flags...)...)
		if err != nil || strings.Contains(output, private) {
			t.Fatalf("passive doctor: %v, %s", err, output)
		}
		contains(t, output, "unverified", "server.health", "allowed")
	}
	for _, file := range []string{last, ran, filepath.Join(facts, "allowed"), filepath.Join(facts, "denied")} {
		doctorAbsent(t, file)
	}
	if after := outside(t, "", beech); !maps.Equal(before, after) {
		t.Fatal("passive doctor changed the Beech home")
	}

	for _, flags := range [][]string{nil, {"--json"}} {
		output, err := startTalk(t, append([]string{"doctor", dir, "--probe"}, flags...)...).end()
		if err != nil || strings.Contains(output, private) || strings.Contains(output, "denied") {
			t.Fatalf("active doctor: %v, %s", err, output)
		}
		contains(t, output, "server.probe", "allowed", "failed")
	}
	for _, name := range []string{"allowed", "runtime-ran"} {
		if _, err := os.Stat(filepath.Join(facts, name)); err != nil {
			t.Fatal(err)
		}
	}
	doctorAbsent(t, filepath.Join(facts, "denied"))
}

func TestDoctorConfigStatus(t *testing.T) {
	beech, _ := isolate(t)
	const private = "private-config-sentinel"
	dir := testrepo.Dir(t)
	status := func(want string) {
		t.Helper()
		out, err := plain(t, "", "doctor", dir, "--json")
		var got doctorReport
		if err != nil || strings.Contains(out, private) || json.Unmarshal([]byte(out), &got) != nil ||
			!slices.ContainsFunc(got.Checks, func(check doctorCheck) bool { return check.ID == "config" && check.Status == want }) {
			t.Fatalf("want %s: %v, %s", want, err, out)
		}
	}
	status("missing")
	testrepo.Write(t, beech, map[string]string{"config.json": private})
	status("invalid")
	testrepo.Write(t, beech, map[string]string{"config.valid.json": `{"version":1}`})
	status("stale")
	if content := testrepo.Read(t, filepath.Join(beech, "config.valid.json")); content != `{"version":1}` {
		t.Fatal("doctor modified the saved configuration")
	}
	if err := os.Remove(filepath.Join(beech, "config.json")); err != nil {
		t.Fatal(err)
	}
	status("stale")
}

func doctorAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected no %s: %v", filepath.Base(path), err)
	}
}
