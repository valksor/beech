package connect

import (
	"encoding/json/v2"
	"os"
	"testing"

	"github.com/valksor/beech/internal/config"
	"github.com/valksor/beech/internal/testrepo"
)

func TestWrapperStatus(t *testing.T) {
	beech := testrepo.Isolate(t)
	profile := config.Profile{Client: config.ClientClaude, Directory: testrepo.Dir(t)}
	is := func(status, detail string) {
		t.Helper()
		state, err := Inspect(beech, profile)
		if err != nil || state.WrapperStatus != status || state.WrapperDetail != detail {
			t.Errorf("want %q %q, got %q %q: %v", status, detail, state.WrapperStatus, state.WrapperDetail, err)
		}
	}
	settings := func(content string) {
		testrepo.Write(t, profile.Directory, map[string]string{"settings.json": content})
	}
	is(Missing, "")
	settings(`{"env":{"OTHER":"x"}}`)
	is(Missing, "")

	setup, err := PrepareWrapper(beech, profile)
	if err != nil {
		t.Fatal(err)
	}
	var printed map[string]map[string]string
	if err := json.Unmarshal([]byte(setup.Entry), &printed); err != nil ||
		printed["env"][prefixName] != WrapperFile(beech) {
		t.Fatalf("%v: %s", err, setup.Entry)
	}
	settings(setup.Entry)
	is(Different, "the wrapper file is gone")
	if err := WriteWrapper(beech); err != nil {
		t.Fatal(err)
	}
	is(Present, "")

	before, err := os.Stat(WrapperFile(beech))
	if err != nil || before.Mode().Perm() != 0o700 {
		t.Fatalf("%v: %v", err, before)
	}
	if err := WriteWrapper(beech); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Stat(WrapperFile(beech)); err != nil || !os.SameFile(before, after) {
		t.Errorf("a wrapper that was right is new: %v", err)
	}
	for name, change := range map[string]func() error{
		"changed": func() error { return os.WriteFile(WrapperFile(beech), []byte("#!/bin/sh\n"), 0o700) },
		"mode":    func() error { return os.Chmod(WrapperFile(beech), 0o600) },
	} {
		if err := change(); err != nil {
			t.Fatal(err)
		}
		is(Different, "the wrapper file is changed")
		if err := WriteWrapper(beech); err != nil {
			t.Fatal(name, err)
		}
		is(Present, "")
	}

	settings(`{"env":{"` + prefixName + `":"/usr/local/bin/other-prefix"}}`)
	is(Different, "another shell prefix is set")
	settings("{")
	is(Unreadable, "the settings of the client cannot be read")

	codex := config.Profile{Client: config.ClientCodex, Directory: testrepo.Dir(t)}
	if state, err := Inspect(beech, codex); err != nil || state.WrapperStatus != "" {
		t.Errorf("Codex has no wrapper: %q %v", state.WrapperStatus, err)
	}
}
