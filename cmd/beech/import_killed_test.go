package main

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/valksor/beech/internal/testrepo"
)

// An import that is killed after state.json and before config.json is finished by the same import again.
func TestAKilledImportIsFinishedByTheSameOne(t *testing.T) {
	a := newGarden(t)
	file, _ := exports(t)
	wanted := saved(t, file)
	shown, err := plain(t, "", "show", a.beds, "--json")
	if err != nil {
		t.Fatalf("%v: %s", err, shown)
	}
	b, beds, notes := second(t)
	answers := []step{{pathQuestion, beds}, {pathQuestion, notes}}
	talk := startTalk(t, "import", wanted)
	for _, s := range answers {
		talk.await(s.question)
		talk.send(s.answer + "\n")
	}
	if !talk.await(lastQuestion) {
		t.Fatal(talk.shown.String())
	}
	// Beech reads config.json again after it has written state.json, and a FIFO holds it there.
	settings, state := filepath.Join(b.beech, "config.json"), filepath.Join(b.beech, "state.json")
	if err := os.MkdirAll(b.beech, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(settings, 0o600); err != nil {
		t.Fatal(err)
	}
	talk.send("yes\n")
	for deadline := time.Now().Add(time.Minute); !there(state); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no state.json: %s", talk.shown.String())
		}
	}
	if err := talk.process.Kill(); err != nil {
		t.Fatal(err)
	}
	if output, err := talk.end(); err == nil {
		t.Fatalf("the import was not killed: %s", output)
	}
	if info, err := os.Lstat(settings); err != nil || info.Mode()&os.ModeNamedPipe == 0 || testrepo.Read(t, state) == "" {
		t.Fatalf("the import was not stopped between its two writes: %v %v", info, err)
	}
	remove(t, settings)

	output := imports(t, wanted, append(answers, step{lastQuestion, "yes"})...)
	contains(t, output, "Imported")
	lacks(t, output, "differ", "Not the same")
	got, err := plain(t, "", "show", beds, "--json")
	if err != nil {
		t.Fatalf("%v: %s", err, got)
	}
	want := pathsOfTheSecond(t, a, b, beds, notes).Replace(shown)
	if got != want {
		t.Errorf("another catalog:\n%s\nwant:\n%s", got, want)
	}
	contains(t, imports(t, wanted, answers...), "Nothing to change")
}
