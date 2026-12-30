package main

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/store"
	"github.com/valksor/beech/internal/testrepo"
)

func TestHistorySourceOutcomes(t *testing.T) {
	beech := testrepo.Isolate(t)
	makeSource := func(name string) string {
		files := testrepo.Market(name)
		files["a/skills/s/SKILL.md"] += "private-history-fixture\n"
		return testrepo.New(t, files)
	}
	call := func(args ...string) string {
		t.Helper()
		output, err := plain(t, "", append([]string{"history"}, args...)...)
		if err != nil || strings.Contains(output, "private-history-fixture") {
			t.Fatalf("%v: %s", err, output)
		}
		return output
	}
	const file = "history.json"
	call("on")
	if _, err := inTerminal(t, "no\n", "source", "add", makeSource("refused")); err == nil {
		t.Fatal("the refusal added a source")
	}
	yes(t, "source", "add", makeSource("allowed"))
	result := call("list", "--json")
	var reported store.ActivityHistory
	if err := json.Unmarshal([]byte(result), &reported); err != nil || !reported.Recording {
		t.Fatalf("history: %v, %s", err, result)
	}
	for _, event := range []struct {
		kind    store.ActivityKind
		outcome store.ActivityOutcome
	}{
		{store.SourceApproval, store.ActivityDeclined},
		{store.SourceApproval, store.ActivityOK},
		{store.SourceActivation, store.ActivityOK},
	} {
		if !slices.ContainsFunc(reported.Events, func(item store.Activity) bool {
			return item.Kind == event.kind && item.Outcome == event.outcome && item.DurationMS >= 0
		}) {
			t.Errorf("missing event %v", event)
		}
	}
	contains(t, call("list"), "Recording on", "source.approval", "declined")
	path := filepath.Join(beech, "activity", file)
	if strings.Contains(testrepo.Read(t, path), "private-history-fixture") {
		t.Fatal("history retained a skill excerpt")
	}
	call("clear")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	yes(t, "source", "add", makeSource("unwritable"))
	call("off")
}

func TestHistoryToolAndHookOutcomes(t *testing.T) {
	tools(t)
	if output, err := plain(t, "", "history", "on"); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	const input = `{"arg":"private-call-input"}`
	run := func(denied bool) {
		t.Helper()
		if denied {
			testrepo.Write(t, os.Getenv("HOME"), map[string]string{"do": "echo private-hook-reason >&2; exit 2"})
		} else {
			testrepo.Write(t, os.Getenv("HOME"), map[string]string{"do": "true"})
		}
		out, problems, code := fromShell(t, "", "write", "shed__seed.row", "--input", input)
		switch {
		case denied && (code != 1 || !strings.Contains(problems, "private-hook-reason")):
			t.Fatalf("hook denial changed: %d %q %q", code, out, problems)
		case !denied && (code != 0 || !strings.Contains(out, "shed ran seed.row")):
			t.Fatalf("upstream result changed: %d %q %q", code, out, problems)
		}
	}
	run(true)
	run(false)
	path := filepath.Join(os.Getenv("BEECH_HOME"), "activity", "history.json")
	for _, args := range [][]string{{"history"}, {"history", "--json"}} {
		output, err := plain(t, "", args...)
		if err != nil || strings.Contains(output, "private-") {
			t.Fatalf("history: %v, %s", err, output)
		}
		contains(t, output, "upstream.call", "denied", "hook")
	}
	if data := testrepo.Read(t, path); strings.Contains(data, "private-") {
		t.Fatal("the activity file contains request or hook values")
	}
	if output, err := plain(t, "", "history", "clear"); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	run(true)
	run(false)
}
