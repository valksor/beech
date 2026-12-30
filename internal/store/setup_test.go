package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectSetupRecoversEitherSideOfCommit(t *testing.T) {
	for _, committed := range []bool{false, true} {
		name := "before state rename"
		if committed {
			name = "after state rename"
		}
		t.Run(name, func(t *testing.T) {
			home := Store{dir: t.TempDir()}
			configPath := filepath.Join(home.dir, "config.json")
			journal := filepath.Join(home.dir, setupJournal)
			before := []byte("{\"version\":1}\n")
			next := []byte("{\"version\":1,\"rules\":[]}\n")
			installed := state{Version: stateVersion, Marketplaces: map[string]Source{
				"m": {Address: "/project/packages", Active: strings.Repeat("a", 32)},
			}}
			retained := filepath.Join(home.dir, "retained.json")
			if err := WriteJSON(retained, installed); err != nil {
				t.Fatal(err)
			}
			stateAfter, err := os.ReadFile(retained)
			if err != nil {
				t.Fatal(err)
			}
			unlock, err := Flock(bg, filepath.Join(home.dir, setupLock))
			if err != nil {
				t.Fatal(err)
			}
			if err := WriteJSON(journal, setupChange{Previous: before, Next: headerDigest(stateAfter)}); err != nil {
				t.Fatal(err)
			}
			if err := WriteFile(configPath, next); err != nil {
				t.Fatal(err)
			}
			verify := func() {
				t.Helper()
				data, readErr, sources, _, sourceErr := home.ReadSetup()
				want := before
				if committed {
					want = next
				}
				if readErr != nil || sourceErr != nil || string(data) != string(want) || (len(sources) == 1) != committed {
					t.Errorf("mixed project setup: config %s sources %v errors %v %v", data, sources, readErr, sourceErr)
				}
			}
			read := make(chan struct{})
			done := make(chan struct{})
			go func() {
				close(read)
				verify()
				close(done)
			}()
			<-read
			if committed {
				if err := WriteFile(home.stateFile(), stateAfter); err != nil {
					t.Error(err)
				}
			}
			// Closing the lock without removing the journal simulates an interrupted writer.
			if err := unlock(); err != nil {
				t.Fatal(err)
			}
			<-done
			if _, err := os.Stat(journal); err != nil {
				t.Fatalf("read removed the journal: %v", err)
			}
			recovered, err := home.Lock(bg)
			if err != nil {
				t.Fatal(err)
			}
			if err := recovered(); err != nil {
				t.Fatal(err)
			}
			verify()
			if _, err := os.Stat(journal); !os.IsNotExist(err) {
				t.Fatalf("recovery left the journal: %v", err)
			}
		})
	}
}
