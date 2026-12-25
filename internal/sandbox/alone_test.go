package sandbox

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valksor/beech/internal/testrepo"
)

func TestAloneHasNothingButItsFile(t *testing.T) {
	if err := Available(); err != nil {
		t.Skip(err)
	}
	testrepo.Isolate(t)
	folder := testrepo.Dir(t)
	testrepo.Write(t, folder, map[string]string{"plan": reached})
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	web := serve(t, "tcp", "127.0.0.1:0", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(reached)) // reason: the attempt says what it got
	}))
	for name, test := range map[string]struct {
		program string
		args    []string
	}{
		"a file":    {"/bin/cat", []string{filepath.Join(folder, "plan")}},
		"a write":   {"/usr/bin/touch", []string{filepath.Join(folder, "new")}},
		"the home":  {"/bin/ls", []string{os.Getenv("HOME")}},
		"a network": {self, []string{clientMark, "direct", "http://" + web}},
		"a socket":  {self, []string{clientMark, "socket", socket(t)}},
	} {
		plain, err := exec.Command(test.program, test.args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: the attempt does not work outside: %v: %s", name, err, plain)
		}
		started, err := Alone(test.program, test.args...)
		if err != nil {
			t.Fatal(err)
		}
		if len(started.Env) != 0 {
			t.Errorf("%s: the program gets %v", name, started.Env)
		}
		inside := exec.Command(started.Path)
		inside.Args, inside.Env, inside.Dir = started.Args, started.Env, "/"
		said, err := inside.CombinedOutput()
		if err == nil || strings.Contains(string(said), reached) {
			t.Errorf("%s: it got through: %v: %s", name, err, said)
		}
	}
	if _, err := os.Stat(filepath.Join(folder, "new")); err != nil {
		t.Fatal("the control of the write did not write", err)
	}
}

// Started.Env alone does not show what arrives, because bwrap adds a variable of its own.
func TestAloneGetsNoVariable(t *testing.T) {
	if err := Available(); err != nil {
		t.Skip(err)
	}
	testrepo.Isolate(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	outside := exec.Command(self, clientMark, "variables", "-")
	outside.Env = []string{"GARDEN=rose"}
	if said, err := outside.CombinedOutput(); err != nil || string(said) != "1\n" {
		t.Fatalf("the count does not work outside: %v: %q", err, said)
	}
	started, err := Alone(self, clientMark, "variables", "-")
	if err != nil {
		t.Fatal(err)
	}
	inside := exec.Command(started.Path)
	inside.Args, inside.Env, inside.Dir = started.Args, started.Env, "/"
	if said, err := inside.CombinedOutput(); err != nil || string(said) != "0\n" {
		t.Errorf("the program has variables: %v: %q", err, said)
	}
}
