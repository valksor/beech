package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/valksor/beech/internal/sandbox"
)

func TestConfinedRunWaitStatus(t *testing.T) {
	if err := sandbox.Available(); err != nil {
		t.Skip(err)
	}
	_, dir := sown(t, "")
	yes(t, "rule", "set", "garden", "--dir", dir, "--package", "seeds@garden", "--sandbox", "seeds@garden")
	// This file is beside the enabled directory and must stay outside the sandbox.
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		end    string
		signal syscall.Signal
		code   int
	}{
		{"SIGTERM", "kill -TERM $$", syscall.SIGTERM, 143},
		{"SIGQUIT", "kill -QUIT $$", syscall.SIGQUIT, 131},
		{"exit 143", "exit 143", 0, 143},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Check confinement in the same process whose status we observe.
			body := "test ! -r \"$1\" || exit 9; " + test.end
			run := command(t, "run", "seeds", "--", "sh", "-c", body, "sh", outside)
			run.Dir = dir
			if output, err := run.CombinedOutput(); err == nil {
				t.Fatalf("expected termination, got %q", output)
			}
			if run.ProcessState == nil {
				t.Fatal("Beech did not start")
			}
			status := run.ProcessState.Sys().(syscall.WaitStatus)
			if test.signal != 0 && (!status.Signaled() || status.Signal() != test.signal) ||
				test.signal == 0 && (!status.Exited() || status.ExitStatus() != test.code) {
				t.Errorf("wait status %v, signal %v, exit %d", status, status.Signal(), status.ExitStatus())
			}
			if test.code == 143 {
				shell := exec.Command("/bin/sh", "-c", `"$@"; code=$?; exit "$code"`, "sh", run.Path)
				shell.Args = append(shell.Args, run.Args[1:]...)
				shell.Dir, shell.Env = run.Dir, run.Env
				output, err := shell.CombinedOutput()
				if shell.ProcessState == nil || shell.ProcessState.ExitCode() != test.code {
					t.Errorf("shell status: %v, %q", err, output)
				}
			}
		})
	}
}
