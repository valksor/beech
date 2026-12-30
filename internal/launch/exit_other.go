//go:build !linux

package launch

import (
	"os"
	"os/signal"
	"syscall"
	"time"
)

func exitBySignal(ended syscall.Signal) {
	switch ended {
	case syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM, syscall.SIGKILL:
		signal.Reset(ended)
		// If signal delivery fails, the caller still uses the conventional exit code.
		_ = syscall.Kill(os.Getpid(), ended)
		time.Sleep(time.Second)
	}
}
